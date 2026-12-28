import 'fake-indexeddb/auto'
import Dexie from 'dexie'
import { createPinia } from 'pinia'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { api } from '@/api/reader'
import { setSession, type Model } from '@/api/client'
import { db, clearUserCache, readPreferences, writePreferences, type CachedPreferences } from '@/db/chapters'
import { useReaderConfig } from './readerConfig'
import { parsePreferences, type PreferencePatch, type ReaderPreferences } from './readerPreferences'
const font='reader.font_size' as const, theme='reader.theme' as const
type Key=keyof PreferencePatch
const stores:ReturnType<typeof useReaderConfig>[]=[]
const s=(id:string):Model<'TokensResponse'>=>({access_token:'fixture',refresh_token:'fixture',expires_in:900,token_type:'Bearer',user:{id,username:id,role:'user',token_version:1,created_at:''}})
const newStore=()=>{const a=useReaderConfig(createPinia());stores.push(a);return a}
beforeEach(async()=>{await db.open();await Promise.all(db.tables.map(t=>t.clear()));setSession(s('a'));vi.stubGlobal('navigator',{})})
afterEach(()=>{stores.splice(0).forEach(a=>a.$dispose());setSession(null);vi.restoreAllMocks();vi.unstubAllGlobals()})
const has=(x:object,k:string)=>Object.hasOwn(x,k)
function seed(owner:string,pending:PreferencePatch,protectedKeys:Key[],base:Model<'Settings'>={ [font]:26,[theme]:'night' }):CachedPreferences{
 const writers=Object.fromEntries(Object.keys(pending).map(k=>[k,'writer-'+k]))
 return {owner,values:parsePreferences({...base,...pending}),pending,pendingWriters:writers,confirmed:'baseline',confirmedIntent:{...base} as PreferencePatch,confirmedWriters:{},unresolved:Object.fromEntries(protectedKeys.map(k=>[k,writers[k]]))}
}
function fixture(initial:Model<'Settings'>={ [font]:26,[theme]:'night' },offline=false){
 let server={...initial},requests:PreferencePatch[]=[],available=!offline
 vi.spyOn(api,'settings').mockImplementation(async()=>({...server}))
 vi.spyOn(api,'patchSettings').mockImplementation(async p=>{requests.push({...p});if(!available)throw new TypeError('offline');for(const [k,v] of Object.entries(p)){if(v===null)delete server[k];else server[k]=v}return {...server}})
 return {get server(){return {...server}},requests,online:()=>available=true,change:(p:PreferencePatch)=>{for(const [k,v] of Object.entries(p)){if(v===null)delete server[k];else server[k]=v}}}
}
// Test-only faithful projection of RC12 readerConfig.ts initialize/cache/sync rules.
// It deliberately does not know the new store or writer markers. No mock success
// is treated as end-to-end evidence; frozen RC12 browser validates actual runtime separately.
async function oldClient(owner:string,server:Model<'Settings'>,explicit?:PreferencePatch){
 const local=await db.preferences.get(owner),patch:PreferencePatch={}
 if(local){const cached=parsePreferences({[font]:local.values.fontSize,[theme]:local.values.theme});if(local.pending[font]===null||local.pending[font]===cached.fontSize)patch[font]=local.pending[font];if(local.pending[theme]===null||local.pending[theme]===cached.theme)patch[theme]=local.pending[theme]}
 Object.assign(patch,explicit)
 await db.preferences.put({owner,values:parsePreferences({...server,...patch}),pending:{...patch}})
 const result={...server};for(const [k,v] of Object.entries(patch)){if(v===null)delete result[k];else result[k]=v}
 await db.preferences.put({owner,values:parsePreferences(result),pending:{}})
 return {patch,result}
}
const variants:[string,PreferencePatch,Key[],PreferencePatch][]=[
 ['A01 font21/cloud26',{[font]:21},[font],{}],
 ['A02 paper/night',{[theme]:'paper'},[theme],{}],
 ['A03 font null',{[font]:null},[font],{}],
 ['A04 theme null',{[theme]:null},[theme],{}],
 ['A05 both conflict',{[font]:21,[theme]:'paper'},[font,theme],{}],
 ['A06 protected font + ordinary theme',{[font]:21,[theme]:'day'},[font],{[theme]:'day'}],
 ['A07 protected theme + ordinary font',{[theme]:'paper',[font]:29},[theme],{[font]:29}],
 ['A08 ordinary font29',{[font]:29},[],{[font]:29}],
 ['A09 ordinary theme,null,both',{[theme]:null,[font]:29},[],{[theme]:null,[font]:29}],
]
it.each(variants)('RC13-FIX A %s legacy projection preserves only genuinely ordinary pending',async(_name,p,keys,ordinary)=>{
 const base={[font]:26,[theme]:'night'},f=fixture(base,true);await db.preferences.put(seed('a',p,keys,base))
 const a=newStore();await a.initialize('a');await a.sync();a.$dispose()
 const old=await oldClient('a',base)
 console.log('A LEGACY PROJECTION',JSON.stringify({case:_name,p,keys,ordinary,old,server:f.server,physical:await db.preferences.get('a')}))
 expect(old.patch).toEqual(ordinary)
 for(const k of keys)expect(old.result[k]).toBe(base[k])
})
it('RC13-FIX A12 whole-row legacy puts cannot erase durable protected identity and reupgrade must not PATCH21',async()=>{
 const f=fixture();await db.preferences.put(seed('a',{[font]:21},[font]));let a=newStore();await a.initialize('a');a.$dispose()
 const old=await oldClient('a',f.server);f.change(old.patch);expect(old.patch).toEqual({})
 a=newStore();await a.initialize('a');await a.retry();expect(f.requests).toEqual([]);expect(f.server[font]).toBe(26);expect(a.error).toContain('冲突')
})
it('RC13-FIX A16/A26 legacy explicit new font30 survives candidate return with no protected replay',async()=>{
 const f=fixture();await db.preferences.put(seed('a',{[font]:21},[font]));let a=newStore();await a.initialize('a');a.$dispose()
 const old=await oldClient('a',f.server,{[font]:30});f.change(old.patch)
 a=newStore();await a.initialize('a');await a.retry();expect(f.requests).toEqual([]);expect(f.server[font]).toBe(30);expect(a.fontSize).toBe(30);expect(a.saveStatus).toBe('阅读设置已同步')
 // Durable original intent must exist even after the newer legacy user intent supersedes it.
 expect((await db.table('preferenceProtections').get('a')).fields[font]).toMatchObject({value:21,writer:'writer-reader.font_size',status:'superseded'})
})

