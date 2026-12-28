import 'fake-indexeddb/auto'
import Dexie from 'dexie'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { api } from '@/api/reader'
import { setSession, type Model } from '@/api/client'
import { db, clearUserCache } from '@/db/chapters'
import { useReaderConfig } from './readerConfig'
import { parsePreferences } from './readerPreferences'
const session = (id: string): Model<'TokensResponse'> => ({ access_token: id, refresh_token: `${id}-refresh`, token_type: 'Bearer', expires_in: 900, user: { id, username: id, role: 'user', token_version: 1, created_at: '2026-11-12T00:00:00Z' } })
let store: ReturnType<typeof useReaderConfig>
beforeEach(async () => { await db.preferences.clear();await db.preferenceProtections.clear(); setActivePinia(createPinia()); setSession(session('a')); store = useReaderConfig() })
afterEach(() => { store.$dispose(); setSession(null); vi.useRealTimers(); vi.restoreAllMocks() })
it('uses safe defaults for missing, malformed or out-of-range server values', () => {
  expect(parsePreferences({ 'reader.theme': '<script>', 'reader.font_size': 99 })).toEqual({ theme: 'paper', fontSize: 20 })
  expect(parsePreferences({ 'reader.theme': 'night', 'reader.font_size': 18 })).toEqual({ theme: 'night', fontSize: 18 })
  expect(parsePreferences({ 'reader.font_size': '24' }).fontSize).toBe(20)
})
it('upgrades the existing offline database without removing saved reading positions', async () => {
  await db.delete()
  const legacy = new Dexie('yreader-offline-v1')
  legacy.version(1).stores({ chapters: 'key, owner, [owner+bookId]', books: 'key, owner' })
  legacy.version(2).stores({ positions: 'key, owner' })
  await legacy.table('positions').put({ key: 'a:legacy', owner: 'a', index: 7, offset: 99 })
  legacy.close(); await db.open()
  expect(await db.positions.get('a:legacy')).toMatchObject({ index: 7, offset: 99 })
  await db.preferences.put({ owner: 'a', values: { theme: 'night', fontSize: 24 }, pending: {} })
  expect((await db.preferences.get('a'))?.values.theme).toBe('night'); await db.positions.delete('a:legacy')
})
it('loads account settings and patches only changed keys, preserving unrelated settings', async () => {
  vi.spyOn(api, 'settings').mockResolvedValue({ 'reader.theme': 'green', 'reader.font_size': 24, 'other.value': 7 })
  const patch = vi.spyOn(api, 'patchSettings').mockResolvedValue({ 'reader.theme': 'night', 'reader.font_size': 24, 'other.value': 7 })
  await store.initialize('a'); store.setTheme('night'); await store.sync()
  expect(store.theme).toBe('night'); expect(store.fontSize).toBe(24); expect(patch).toHaveBeenCalledExactlyOnceWith({ 'reader.theme': 'night' }, expect.any(AbortSignal)); expect(store.dirty).toBe(false)
  expect((await db.preferences.get('a'))?.values).toEqual({ theme: 'night', fontSize: 24 })
})
it('serializes rapid edits without allowing an old response to replace newer choices', async () => {
  vi.spyOn(api, 'settings').mockResolvedValue({})
  let finish!: (value: Model<'Settings'>) => void
  const patch = vi.spyOn(api, 'patchSettings').mockImplementationOnce(() => new Promise(resolve => { finish = resolve })).mockResolvedValueOnce({ 'reader.theme': 'green', 'reader.font_size': 26 })
  await store.initialize('a'); store.setTheme('night'); await vi.waitFor(() => expect(patch).toHaveBeenCalledTimes(1))
  store.setTheme('green'); store.setFont(26); finish({ 'reader.theme': 'night' }); await store.sync()
  expect(patch).toHaveBeenNthCalledWith(2, { 'reader.theme': 'green', 'reader.font_size': 26 }, expect.any(AbortSignal)); expect(store.theme).toBe('green'); expect(store.fontSize).toBe(26); expect(store.dirty).toBe(false)
})
it('keeps offline changes in IndexedDB and retries after a reload without losing other keys', async () => {
  vi.spyOn(api, 'settings').mockResolvedValue({ 'reader.theme': 'day', 'reader.font_size': 20 })
  const patch = vi.spyOn(api, 'patchSettings').mockRejectedValueOnce(new TypeError('offline')).mockResolvedValueOnce({ 'reader.theme': 'day', 'reader.font_size': 28, 'other.value': true })
  await store.initialize('a'); store.setFont(28); await store.sync(); expect(store.dirty).toBe(true); expect(store.error).toContain('尚未同步')
  store.$dispose(); setActivePinia(createPinia()); store = useReaderConfig(); await store.initialize('a')
  expect(store.fontSize).toBe(28); expect(store.theme).toBe('day'); expect(store.dirty).toBe(false); expect(patch).toHaveBeenLastCalledWith({ 'reader.font_size': 28 }, expect.any(AbortSignal))
})
it('ignores late reads and writes after account changes and clears cached settings on logout', async () => {
  let read!: (v: Model<'Settings'>) => void
  vi.spyOn(api, 'settings').mockImplementationOnce(() => new Promise(resolve => { read = resolve })).mockResolvedValueOnce({})
  const pending = store.initialize('a'); await vi.waitFor(() => expect(api.settings).toHaveBeenCalledTimes(1))
  setSession(session('b')); await store.initialize('b'); read({ 'reader.theme': 'night' }); await pending; expect(store.theme).toBe('paper')
  let write!: (v: Model<'Settings'>) => void
  const patch = vi.spyOn(api, 'patchSettings').mockImplementationOnce(() => new Promise(resolve => { write = resolve }))
  store.setTheme('green'); await vi.waitFor(() => expect(patch).toHaveBeenCalledTimes(1)); setSession(null); await clearUserCache('b'); write({ 'reader.theme': 'green' }); await store.sync()
  expect(store.theme).toBe('paper'); expect(store.dirty).toBe(false); expect(await db.preferences.get('b')).toBeUndefined()
})
it('restores defaults by deleting only reader keys, and allows retry of a failed initial read', async () => {
  vi.spyOn(api, 'settings').mockRejectedValueOnce(new TypeError('offline')).mockResolvedValueOnce({ 'reader.theme': 'night', 'reader.font_size': 30 })
  await store.initialize('a'); expect(store.error).toContain('尚未同步'); await store.retry(); expect(store.theme).toBe('night')
  const patch = vi.spyOn(api, 'patchSettings').mockResolvedValue({ 'other.value': 7 })
  store.restoreDefaults(); await store.sync(); expect(patch).toHaveBeenCalledExactlyOnceWith({ 'reader.theme': null, 'reader.font_size': null }, expect.any(AbortSignal)); expect(store.fontSize).toBe(20); expect(store.theme).toBe('paper')
})

