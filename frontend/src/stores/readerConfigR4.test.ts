import 'fake-indexeddb/auto'
import Dexie from 'dexie'
import { createPinia } from 'pinia'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { api } from '@/api/reader'
import { getSession, setSession, type Model } from '@/api/client'
import { db, readPreferences, type CachedPreferences } from '@/db/chapters'
import { useReaderConfig } from './readerConfig'
import type { PreferencePatch } from './readerPreferences'
const font='reader.font_size' as const, theme='reader.theme' as const
type Key=keyof PreferencePatch
type Store=ReturnType<typeof useReaderConfig>
const stores:Store[]=[]
const session=(id:string,token=id):Model<'TokensResponse'>=>({access_token:token,refresh_token:id+'-refresh',token_type:'Bearer',expires_in:900,user:{id,username:id,role:'user',token_version:1,created_at:''}})
const newStore=()=>{const s=useReaderConfig(createPinia());stores.push(s);return s}
beforeEach(async()=>{await db.preferences.clear();await db.preferenceProtections.clear();setSession(session('a'));vi.stubGlobal('navigator',{})})
afterEach(()=>{stores.splice(0).forEach(s=>s.$dispose());setSession(null);vi.unstubAllGlobals();vi.useRealTimers();vi.restoreAllMocks()})
type Config={key?:Key;old?:number|string|null;selected?:number|string|null;initial?:Model<'Settings'>;withOtherPending?:boolean;failProtection?:boolean;locked?:boolean;legacy?:boolean}
const has=(o:object,k:string)=>Object.hasOwn(o,k)
async function createConflict(cfg:Config={}){
 const key=cfg.key??font,old=cfg.old===undefined?21:cfg.old,selected=cfg.selected===undefined?26:cfg.selected
 const initial=cfg.initial??{[font]:20,[theme]:'paper'},serverByOwner:Record<string,Model<'Settings'>>={a:{...initial},b:{[font]:20,[theme]:'paper'}}
 const seed:CachedPreferences={owner:'a',values:{theme:key===theme?(old==='night'?'night':'paper'):'paper',fontSize:key===font?(typeof old==='number'?old:20):20},pending:{[key]:old},pendingWriters:{[key]:'unobserved-writer'},confirmedIntent:{[font]:initial[font] as number|null??null,[theme]:initial[theme] as import('./readerPreferences').ReaderTheme|null??null}}
 if(cfg.legacy)delete seed.pendingWriters![key]
 if(cfg.withOtherPending){seed.pending[theme]='green';seed.pendingWriters![theme]='independent-writer';seed.values.theme='green'}
 await db.preferences.put(seed)
 const reads: Array<{owner:string;value:Model<'Settings'>}>=[]
 let failRead=true,failPut=true,failGet=false,failedReads=0,failedPuts=0
 const get=db.preferences.get.bind(db.preferences),put=db.preferences.put.bind(db.preferences)
 vi.spyOn(db.preferences,'get').mockImplementation((...args)=>{if(failRead){failedReads++;return Dexie.Promise.reject(new Error('controlled baseline unavailable'))}return get(...args)})
 vi.spyOn(db.preferences,'put').mockImplementation((...args)=>{if(failPut){failedPuts++;return Dexie.Promise.reject(new Error('controlled quota unavailable'))}return put(...args)})
 if(cfg.locked)vi.stubGlobal('navigator',{locks:{request:async(_key:string,_opts:unknown,callback:()=>Promise<void>)=>callback()}})
 const a=newStore(),requests:Array<{owner:string,patch:PreferencePatch}>=[]
 let firstCommit!:()=>void,firstAck!:()=>void
 let holdRead=false,releaseRead:undefined|(()=>void)
 const readSpy=vi.spyOn(api,'settings').mockImplementation(async()=>{
  const owner=getSession()?.user.id??'a',snapshot={...serverByOwner[owner]}
  reads.push({owner,value:snapshot})
  if(failGet)throw new TypeError('offline')
  if(holdRead)await new Promise<void>(r=>releaseRead=r)
  return snapshot
 })
 const patchSpy=vi.spyOn(api,'patchSettings').mockImplementation(async patch=>{
  const owner=getSession()?.user.id??'a';requests.push({owner,patch:{...patch}})
  if(requests.length===1){
   await new Promise<void>(r=>firstCommit=r)
   serverByOwner[owner]={...serverByOwner[owner],...patch};const snapshot={...serverByOwner[owner]}
   await new Promise<void>(r=>firstAck=r);return snapshot
  }
  serverByOwner[owner]={...serverByOwner[owner],...patch};return {...serverByOwner[owner]}
 })
 await a.initialize('a')
 if(selected===null)a.restoreDefaults();else if(key===font)a.setFont(Number(selected));else a.setTheme(String(selected))
 await vi.waitFor(()=>expect(requests).toHaveLength(1));expect(failedReads).toBeGreaterThan(0);expect(failPut).toBe(true)
 firstCommit();await vi.waitFor(()=>expect(firstAck).toBeTypeOf('function'))
 failRead=false;failPut=Boolean(cfg.failProtection)
 firstAck();await a.sync()
 const intermediate=await readPreferences('a')
 if(cfg.withOtherPending&&selected!==null)expect(requests.slice(1).every(r=>!has(r.patch,key)&&r.patch[theme]==='green')).toBe(true);else expect(requests).toHaveLength(1);expect(serverByOwner.a[key]).toBe(selected);expect(a.error).toContain('未确认');expect(intermediate?.pending[key]).toBe(old)
 if(!cfg.failProtection){expect(has((await get('a'))?.pending??{},key)).toBe(false);expect((await db.preferenceProtections.get('a'))?.fields[key]?.value).toBe(old)}
 console.log('R4 CONFLICT',JSON.stringify({initial,seed,selected,key,failedReads,failedPuts,requests,server:serverByOwner.a,intermediate,status:a.saveStatus,error:a.error}))
 const clearFault=()=>{failRead=false;failPut=false}
 const report=async(label:string,s:Store=a)=>{
  const row=await readPreferences('a')
  console.log('R4 RESULT',JSON.stringify({label,key,initial,seed,selected,failedReads,failedPuts,requests,reads,server:serverByOwner,row,display:{font:s.fontSize,theme:s.theme,status:s.saveStatus,error:s.error}}))
  return row
 }
 const assertNoOld=()=>{expect(requests.slice(1).filter(r=>r.owner==='a'&&has(r.patch,key)&&r.patch[key]===old)).toEqual([]);expect(serverByOwner.a[key]).toBe(selected)}
 const assertProtected=async(s:Store=a)=>{
  assertNoOld();expect(s.saveStatus).not.toBe('阅读设置已同步');expect(s.error).toContain('未确认');const row=await readPreferences('a');expect(row?.pending[key]).toBe(old);if(cfg.legacy)expect(row?.pendingWriters?.[key]).toEqual(expect.any(String));else expect(row?.pendingWriters?.[key]).toBe('unobserved-writer');expect(row?.unresolved?.[key]).toBe(row?.pendingWriters?.[key]);expect(has((await get('a'))?.pending??{},key)).toBe(false);expect((await db.preferenceProtections.get('a'))?.fields[key]).toMatchObject({value:old,writer:row?.pendingWriters?.[key],status:'unresolved'})
 }
 return {a,key,old,selected,serverByOwner,requests,reads,patchSpy,readSpy,report,assertNoOld,assertProtected,clearFault,setPutFail:(b:boolean)=>{failPut=b},failRead:()=>{failRead=true},setGetFail:(b:boolean)=>{failGet=b},holdGet:()=>{holdRead=true},releaseGet:()=>{holdRead=false;releaseRead?.()}}
}
it('R4-U01 actual store reload equivalent to refreshing page never sends old pending',async()=>{
 const f=await createConflict();f.a.$dispose();const b=newStore();await b.initialize('a');await b.sync();await f.report('U01',b);await f.assertProtected(b)
})
it('R4-U02 browser online event does not resend old pending',async()=>{
 const f=await createConflict();window.dispatchEvent(new Event('offline'));window.dispatchEvent(new Event('online'));await f.a.sync();await f.report('U02');await f.assertProtected()
})
it('R4-U03 new tab initialization does not dispatch unobserved writer',async()=>{
 const f=await createConflict(),b=newStore();await b.initialize('a');await f.report('U03',b);await f.assertProtected(b)
})
it('R4-U04 ordinary retry and direct sync do not choose the old value',async()=>{
 const f=await createConflict();await f.a.retry();await f.a.sync();await f.report('U04');await f.assertProtected()
})
it('R4-U05 unrelated theme only is sent; font stays protected',async()=>{
 const f=await createConflict();f.a.setTheme('night');await f.a.sync();await f.report('U05');expect(f.serverByOwner.a[theme]).toBe('night');expect(f.requests.slice(1)).toEqual([{owner:'a',patch:{[theme]:'night'}}]);await f.assertProtected()
})
it('R4-U06 explicit font28 resolves marker, reload and online do not revive',async()=>{
 const f=await createConflict();f.a.setFont(28);await f.a.sync();f.a.$dispose();const b=newStore();await b.initialize('a');window.dispatchEvent(new Event('online'));await b.sync()
 await f.report('U06',b);expect(f.requests).toEqual([{owner:'a',patch:{[font]:26}},{owner:'a',patch:{[font]:28}}]);expect(f.serverByOwner.a[font]).toBe(28);expect(b.fontSize).toBe(28);expect(b.saveStatus).toBe('阅读设置已同步');expect((await db.preferences.get('a'))?.pending).toEqual({});expect((await db.preferences.get('a'))?.unresolved??{}).toEqual({})
})
it('R4-U07 explicit restore defaults preserves null deletion semantics',async()=>{
 const f=await createConflict();f.a.restoreDefaults();await f.a.sync();await f.report('U07')
 expect(f.requests[1]?.patch).toEqual({[theme]:null,[font]:null});expect(f.serverByOwner.a[font]).toBeNull();expect(f.a.fontSize).toBe(20);expect(f.a.saveStatus).toBe('阅读设置已同步');expect((await db.preferences.get('a'))?.unresolved??{}).toEqual({})
})
it('R4-U08 repeated store remount and retry retain protection',async()=>{
 const f=await createConflict();f.a.$dispose();const b=newStore();await b.initialize('a');await b.retry();b.$dispose();const c=newStore();await c.initialize('a');await c.reload();await c.sync();await f.report('U08',c);await f.assertProtected(c)
})
it('R4-U09 ordinary offline pending still automatically syncs on initialization and online',async()=>{
 const requests:PreferencePatch[]=[];vi.spyOn(api,'settings').mockResolvedValue({[font]:20,[theme]:'paper'})
 const patch=vi.spyOn(api,'patchSettings').mockImplementation(async v=>{requests.push(v);if(requests.length===1)throw new TypeError('offline');return {...v,[theme]:'paper'}})
 const a=newStore();await a.initialize('a');a.setFont(25);await a.sync();expect(a.dirty).toBe(true)
 a.$dispose();const b=newStore();await b.initialize('a');await b.sync()
 console.log('R4 NORMAL OFFLINE',JSON.stringify({requests,row:await db.preferences.get('a'),font:b.fontSize,status:b.saveStatus}))
 expect(patch).toHaveBeenCalledTimes(2);expect(requests).toEqual([{[font]:25},{[font]:25}]);expect(b.fontSize).toBe(25);expect(b.saveStatus).toBe('阅读设置已同步')
})
it('R4-U10 preexisting independent pending drains while conflict survives',async()=>{
 const f=await createConflict({withOtherPending:true});await f.a.sync();await f.report('U10');expect(f.requests.slice(1)).toEqual([{owner:'a',patch:{[theme]:'green'}}]);await f.assertProtected()
})
it('R4-U11 same-account session generation refresh preserves marker',async()=>{
 const f=await createConflict();setSession(session('a','replacement'));await f.a.initialize('a');await f.a.retry();await f.report('U11');await f.assertProtected()
})
it('R4-U12 switching owner and back never leaks old conflict',async()=>{
 const f=await createConflict();setSession(session('b'));await f.a.initialize('b');f.a.setFont(30);await f.a.sync();expect(f.serverByOwner.b[font]).toBe(30)
 setSession(session('a','return'));await f.a.initialize('a');await f.a.sync();await f.report('U12');await f.assertProtected();expect(f.requests.filter(r=>r.owner==='b')).toEqual([{owner:'b',patch:{[font]:30}}])
})
it('R4-E01 theme symmetric conflict and independent font edit',async()=>{
 const f=await createConflict({key:theme,old:'night',selected:'green'});f.a.setFont(24);await f.a.sync();await f.report('theme-symmetric');expect(f.requests.slice(1)).toEqual([{owner:'a',patch:{[font]:24}}]);await f.assertProtected()
})
it('R4-E02 null old conflict never automatically deletes effective font',async()=>{
 const f=await createConflict({old:null});await f.a.retry();await f.report('null-old');await f.assertProtected()
})
it('R4-E03 server font initially absent/default, conflict refresh remains protected',async()=>{
 const f=await createConflict({initial:{[theme]:'paper'}});f.a.$dispose();const b=newStore();await b.initialize('a');await f.report('absent-cloud',b);await f.assertProtected(b)
})
it('R4-E04 explicit reselect of equal displayed pending value is a genuine new writer',async()=>{
 const f=await createConflict();await f.a.retry();f.assertNoOld();expect(f.a.fontSize).toBe(21)
 f.a.setFont(21);await f.a.sync();await f.report('explicit-same')
 expect(f.requests).toEqual([{owner:'a',patch:{[font]:26}},{owner:'a',patch:{[font]:21}}]);expect(f.serverByOwner.a[font]).toBe(21);expect(f.a.saveStatus).toBe('阅读设置已同步');expect((await db.preferences.get('a'))?.unresolved??{}).toEqual({})
})
it('R4-E05 cross-tab explicit resolution, stale first tab retry cannot recreate old marker',async()=>{
 const f=await createConflict(),b=newStore();await b.initialize('a');f.assertNoOld()
 b.setFont(28);await b.sync();await f.a.retry();await f.a.sync();await f.report('cross-tab-cleared')
 expect(f.requests).toEqual([{owner:'a',patch:{[font]:26}},{owner:'a',patch:{[font]:28}}]);expect(f.serverByOwner.a[font]).toBe(28)
 await vi.waitFor(()=>expect(f.a.fontSize).toBe(28));expect(f.a.error).not.toContain('冲突');expect(f.a.saveStatus).toBe('阅读设置已同步');expect((await db.preferences.get('a'))?.unresolved??{}).toEqual({})
})
it('R4-E06 actual older in-flight request ACK after explicit resolution does not revive conflict',async()=>{
 await db.preferences.put({owner:'a',values:{theme:'paper',fontSize:21},pending:{[font]:21},pendingWriters:{[font]:'unobserved-writer'},confirmedIntent:{[font]:20,[theme]:'paper'}})
 let server:Model<'Settings'>={[font]:20,[theme]:'paper'},holdOld!:(v:Model<'Settings'>)=>void,holdNew!:(v:Model<'Settings'>)=>void
 vi.spyOn(api,'settings').mockImplementation(async()=>({...server}))
 const requests:PreferencePatch[]=[]
 vi.spyOn(api,'patchSettings').mockImplementation(async patch=>{
  requests.push({...patch})
  if(requests.length===1)return new Promise(r=>holdOld=r)
  if(requests.length===2)return new Promise(r=>holdNew=r)
  server={...server,...patch};return {...server}
 })
 const oldTab=newStore(),oldInit=oldTab.initialize('a');await vi.waitFor(()=>expect(requests).toEqual([{[font]:21}]))
 const get=db.preferences.get.bind(db.preferences),put=db.preferences.put.bind(db.preferences);let fault=true
 vi.spyOn(db.preferences,'get').mockImplementation((...args)=>fault?Dexie.Promise.reject(new Error('baseline unavailable')):get(...args))
 vi.spyOn(db.preferences,'put').mockImplementation((...args)=>fault?Dexie.Promise.reject(new Error('cache unavailable')):put(...args))
 const a=newStore();await a.initialize('a');a.setFont(26);await vi.waitFor(()=>expect(requests).toHaveLength(2))
 server={...server,[font]:26};fault=false;holdNew({...server});await a.sync();expect(a.error).toContain('未确认')
 a.setFont(28);await a.sync();expect(server[font]).toBe(28)
 server={...server,[font]:21};holdOld({...server});await oldInit;await oldTab.sync()
 console.log('R4 LATE ACK',JSON.stringify({requests,server,row:await db.preferences.get('a'),a:{font:a.fontSize,status:a.saveStatus,error:a.error},old:{font:oldTab.fontSize,status:oldTab.saveStatus,error:oldTab.error}}))
 expect(requests).toEqual([{[font]:21},{[font]:26},{[font]:28},{[font]:28}]);expect(server[font]).toBe(28)
 await vi.waitFor(()=>{expect(a.fontSize).toBe(28);expect(oldTab.fontSize).toBe(28)});await a.reload();expect(a.saveStatus).toBe('阅读设置已同步');expect(requests).toHaveLength(4);expect((await db.preferences.get('a'))?.unresolved??{}).toEqual({})
})
it('R4-E07 conflict does not expire with 30-second flight metadata',async()=>{
 const f=await createConflict();vi.useFakeTimers({toFake:['Date']});vi.setSystemTime(Date.now()+31_000)
 await f.a.retry();await f.report('expiry');await f.assertProtected()
})
it('R4-E08 failed marker persistence stays conservative locally and recovers durable guard',async()=>{
 const f=await createConflict({failProtection:true});await f.a.retry();f.assertNoOld()
 await f.report('persist-failed');f.clearFault();await f.a.retry();await f.report('persist-recovered');await f.assertProtected()
 const b=newStore();await b.initialize('a');await f.assertProtected(b);await f.report('persist-recovered-peer',b)
})
it('R4-E09 actual authority GET failure, timeout, recovery and state stay protected',async()=>{
 const f=await createConflict();const reads=f.readSpy.mock.calls.length
 f.setGetFail(true);await f.a.reload();f.setGetFail(false);expect(f.readSpy.mock.calls.length).toBe(reads+1);await f.assertProtected()
 f.holdGet();vi.useFakeTimers({toFake:['setTimeout','clearTimeout']});const pending=f.a.reload()
 await vi.waitFor(()=>expect(f.readSpy.mock.calls.length).toBe(reads+2));await vi.advanceTimersByTimeAsync(15001);await pending;f.releaseGet();vi.useRealTimers()
 await f.a.reload();await f.report('GET recovery');await f.assertProtected()
})
it('R4-E10 Web Locks also preserve the exact conflict writer',async()=>{
 const f=await createConflict({locked:true});await f.a.retry();f.a.setTheme('night');await f.a.sync();await f.report('with-lock');expect(f.requests.slice(1)).toEqual([{owner:'a',patch:{[theme]:'night'}}]);await f.assertProtected()
})
it('R4-E11 simultaneous conflict of both fields: explicit one field only releases its own writer',async()=>{
 const f=await createConflict({selected:null,withOtherPending:true});f.a.setFont(28);await f.a.sync();await f.report('multiple-conflicts-font-only')
 expect(f.requests.slice(1)).toEqual([{owner:'a',patch:{[font]:28}}]);expect(f.serverByOwner.a[theme]).toBeNull();expect(f.a.error).toContain('未确认')
 f.a.setTheme('night');await f.a.sync();expect(f.requests.slice(2)).toEqual([{owner:'a',patch:{[theme]:'night'}}]);expect(f.a.saveStatus).toBe('阅读设置已同步');expect((await db.preferences.get('a'))?.unresolved??{}).toEqual({});await f.report('multiple-conflicts-both-resolved')
})
it.each([false,true])('R4-E12 explicit new writer while protection/local cache write fails, then storage recovery (durable marker failed=%s)',async failProtection=>{
 const f=await createConflict({failProtection});f.setPutFail(true)
 f.a.setFont(28);await f.a.sync();expect(f.serverByOwner.a[font]).toBe(28);expect(f.requests).toEqual([{owner:'a',patch:{[font]:26}},{owner:'a',patch:{[font]:28}}])
 f.clearFault();await f.a.retry();await f.report('explicit-online-only-resolution')
 expect(f.requests).toHaveLength(2);expect(f.serverByOwner.a[font]).toBe(28);expect(f.a.fontSize).toBe(28);expect(f.a.saveStatus).toBe('阅读设置已同步')
 const row=await db.preferences.get('a');expect(row?.pending).toEqual({});expect(row?.unresolved??{}).toEqual({})
})
it.each([false,true])('R4-E13 only independent explicit theme can use online fallback while font conflict persistence fails (%s)',async failProtection=>{
 const f=await createConflict({failProtection});f.setPutFail(true);f.failRead()
 f.a.setTheme('night');await f.a.sync();expect(f.requests).toEqual([{owner:'a',patch:{[font]:26}},{owner:'a',patch:{[theme]:'night'}}])
 f.clearFault();await f.a.retry();await f.report('independent-fallback');expect(f.serverByOwner.a[theme]).toBe('night');await f.assertProtected()
})
it('R4-E14 recovered legacy pending without writer gets a stable guard even after failed initial marker put',async()=>{
 const f=await createConflict({legacy:true,failProtection:true});f.clearFault();await f.a.retry();await f.a.sync();await f.report('legacy-protection-recovered');await f.assertProtected()
 const b=newStore();await b.initialize('a');await f.assertProtected(b)
})