it('RC13-FIX A10 same owner tabs never send protected writer, explicit peer action resolves and stale peer sees latest',async()=>{
 const f=fixture();await db.preferences.put(seed('a',{[font]:21},[font]));const a=newStore(),b=newStore()
 await Promise.all([a.initialize('a'),b.initialize('a')]);await Promise.all([a.retry(),b.retry()]);expect(f.requests).toEqual([])
 expect(a.error).toContain('冲突');expect(b.error).toContain('冲突');expect((await db.preferenceProtections.get('a'))?.fields[font]).toMatchObject({value:21,writer:'writer-reader.font_size',status:'unresolved'})
 b.setFont(28);await b.sync();await a.retry();await vi.waitFor(()=>expect(a.fontSize).toBe(28))
 expect(f.requests).toEqual([{[font]:28}]);expect(f.server[font]).toBe(28);expect(a.saveStatus).toBe('阅读设置已同步');expect((await db.preferenceProtections.get('a'))?.fields[font]?.status).toBe('superseded')
})
it('RC13-FIX A11 two owners, isolated records and explicitly clearing one owner deletes only its protection',async()=>{
 await db.preferences.put(seed('a',{[font]:21},[font]));await db.preferences.put(seed('b',{[theme]:'paper'},[theme]));const f=fixture(),a=newStore()
 await a.initialize('a');a.$dispose();setSession(s('b'));const b=newStore();await b.initialize('b');b.$dispose()
 expect(f.requests).toEqual([]);expect((await db.preferenceProtections.get('a'))?.fields[font]?.value).toBe(21);expect((await db.preferenceProtections.get('b'))?.fields[theme]?.value).toBe('paper')
 await clearUserCache('a');expect(await db.preferences.get('a')).toBeUndefined();expect(await db.preferenceProtections.get('a')).toBeUndefined()
 expect((await db.preferenceProtections.get('b'))?.fields[theme]).toMatchObject({value:'paper',status:'unresolved'});expect(await db.preferences.get('b')).toBeDefined()
})
it('RC13-FIX A13 old offline ordinary pending survives whole-row overwrite and is synced without activating protected field',async()=>{
 const f=fixture();await db.preferences.put(seed('a',{[font]:21},[font]));let a=newStore();await a.initialize('a');a.$dispose()
 // Old version creates a genuine NEW ordinary pending after projection.
 await db.preferences.put({owner:'a',values:{theme:'green',fontSize:26},pending:{[theme]:'green'}})
 const old=await oldClient('a',f.server);expect(old.patch).toEqual({[theme]:'green'});f.change(old.patch)
 a=newStore();await a.initialize('a');await a.retry();expect(f.requests).toEqual([]);expect(f.server).toEqual({[font]:26,[theme]:'green'})
 expect((await db.preferenceProtections.get('a'))?.fields[font]).toMatchObject({value:21,status:'unresolved'})
})
it('RC13-FIX A14 account reauthentication and legacy whole-row writes preserve protected record only for same owner',async()=>{
 const f=fixture();await db.preferences.put(seed('a',{[font]:21},[font]));let a=newStore();await a.initialize('a');a.$dispose()
 const old=await oldClient('a',f.server);expect(old.patch).toEqual({})
 setSession(s('b'));let b=newStore();await b.initialize('b');expect(b.error).not.toContain('冲突');b.$dispose()
 setSession({...s('a'),access_token:'reauth'});a=newStore();await a.initialize('a');await a.retry();expect(a.error).toContain('冲突');expect(f.requests).toEqual([]);expect(f.server[font]).toBe(26)
 expect((await db.preferenceProtections.get('a'))?.fields[font]?.writer).toBe('writer-reader.font_size')
})
it('RC13-FIX A15 actual v5 to v6 atomic migration preserves earlier tables and v4 native fallback whole-row write cannot erase quarantine',async()=>{
 db.close();await Dexie.delete(db.name)
 const old=new Dexie(db.name)
 old.version(1).stores({chapters:'key, owner, [owner+bookId]',books:'key, owner'});old.version(2).stores({positions:'key, owner'});old.version(3).stores({preferences:'owner'});old.version(4).stores({jobs:'key, owner'});old.version(5).stores({jobClears:'key, owner'})
 await old.open();const v5Rows={chapters:{key:'a:b:0',owner:'a',bookId:'b',index:0,context:'fixture',content:{fixture:true}},books:{key:'a:b',owner:'a',book:{fixture:true},toc:{fixture:true}},positions:{key:'a:b',owner:'a',base:{fixture:true},index:2,offset:6,dirty:true},jobs:{key:'a:b',owner:'a',bookId:'b',job:{id:'fixture-job',status:'running'}},jobClears:{key:'clear-a',owner:'a',token:'fixture-token'}}
 for(const [table,row] of Object.entries(v5Rows))await old.table(table).put(row)
 const protectedRow=seed('a',{[font]:null,[theme]:'day'},[font]);await old.table('preferences').put(protectedRow)
 const ordinary={owner:'b',values:{fontSize:29,theme:'night'},pending:{[font]:29}};await old.table('preferences').put(ordinary);old.close()
 await db.open();expect(db.verno).toBe(6)
 for(const [table,row] of Object.entries(v5Rows))expect(await db.table(table).get(row.key)).toEqual(row)
 expect(await db.preferences.get('b')).toEqual(ordinary)
 expect((await db.preferences.get('a'))?.pending).toEqual({[theme]:'day'})
 expect((await db.preferenceProtections.get('a'))?.fields[font]).toMatchObject({value:null,writer:'writer-reader.font_size',baseline:26,status:'unresolved'})
 const openNative=(version?:number)=>new Promise<IDBDatabase>((resolve,reject)=>{const req=version?indexedDB.open(db.name,version):indexedDB.open(db.name);req.onsuccess=()=>resolve(req.result);req.onerror=()=>reject(req.error)})
 await expect(openNative(40)).rejects.toMatchObject({name:'VersionError'})
 const native=await openNative();expect(native.version).toBe(60)
 await new Promise<void>((resolve,reject)=>{const tx=native.transaction('preferences','readwrite');tx.objectStore('preferences').put({owner:'a',values:{fontSize:26,theme:'day'},pending:{}});tx.oncomplete=()=>resolve();tx.onerror=()=>reject(tx.error)})
 native.close()
 expect((await db.preferenceProtections.get('a'))?.fields[font]).toMatchObject({value:null,writer:'writer-reader.font_size',status:'unresolved'})
 const joined=await readPreferences('a');expect(joined?.pending).toEqual({[font]:null});expect(joined?.values.theme).toBe('day')
})
it('RC13-FIX A17 legacy unrelated explicit change cannot reconnect original protected intent',async()=>{
 const f=fixture();await db.preferences.put(seed('a',{[font]:21},[font]));let a=newStore();await a.initialize('a');a.$dispose()
 const old=await oldClient('a',f.server,{[theme]:'day'});expect(old.patch).toEqual({[theme]:'day'});f.change(old.patch)
 a=newStore();await a.initialize('a');await a.retry();expect(f.requests).toEqual([]);expect(a.theme).toBe('day');expect(a.error).toContain('冲突');expect(f.server[font]).toBe(26)
 expect((await db.preferenceProtections.get('a'))?.fields[font]).toMatchObject({value:21,status:'unresolved'})
})
it.each([21,28])('RC13-FIX A18/A19 true explicit reselect %i resolves the exact protected writer without suppressing same value',async(value)=>{
 const f=fixture();await db.preferences.put(seed('a',{[font]:21},[font]));const a=newStore();await a.initialize('a')
 a.setFont(value);await a.sync();expect(f.requests).toEqual([{[font]:value}]);expect(f.server[font]).toBe(value);expect(a.saveStatus).toBe('阅读设置已同步')
 expect((await db.preferenceProtections.get('a'))?.fields[font]).toMatchObject({value:21,status:'superseded'})
 expect((await db.preferences.get('a'))?.pending).toEqual({})
})
it('RC13-FIX A20 explicit default clears correct null semantics while retaining inactive previous raw null intent',async()=>{
 const f=fixture();await db.preferences.put(seed('a',{[font]:null,[theme]:'paper'},[font,theme]));const a=newStore();await a.initialize('a')
 expect((await db.preferenceProtections.get('a'))?.fields[font]?.value).toBeNull()
 a.restoreDefaults();await a.sync();expect(f.requests).toEqual([{[font]:null,[theme]:null}]);expect(f.server).toEqual({});expect(a.saveStatus).toBe('阅读设置已同步');expect(a.fontSize).toBe(20);expect(a.theme).toBe('paper')
 const q=await db.preferenceProtections.get('a');expect(q?.fields[font]).toMatchObject({value:null,status:'superseded'});expect(q?.fields[theme]).toMatchObject({value:'paper',status:'superseded'})
})
it.each(['protection','projection'])('RC13-FIX A21 %s failure aborts both writes and reports nondurable guard, storage recovery separates old queue safely',async(field)=>{
 const original=seed('a',{[font]:21},[font]);await db.preferences.put(original);const f=fixture();let fail=true
 if(field==='protection'){
  const put=db.preferenceProtections.put.bind(db.preferenceProtections)
  vi.spyOn(db.preferenceProtections,'put').mockImplementation((...args)=>fail?Dexie.Promise.reject(new Error('injected transaction write failure')):put(...args))
 }else{
  const put=db.preferences.put.bind(db.preferences)
  vi.spyOn(db.preferences,'put').mockImplementation((...args)=>fail?Dexie.Promise.reject(new Error('injected transaction write failure')):put(...args))
 }
 const a=newStore();await a.initialize('a');await a.retry()
 expect(f.requests).toEqual([]);expect(a.saveStatus).toContain('保护未确认保存')
 expect(await db.preferenceProtections.get('a')).toBeUndefined();expect(await db.preferences.get('a')).toEqual(original)
 fail=false;await a.retry();expect(f.requests).toEqual([]);expect((await db.preferences.get('a'))?.pending).toEqual({});expect((await db.preferenceProtections.get('a'))?.fields[font]).toMatchObject({value:21,status:'unresolved',baseline:26})
})
it('RC13-FIX A22 transaction interruption after both writes rolls back exactly, then restart completes projection without replay',async()=>{
 const original=seed('a',{[font]:null},[font]);await db.preferences.put(original)
 const originalGuard=await db.preferenceProtections.get('a')
 await expect(db.transaction('rw',[db.preferences,db.preferenceProtections],async()=>{
  const prior=await readPreferences('a');const {protection,invalidProtection,...row}=prior!
  await writePreferences(row,prior);expect((await db.preferences.get('a'))?.pending).toEqual({});expect((await db.preferenceProtections.get('a'))?.fields[font]?.value).toBeNull()
  throw new Error('simulated interruption after both writes, before commit')
 })).rejects.toThrow('simulated interruption')
 expect(await db.preferences.get('a')).toEqual(original);expect(await db.preferenceProtections.get('a')).toEqual(originalGuard)
 db.close();await db.open();const f=fixture(),a=newStore();await a.initialize('a');expect(f.requests).toEqual([]);expect((await db.preferences.get('a'))?.pending).toEqual({});expect((await db.preferenceProtections.get('a'))?.fields[font]?.value).toBeNull()
})
it('RC13-FIX A23 real store unknown-order ACK on storage recovery preserves confirmed baseline and exact pending raw writer durably',async()=>{
 await db.preferences.put({owner:'a',values:{fontSize:21,theme:'paper'},pending:{[font]:21},pendingWriters:{[font]:'unobserved'},confirmedIntent:{[font]:20,[theme]:'paper'}})
 let actual:Model<'Settings'>={[font]:20,[theme]:'paper'},requests:PreferencePatch[]=[],ack!:(v:Model<'Settings'>)=>void
 const g=db.preferences.get.bind(db.preferences),put=db.preferences.put.bind(db.preferences);let fault=true
 vi.spyOn(db.preferences,'get').mockImplementation((...a)=>fault?Dexie.Promise.reject(new Error('baseline unavailable')):g(...a))
 vi.spyOn(db.preferences,'put').mockImplementation((...a)=>fault?Dexie.Promise.reject(new Error('quota unavailable')):put(...a))
 vi.spyOn(api,'settings').mockImplementation(async()=>({...actual}));vi.spyOn(api,'patchSettings').mockImplementation(async p=>{requests.push({...p});actual={...actual,...p};return new Promise(r=>ack=r)})
 let a=newStore();await a.initialize('a');a.setFont(26);await vi.waitFor(()=>expect(ack).toBeTypeOf('function'));fault=false;ack({...actual});await a.sync()
 const row=await g('a'),protection=await db.preferenceProtections.get('a');expect(requests).toEqual([{[font]:26}]);expect(actual[font]).toBe(26)
 expect(row?.pending).toEqual({});expect(row?.values.fontSize).toBe(26);expect(protection?.fields[font]).toMatchObject({value:21,writer:'unobserved',baseline:26,projected:26,status:'unresolved'})
 a.$dispose();a=newStore();await a.initialize('a');await a.retry();expect(requests).toHaveLength(1);expect(a.error).toContain('冲突')
})
it('RC13-FIX A24 three full version projection cycles preserve guard identity and never produce protected PATCH',async()=>{
 const f=fixture();await db.preferences.put(seed('a',{[font]:21},[font]));for(let i=0;i<3;i++){
  const a=newStore();await a.initialize('a');await a.retry();expect(a.error).toContain('冲突');a.$dispose()
  const old=await oldClient('a',f.server);expect(old.patch).toEqual({});expect(old.result[font]).toBe(26)
  expect((await db.preferenceProtections.get('a'))?.fields[font]).toMatchObject({value:21,writer:'writer-reader.font_size',status:'unresolved'})
 }
 expect(f.requests).toEqual([])
})
it('RC13-FIX A25/A26 archived original writer cannot be revived by an old live R4 combined-row late rewrite after explicit candidate resolution',async()=>{
 const f=fixture();const stale=seed('a',{[font]:21},[font]);await db.preferences.put(stale);let a=newStore();await a.initialize('a');a.setFont(28);await a.sync();expect(f.server[font]).toBe(28);a.$dispose()
 await db.preferences.put(stale)
 a=newStore();await a.initialize('a');await a.retry();expect(f.requests).toEqual([{[font]:28}]);expect(f.server[font]).toBe(28);expect(a.fontSize).toBe(28);expect((await db.preferences.get('a'))?.pending).toEqual({})
 expect((await db.preferenceProtections.get('a'))?.fields[font]).toMatchObject({value:21,writer:'writer-reader.font_size',status:'superseded'})
})
it('RC13-FIX invalid or incomplete historical guard is never projected as ordinary pending; explicit valid new selection recovers',async()=>{
 const f=fixture();const malformed={owner:'a',values:null,pending:{[font]:'garbage'},unresolved:{[font]:'marker',[theme]:'missing-value'}} as unknown as CachedPreferences
 await db.preferences.put(malformed);const a=newStore();await a.initialize('a');await a.retry()
 expect(f.requests).toEqual([]);expect(a.error).toContain('冲突');expect((await db.preferences.get('a'))?.pending).toEqual({})
 const record=await db.preferenceProtections.get('a');expect(record?.fields[font]).toMatchObject({value:'garbage',writer:'marker',status:'invalid'});expect(record?.fields[theme]).toMatchObject({writer:'missing-value',status:'invalid'})
 a.setFont(28);await a.sync();expect(f.requests).toEqual([{[font]:28}]);expect((await db.preferenceProtections.get('a'))?.fields[font]?.status).toBe('superseded');expect(a.error).toContain('主题')
 a.setTheme('green');await a.sync();expect(f.requests.slice(1)).toEqual([{[theme]:'green'}]);expect(a.saveStatus).toBe('阅读设置已同步')
})
it('RC13-FIX valid ownerless intent is still ordinary but marker without its writer conservatively protects exact value',async()=>{
 const f=fixture();await db.preferences.put({owner:'a',values:{fontSize:21,theme:'day'},pending:{[font]:21,[theme]:'day'},unresolved:{[font]:'marker-without-writer'}})
 const a=newStore();await a.initialize('a');await a.sync();expect(f.requests).toEqual([{[theme]:'day'}]);expect(f.server[font]).toBe(26)
 expect((await db.preferenceProtections.get('a'))?.fields[font]).toMatchObject({value:21,writer:'marker-without-writer',status:'unresolved'})
 expect((await db.preferences.get('a'))?.pending).toEqual({})
})
it('RC13-FIX corrupt durable guard plus recovered legacy pending cannot be auto replayed; retain both intents until explicit selection',async()=>{
 const f=fixture()
 await db.preferenceProtections.put({owner:'a',revision:'valid-revision',fields:{[font]:{value:21,writer:'',status:'unresolved',projected:26}}})
 await db.preferences.put({owner:'a',values:{fontSize:29,theme:'night'},pending:{[font]:29}})
 const a=newStore();await a.initialize('a');await a.retry();expect(f.requests).toEqual([]);expect(f.server[font]).toBe(26);expect(a.error).toContain('冲突')
 expect((await db.preferences.get('a'))?.pending).toEqual({})
 expect((await db.preferenceProtections.get('a'))?.fields[font]).toMatchObject({value:21,status:'invalid',unverified:{value:29}})
 a.setFont(28);await a.sync();expect(f.requests).toEqual([{[font]:28}]);expect(a.saveStatus).toBe('阅读设置已同步')
 expect((await db.preferenceProtections.get('a'))?.fields[font]).toMatchObject({value:21,status:'superseded',unverified:{value:29}})
})
it('RC13-FIX incomplete marker with inconsistent writer is quarantined, and actual distinct legacy explicit value matching original raw intent supersedes',async()=>{
 const f=fixture();await db.preferences.put({owner:'a',values:{fontSize:21,theme:'night'},pending:{[font]:21},pendingWriters:{[font]:'actual-writer'},unresolved:{[font]:'different-marker'},confirmedIntent:{[font]:26,[theme]:'night'}})
 let a=newStore();await a.initialize('a');expect(f.requests).toEqual([]);expect((await db.preferenceProtections.get('a'))?.fields[font]).toMatchObject({value:21,writer:'actual-writer',status:'unresolved'});a.$dispose()
 const old=await oldClient('a',f.server,{[font]:21});expect(old.patch).toEqual({[font]:21});f.change(old.patch)
 a=newStore();await a.initialize('a');await a.retry();expect(f.requests).toEqual([]);expect(a.fontSize).toBe(21);expect(a.saveStatus).toBe('阅读设置已同步')
 expect((await db.preferenceProtections.get('a'))?.fields[font]).toMatchObject({value:21,status:'superseded'})
})