it('releases initialization on a stalled settings read and ignores its late result', async () => {
  await db.preferences.put({ owner: 'a', values: { theme: 'green', fontSize: 24 }, pending: {} })
  let finish!: (value: Model<'Settings'>) => void
  const read = vi.spyOn(api, 'settings').mockImplementationOnce(() => new Promise(resolve => { finish = resolve })).mockResolvedValueOnce({ 'reader.theme': 'night' })
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  const loading = store.initialize('a')
  await vi.waitFor(() => expect(read).toHaveBeenCalledTimes(1))
  await vi.advanceTimersByTimeAsync(15_000); await loading
  expect(read.mock.calls[0]![0]!.aborted).toBe(true)
  expect(store.loading).toBe(false); expect(store.error).toContain('超时'); expect(store.theme).toBe('green')
  finish({ 'reader.theme': 'day' }); await Promise.resolve()
  expect(store.theme).toBe('green')
  vi.useRealTimers(); await store.retry(); expect(store.theme).toBe('night'); expect(store.error).toBe('')
})

it('retains a timed-out settings patch and retries the latest local choice explicitly', async () => {
  vi.spyOn(api, 'settings').mockResolvedValue({})
  await store.initialize('a')
  let finish!: (value: Model<'Settings'>) => void
  const patch = vi.spyOn(api, 'patchSettings').mockImplementationOnce(() => new Promise(resolve => { finish = resolve })).mockResolvedValueOnce({ 'reader.theme': 'green' })
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  store.setTheme('night')
  await vi.waitFor(() => expect(patch).toHaveBeenCalledTimes(1))
  const saving = store.sync()
  await vi.advanceTimersByTimeAsync(15_000); await saving
  expect(patch.mock.calls[0]![1]!.aborted).toBe(true)
  expect(store.saving).toBe(false); expect(store.dirty).toBe(true); expect(store.error).toContain('超时')
  expect((await db.preferences.get('a'))?.pending).toEqual({ 'reader.theme': 'night' })
  expect(patch).toHaveBeenCalledTimes(1)
  finish({ 'reader.theme': 'day' }); await Promise.resolve(); expect(store.theme).toBe('night')
  vi.useRealTimers(); store.setTheme('green'); await store.sync()
  expect(store.theme).toBe('green'); expect(store.dirty).toBe(false); expect(store.error).toBe('')
  expect(patch).toHaveBeenLastCalledWith({ 'reader.theme': 'green' }, expect.any(AbortSignal))
})

it('YLB-027 preserves synchronized Night/26px on online and while a same-owner reload is pending', async () => {
  let finish!: (v:Model<'Settings'>)=>void
  const read=vi.spyOn(api,'settings').mockResolvedValueOnce({'reader.theme':'night','reader.font_size':26})
    .mockImplementation(()=>new Promise(resolve=>{finish=resolve}))
  await store.initialize('a')
  window.dispatchEvent(new Event('online'))
  expect(store.theme).toBe('night');expect(store.fontSize).toBe(26);expect(store.loading).toBe(false)
  expect(read).toHaveBeenCalledTimes(1)
  const reload=store.reload()
  await vi.waitFor(()=>expect(read).toHaveBeenCalledTimes(2))
  expect(store.theme).toBe('night');expect(store.fontSize).toBe(26)
  finish({'reader.theme':'green','reader.font_size':24});await reload
  expect(store.theme).toBe('green');expect(store.fontSize).toBe(24)
})

it('P2-2 keeps another tab pending preference written during stale initial GET',async()=>{
 let finish!:(v:Model<'Settings'>)=>void
 const read=vi.spyOn(api,'settings').mockImplementation(()=>new Promise(resolve=>{finish=resolve}))
 const patch=vi.spyOn(api,'patchSettings').mockRejectedValue(new TypeError('offline'))
 const initial=store.initialize('a');await vi.waitFor(()=>expect(read).toHaveBeenCalledTimes(1))
 await db.preferences.put({owner:'a',values:{theme:'night',fontSize:20},pending:{'reader.theme':'night'}})
 finish({'reader.theme':'day','reader.font_size':24});await initial
 expect((await db.preferences.get('a'))?.pending).toEqual({'reader.theme':'night'})
 expect(store.theme).toBe('night');expect(store.fontSize).toBe(24)
 expect(patch).toHaveBeenCalledWith({'reader.theme':'night'},expect.any(AbortSignal))
})

it('R2-FE01 serializes same-owner network writes across independent stores', async () => {
  let queue = Promise.resolve<unknown>(undefined)
  const request = vi.fn((_key: string, optionsOrRun: LockOptions | (()=>Promise<unknown>), callback?:()=>Promise<unknown>) => {
    const run=typeof optionsOrRun==='function'?optionsOrRun:callback!
    const next = queue.then(run)
    queue = next.catch(() => undefined)
    return next
  })
  vi.stubGlobal('navigator', { locks: { request } })
  const other = useReaderConfig(createPinia())
  let release!: () => void
  const wait = new Promise<void>(resolve => { release = resolve })
  let server = 20
  vi.spyOn(api, 'settings').mockResolvedValue({})
  const patch = vi.spyOn(api, 'patchSettings').mockImplementation(async data => {
    if (data['reader.font_size'] === 22) await wait
    server = Number(data['reader.font_size'])
    return { 'reader.font_size': server }
  })
  try {
    await store.initialize('a')
    await other.initialize('a')
    store.setFont(22)
    await vi.waitFor(() => expect(patch).toHaveBeenCalledTimes(1))
    other.setFont(26)
    await vi.waitFor(async () => expect((await db.preferences.get('a'))?.values.fontSize).toBe(26))
    const inFlight = patch.mock.calls.length
    release()
    await Promise.all([store.sync(), other.sync()])
    expect(server).toBe(26)
    expect(inFlight).toBe(1)
    expect(request).toHaveBeenCalled()
    expect(await db.preferences.get('a')).toMatchObject({ values: { fontSize: 26 }, pending: {} })
  } finally { release(); other.$dispose(); vi.unstubAllGlobals() }
})

it('R2-FE04 accepts a complete remote reset over cached values', async () => {
  await db.preferences.put({owner:'a',values:{theme:'night',fontSize:26},pending:{}})
  vi.spyOn(api, 'settings').mockResolvedValue({})
  await store.initialize('a')
  expect([store.theme, store.fontSize]).toEqual(['paper', 20])
})

it('R2-FE01 fences a late GET behind another confirmed write without Web Locks', async () => {
  vi.stubGlobal('navigator', {})
  let release!: (value: Model<'Settings'>) => void
  const read = vi.spyOn(api,'settings').mockImplementationOnce(() => new Promise(resolve => { release = resolve }))
    .mockResolvedValue({})
  const other = useReaderConfig(createPinia())
  vi.spyOn(api,'patchSettings').mockResolvedValue({'reader.font_size':28})
  try {
    const initial = store.initialize('a')
    await vi.waitFor(() => expect(read).toHaveBeenCalledOnce())
    await other.initialize('a')
    other.setFont(28)
    await other.sync()
    release({'reader.font_size':20})
    await initial
    expect(store.fontSize).toBe(28)
    expect((await db.preferences.get('a'))?.values.fontSize).toBe(28)
  } finally { other.$dispose(); vi.unstubAllGlobals() }
})

it('R1-FE FE01 no-lock stale PATCH server versus cache',async()=>{
 vi.stubGlobal('navigator',{})
 let release!:()=>void;const hold=new Promise<void>(r=>release=r)
 let server=20
 vi.spyOn(api,'settings').mockResolvedValue({})
 const patch=vi.spyOn(api,'patchSettings').mockImplementation(async body=>{const v=Number(body['reader.font_size']);if(v===22)await hold;server=v;return {'reader.font_size':v}})
 const other=useReaderConfig(createPinia())
 try{await store.initialize('a');await other.initialize('a');store.setFont(22);await vi.waitFor(()=>expect(patch).toHaveBeenCalledTimes(1))
 other.setFont(26);await other.sync();release();await store.sync()
 const row=await db.preferences.get('a');console.log({server,local:row?.values.fontSize,pending:row?.pending,store:store.fontSize,status:store.saveStatus,other:other.fontSize})
 expect(row?.values.fontSize).toBe(26);expect(server).toBe(26)
 }finally{release();other.$dispose();vi.unstubAllGlobals()}
})
it('R1-FE FE01 held Web Lock does not indefinitely disable settings',async()=>{
 let release!:(v:unknown)=>void;let run!:()=>Promise<void>
 const request=vi.fn((_name:string,optionsOrRun:LockOptions|(()=>Promise<void>),callback?:()=>Promise<void>)=>{run=typeof optionsOrRun==='function'?optionsOrRun:callback!;return new Promise(r=>release=r)})
 vi.stubGlobal('navigator',{locks:{request}});vi.spyOn(api,'settings').mockResolvedValue({})
 vi.useFakeTimers({toFake:['setTimeout','clearTimeout']});const pending=store.initialize('a')
 await vi.waitFor(()=>expect(request).toHaveBeenCalledTimes(1))
 try{await vi.advanceTimersByTimeAsync(30001);console.log({loading:store.loading,requests:vi.mocked(api.settings).mock.calls.length});expect(store.loading).toBe(false)}
 finally{vi.useRealTimers();await run();release(undefined);await pending;vi.unstubAllGlobals()}
})

it('R1-FE F1 late stale PATCH repairs exact null reset and preserves different field',async()=>{
 vi.stubGlobal('navigator',{})
 let release!:()=>void;const held=new Promise<void>(r=>release=r)
 let server:Model<'Settings'>={'reader.font_size':24,'reader.theme':'green'}
 vi.spyOn(api,'settings').mockImplementation(async()=>({...server}))
 const patch=vi.spyOn(api,'patchSettings').mockImplementation(async data=>{
  if(data['reader.font_size']===22)await held
  for(const [key,value] of Object.entries(data)){if(value===null)delete server[key];else server[key]=value}
  return {...server}
 })
 const other=useReaderConfig(createPinia())
 try{await store.initialize('a');await other.initialize('a');store.setFont(22);await vi.waitFor(()=>expect(patch).toHaveBeenCalledTimes(1))
 other.restoreDefaults();await other.sync();other.setTheme('night');await other.sync();release();await store.sync()
 expect(server).toEqual({'reader.theme':'night'});expect(patch.mock.calls.at(-1)?.[0]).toEqual({'reader.font_size':null})
 expect((await db.preferences.get('a'))?.values).toEqual({theme:'night',fontSize:20});expect(store.dirty).toBe(false)
 }finally{release();other.$dispose();vi.unstubAllGlobals()}
})
it('R1-FE F1 failed reconciliation retains latest pending intent and explicit retry',async()=>{
 vi.stubGlobal('navigator',{});let release!:()=>void;const held=new Promise<void>(r=>release=r);let server=20
 vi.spyOn(api,'settings').mockResolvedValue({})
 let failed=false
 const patch=vi.spyOn(api,'patchSettings').mockImplementation(async data=>{
  const v=Number(data['reader.font_size']);if(v===22)await held
  if(v===26&&server===22&&!failed){failed=true;throw new TypeError('offline')}
  server=v;return {'reader.font_size':v}
 })
 const other=useReaderConfig(createPinia())
 try{await store.initialize('a');await other.initialize('a');store.setFont(22);await vi.waitFor(()=>expect(patch).toHaveBeenCalledTimes(1))
 other.setFont(26);await other.sync();release();await store.sync();expect(store.dirty).toBe(true);expect(store.saveStatus).not.toBe('阅读设置已同步')
 expect((await db.preferences.get('a'))?.pending).toEqual({'reader.font_size':26})
 await vi.waitFor(()=>expect(other.dirty).toBe(true));expect(other.saveStatus).not.toBe('阅读设置已同步')
 const beforeRetry=patch.mock.calls.length;await new Promise(r=>setTimeout(r,30));expect(patch.mock.calls.length).toBe(beforeRetry)
 await store.retry();expect(server).toBe(26);expect(store.dirty).toBe(false);await vi.waitFor(()=>expect(other.dirty).toBe(false))
 }finally{release();other.$dispose();vi.unstubAllGlobals()}
})
it('R1-FE F2 cancels old queued lock on account switch without stale request',async()=>{
 let queued!:()=>Promise<void>;let release!:()=>void
 const request=vi.fn((key:string,opts:LockOptions|(()=>Promise<void>),cb?:()=>Promise<void>)=>{const run=typeof opts==='function'?opts:cb!;if(key.endsWith(':a')){queued=run;return new Promise<void>(r=>release=r)}return run()})
 vi.stubGlobal('navigator',{locks:{request}});const read=vi.spyOn(api,'settings').mockResolvedValue({'reader.theme':'night'})
 try{const old=store.initialize('a');await vi.waitFor(()=>expect(queued).toBeTypeOf('function'));setSession(session('b'));await store.initialize('b');await queued();release();await old
 expect(read).toHaveBeenCalledTimes(1);expect(store.theme).toBe('night');expect(await db.preferences.get('a')).toBeUndefined()
 }finally{vi.unstubAllGlobals()}
})

it('R1-FE F2 queued save times out without fallback and retains local pending for retry',async()=>{
 let held=false
 const request=vi.fn((_name:string,optionsOrRun:LockOptions|(()=>Promise<void>),cb?:()=>Promise<void>)=>{const run=typeof optionsOrRun==='function'?optionsOrRun:cb!;return held?new Promise(()=>{}):run()})
 vi.stubGlobal('navigator',{locks:{request}});vi.spyOn(api,'settings').mockResolvedValue({})
 const patch=vi.spyOn(api,'patchSettings').mockResolvedValue({'reader.font_size':26})
 try{
  await store.initialize('a');held=true;vi.useFakeTimers({toFake:['setTimeout','clearTimeout']});store.setFont(26)
  await vi.waitFor(()=>expect(request).toHaveBeenCalledTimes(2));await vi.advanceTimersByTimeAsync(15001)
  expect(store.saving).toBe(false);expect(store.dirty).toBe(true);expect(patch).not.toHaveBeenCalled();expect((await db.preferences.get('a'))?.pending).toEqual({'reader.font_size':26})
  vi.useRealTimers();held=false;await store.retry();expect(patch).toHaveBeenCalledExactlyOnceWith({'reader.font_size':26},expect.any(AbortSignal));expect(store.dirty).toBe(false)
 }finally{vi.useRealTimers();vi.unstubAllGlobals()}
})
it('R1-FE F2 queued reread timeout keeps confirmed choice and releases loading',async()=>{
 let held=false
 const request=vi.fn((_name:string,optionsOrRun:LockOptions|(()=>Promise<void>),cb?:()=>Promise<void>)=>{const run=typeof optionsOrRun==='function'?optionsOrRun:cb!;return held?new Promise(()=>{}):run()})
 vi.stubGlobal('navigator',{locks:{request}});const read=vi.spyOn(api,'settings').mockResolvedValue({'reader.theme':'night'})
 try{await store.initialize('a');held=true;vi.useFakeTimers({toFake:['setTimeout','clearTimeout']});const reload=store.reload()
 await vi.waitFor(()=>expect(request).toHaveBeenCalledTimes(2));await vi.advanceTimersByTimeAsync(15001);expect(store.loading).toBe(false);expect(store.theme).toBe('night');expect(read).toHaveBeenCalledOnce()
 vi.useRealTimers();held=false;await store.retry();expect(read).toHaveBeenCalledTimes(2);expect(store.error).toBe('')
 }finally{vi.useRealTimers();vi.unstubAllGlobals()}
})

it('R1-FE F4 upgrades v4 preserving every existing table and accepted task',async()=>{
 await db.delete()
 const legacy=new Dexie('yreader-offline-v1')
 legacy.version(1).stores({chapters:'key, owner, [owner+bookId]',books:'key, owner'})
 legacy.version(2).stores({positions:'key, owner'})
 legacy.version(3).stores({preferences:'owner'})
 legacy.version(4).stores({jobs:'key, owner'})
 const rows={chapters:{key:'a:b:0',owner:'a',bookId:'b',index:0,context:'s:1',content:{content:'合成缓存'}},books:{key:'a:b',owner:'a',book:{id:'b'},toc:{items:[]}},positions:{key:'a:b',owner:'a',index:3,offset:42,dirty:true},preferences:{owner:'a',values:{theme:'night',fontSize:24},pending:{'reader.font_size':24}},jobs:{key:'a:b',owner:'a',bookId:'b',job:{id:'valid-job',status:'queued'}}}
 for(const [table,row] of Object.entries(rows))await legacy.table(table).put(row)
 legacy.close();await db.open()
 for(const [table,row] of Object.entries(rows))expect(await db.table(table).get(table==='preferences'?'a':('key' in row?row.key!:''))).toEqual(row)
 expect(db.verno).toBe(6); expect(await db.jobClears.count()).toBe(0); expect(await db.preferenceProtections.count()).toBe(0)
 await db.delete();await db.open()
})

// Server commit and response delivery are intentionally controlled separately.
type TestPatch = Parameters<typeof api.patchSettings>[0]
function remoteSettingsFixture(initial: TestPatch, held: TestPatch) {
 let remote={...initial}, commitOld!:()=>void, acknowledgeOld!:()=>void
 let oldCommitted!:()=>void;const committed=new Promise<void>(r=>oldCommitted=r)
 const events:Array<{phase:string,data:TestPatch}>=[]
 vi.spyOn(api,'settings').mockImplementation(async()=>{events.push({phase:'GET',data:{...remote}});return {...remote}})
 let first=true, failCorrection=false
 const patch=vi.spyOn(api,'patchSettings').mockImplementation(async data=>{
  events.push({phase:'request',data:{...data}})
  if(first){first=false;await new Promise<void>(r=>commitOld=r);remote={...remote,...data}; const response={...remote};events.push({phase:'old_commit',data:response});oldCommitted();await new Promise<void>(r=>acknowledgeOld=r);events.push({phase:'old_ACK',data:response});return response}
  if(failCorrection&&Object.keys(data).some(k=>Object.hasOwn(held,k))){failCorrection=false;events.push({phase:'correction_failed',data:{...data}});throw new TypeError('offline')}
  remote={...remote,...data};events.push({phase:'commit_ACK',data:{...remote}});return {...remote}
 })
 return {patch,events,remote:()=>remote,otherDevice:(data:TestPatch)=>{remote={...remote,...data}},commit:async()=>{commitOld();await committed},ack:()=>acknowledgeOld(),fail:()=>{failCorrection=true},release:()=>{commitOld?.();acknowledgeOld?.()}}
}
it.each(['font','theme','null','get','initialize','failure'] as const)('R2-R1-01 preserves field intent through independent commit/ACK: %s',async mode=>{
 vi.stubGlobal('navigator',{});const initial={'reader.font_size':20,'reader.theme':'paper'} as const
 const held=mode==='theme'?{'reader.theme':'green'} as const:{'reader.font_size':21}
 const f=remoteSettingsFixture(initial,held)
 const b=useReaderConfig(createPinia());let c:ReturnType<typeof useReaderConfig>|undefined
 try{
  await store.initialize('a');await b.initialize('a')
  if(mode==='theme')store.setTheme('green');else store.setFont(21)
  await vi.waitFor(()=>expect(f.patch).toHaveBeenCalledTimes(1))
  if(mode==='theme')b.setTheme('night');else if(mode==='null')b.restoreDefaults();else b.setFont(26)
  await b.sync()
  expect(b.saveStatus).not.toBe('阅读设置已同步')
  expect(f.remote()['reader.font_size']).toBe(mode==='theme'?20:mode==='null'?null:26)
  await f.commit()
  if(mode==='get')await b.reload()
  else if(mode==='initialize'){c=useReaderConfig(createPinia());await c.initialize('a')}
  else {if(mode==='theme')b.setFont(26);else b.setTheme('night');await b.sync()}
  expect(f.events.find(x=>x.phase==='old_commit')?.data).toMatchObject(held)
  if(mode==='failure')f.fail()
  f.ack();await store.sync()
  if(mode==='failure'){
   expect(store.dirty).toBe(true);expect(store.saveStatus).not.toBe('阅读设置已同步')
   expect((await db.preferences.get('a'))?.pending).toEqual({'reader.font_size':26})
   await vi.waitFor(()=>expect(b.dirty).toBe(true))
   const count=f.patch.mock.calls.length;await new Promise(r=>setTimeout(r,30));expect(f.patch).toHaveBeenCalledTimes(count)
   await b.retry()
  }
  const font=mode==='null'?20:26
  const theme=mode==='get'||mode==='initialize'?'paper':'night'
  expect(f.remote()['reader.font_size']).toBe(mode==='null'?null:26);expect(f.remote()['reader.theme']).toBe(theme)
  await vi.waitFor(async()=>{expect(await db.preferences.get('a')).toMatchObject({values:{fontSize:font,theme},pending:{}});expect(store.fontSize).toBe(font);expect(b.fontSize).toBe(font);expect(store.theme).toBe(theme);expect(b.theme).toBe(theme)})
  if(c)await vi.waitFor(()=>expect(c!.fontSize).toBe(font))
  expect(f.patch.mock.calls.length).toBeLessThanOrEqual(mode==='failure'?5:4)
 }finally{f.release();c?.$dispose();b.$dispose();vi.unstubAllGlobals()}
})

it('R2-R1-01 accepts a later authoritative update without contention',async()=>{
 const f=remoteSettingsFixture({'reader.font_size':20,'reader.theme':'paper'},{'reader.font_size':21})
 await store.initialize('a');f.otherDevice({'reader.font_size':27,'reader.theme':'green'});await store.reload()
 expect(store.fontSize).toBe(27);expect(store.theme).toBe('green');expect(f.patch).not.toHaveBeenCalled()
})

it('R2-R1-01 old response after same-owner session change cannot overwrite new session settings',async()=>{
 vi.stubGlobal('navigator',{});const f=remoteSettingsFixture({'reader.font_size':20,'reader.theme':'paper'},{'reader.font_size':21})
 try{await store.initialize('a');store.setFont(21);await vi.waitFor(()=>expect(f.patch).toHaveBeenCalledTimes(1));await f.commit()
 setSession({...session('a'),access_token:'new-session'});await store.initialize('a');store.setFont(28);await store.sync()
 const count=f.patch.mock.calls.length;f.ack();await store.sync();expect(store.fontSize).toBe(28);expect(f.remote()['reader.font_size']).toBe(28);expect(f.patch).toHaveBeenCalledTimes(count)
 }finally{f.release();vi.unstubAllGlobals()}
})

it('R2-R1-01 peer initialization does not resend the exact active writer or falsely report synchronized',async()=>{
 vi.stubGlobal('navigator',{});const f=remoteSettingsFixture({'reader.font_size':20,'reader.theme':'paper'},{'reader.font_size':21})
 const b=useReaderConfig(createPinia())
 try{await store.initialize('a');store.setFont(21);await vi.waitFor(()=>expect(f.patch).toHaveBeenCalledTimes(1));await b.initialize('a')
 expect(b.saveStatus).not.toBe('阅读设置已同步');expect(f.patch).toHaveBeenCalledTimes(1)
 await f.commit();f.ack();await store.sync();await vi.waitFor(()=>expect(b.saveStatus).toBe('阅读设置已同步'))
 expect(b.fontSize).toBe(21);expect(f.patch).toHaveBeenCalledTimes(1)
 }finally{f.release();b.$dispose();vi.unstubAllGlobals()}
})
it('R2-R1-01 two stale replies under sustained competition stop with latest pending intent',async()=>{
 vi.stubGlobal('navigator',{});let remote:TestPatch={'reader.font_size':20,'reader.theme':'paper'};const releases:Array<()=>void>=[]
 vi.spyOn(api,'settings').mockImplementation(async()=>({...remote}))
 let n=0;const patch=vi.spyOn(api,'patchSettings').mockImplementation(async data=>{
  const call=++n;if(call===1||call===3)await new Promise<void>(r=>releases.push(r))
  remote={...remote,...data};return {...remote}
 })
 const b=useReaderConfig(createPinia())
 try{
  await store.initialize('a');await b.initialize('a');store.setFont(21);await vi.waitFor(()=>expect(releases.length).toBe(1))
  b.setFont(26);await b.sync();releases[0]!();await vi.waitFor(()=>expect(releases.length).toBe(2))
  b.setFont(28);await b.sync();releases[1]!();await store.sync()
  expect(patch).toHaveBeenCalledTimes(4);expect(remote['reader.font_size']).toBe(26);expect(store.dirty).toBe(true);expect(store.saveStatus).not.toBe('阅读设置已同步')
  await vi.waitFor(()=>expect(b.dirty).toBe(true));await new Promise(r=>setTimeout(r,30));expect(patch).toHaveBeenCalledTimes(4)
  await store.retry();expect(remote['reader.font_size']).toBe(28);expect(patch).toHaveBeenCalledTimes(5);expect(store.dirty).toBe(false)
 }finally{releases.forEach(r=>r());b.$dispose();vi.unstubAllGlobals()}
})
