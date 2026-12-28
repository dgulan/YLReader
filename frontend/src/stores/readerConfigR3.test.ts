import 'fake-indexeddb/auto'
import Dexie from 'dexie'
import { createPinia } from 'pinia'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { api } from '@/api/reader'
import { setSession, type Model } from '@/api/client'
import { db } from '@/db/chapters'
import { useReaderConfig } from './readerConfig'
import type { PreferencePatch } from './readerPreferences'
const session=(id:string,token=id):Model<'TokensResponse'>=>({access_token:token,refresh_token:id+'-refresh',token_type:'Bearer',expires_in:900,user:{id,username:id,role:'user',token_version:1,created_at:''}})
type Store=ReturnType<typeof useReaderConfig>
const stores:Store[]=[]
const newStore=()=>{const s=useReaderConfig(createPinia());stores.push(s);return s}
beforeEach(async()=>{await db.preferences.clear();await db.preferenceProtections.clear();setSession(session('a'));vi.stubGlobal('navigator',{})})
afterEach(()=>{stores.splice(0).forEach(s=>s.$dispose());setSession(null);vi.unstubAllGlobals();vi.useRealTimers();vi.restoreAllMocks()})

type Event={event:string,patch?:PreferencePatch,snapshot?:Model<'Settings'>}
function fixture(initial:Model<'Settings'>,held=2){
 let server={...initial},failNext=false
 const events:Event[]=[]
 const calls:Array<{patch:PreferencePatch,commit:()=>void,ack:()=>void,reject:()=>void}>=[]
 vi.spyOn(api,'settings').mockImplementation(async()=>{events.push({event:'GET',snapshot:{...server}});return {...server}})
 const spy=vi.spyOn(api,'patchSettings').mockImplementation(async patch=>{
  const id=calls.length+1;events.push({event:'request'+id,patch:{...patch}})
  let resolve!:(m:Model<'Settings'>)=>void,reject!:(e:Error)=>void,snapshot:Model<'Settings'>|undefined
  const result=new Promise<Model<'Settings'>>((r,j)=>{resolve=r;reject=j})
  const request={patch:{...patch},commit:()=>{server={...server,...patch};snapshot={...server};events.push({event:'commit'+id,snapshot})},ack:()=>{if(!snapshot)throw Error('ACK without commit');events.push({event:'ACK'+id,snapshot});resolve(snapshot)},reject:()=>{events.push({event:'reject'+id});reject(new TypeError('offline'))}}
  calls.push(request)
  if(id>held){if(failNext){failNext=false;request.reject()}else{request.commit();request.ack()}}
  return result
 })
 return {calls,spy,events,server:()=>server,failNext:()=>{failNext=true}}
}
const font='reader.font_size' as const,theme='reader.theme' as const
const permutations=[
 ['T01','Ac','Aa','Bc','Ba'],['T02','Ac','Bc','Aa','Ba'],['T03','Ac','Bc','Ba','Aa'],
 ['T04','Bc','Ba','Ac','Aa'],['T05','Bc','Ac','Ba','Aa'],['T06','Bc','Ac','Aa','Ba'],
] as const
async function matrix(order:readonly string[],mode='font',failure=false,read?:'get'|'reload'|'initialize'){
 const initial:Model<'Settings'>={[font]:20,[theme]:'paper'},f=fixture(initial),a=newStore(),b=newStore()
 await a.initialize('a');await b.initialize('a')
 if(mode==='theme')a.setTheme('green');else if(mode==='both') {a.setFont(21);a.setTheme('green')}else if(mode==='independent')a.setTheme('green');else a.setFont(21)
 await vi.waitFor(()=>expect(f.calls).toHaveLength(1))
 if(mode==='theme')b.setTheme('night');else if(mode==='null')b.restoreDefaults();else if(mode==='same')b.setFont(21);else if(mode==='both'){b.setFont(26);b.setTheme('night')}else b.setFont(26)
 await vi.waitFor(()=>expect(f.calls).toHaveLength(2))
 if(failure)f.failNext()
 let c:Store|undefined;const acknowledged=new Set<number>()
 for(const event of order){
  const idx=event[0]==='A'?0:1
  if(event[1]==='c')f.calls[idx]!.commit()
  else{f.calls[idx]!.ack();await (idx===0?a:b).sync();acknowledged.add(idx);if(acknowledged.size===1)expect((idx===0?a:b).saveStatus).not.toBe('阅读设置已同步')}
  // Read/start a third tab specifically after the old commit but before ACK.
  if(event==='Ac'&&read){
   const reads=f.events.filter(e=>e.event==='GET').length
   if(read==='initialize'){c=newStore();await c.initialize('a')}
   else{await (idx===0?b:a).reload()}
   expect(f.events.filter(e=>e.event==='GET')).toHaveLength(reads+1)
  }
 }
 const wantFont=mode==='theme'?20:mode==='null'?20:mode==='same'?21:26, wantRaw=mode==='null'?null:wantFont
 const wantTheme=mode==='theme'||mode==='both'?'night':mode==='independent'?'green':'paper'
 if(failure){
  const row=await db.preferences.get('a')
  console.log('R3 FAILURE BEFORE RETRY',JSON.stringify({events:f.events,row,server:f.server(),a:a.saveStatus,b:b.saveStatus}))
  expect(row?.pending).toHaveProperty([font],wantRaw)
  expect([a.saveStatus,b.saveStatus]).not.toEqual(['阅读设置已同步','阅读设置已同步'])
  const n=f.calls.length;await new Promise(r=>setTimeout(r,25));expect(f.calls).toHaveLength(n)
  await b.retry()
  if(a.error)await a.retry()
 }
 console.log('R3 MATRIX',JSON.stringify({order,mode,read,events:f.events,server:f.server(),row:await db.preferences.get('a'),a:{font:a.fontSize,theme:a.theme,status:a.saveStatus},b:{font:b.fontSize,theme:b.theme,status:b.saveStatus}}))
 expect(f.server()[font]).toBe(wantRaw);expect(f.server()[theme]).toBe(mode==='null'?null:wantTheme)
 await vi.waitFor(async()=>{const final=await db.preferences.get('a');expect(final?.values).toEqual({fontSize:wantFont,theme:wantTheme});expect(final?.pending).toEqual({});expect(final?.inFlight).toEqual({});expect(final?.overlapRisk??{}).toEqual({});expect(a.fontSize).toBe(wantFont);expect(b.fontSize).toBe(wantFont);expect(a.theme).toBe(wantTheme);expect(b.theme).toBe(wantTheme);expect(a.saveStatus).toBe('阅读设置已同步');expect(b.saveStatus).toBe('阅读设置已同步')})
 if(c)await vi.waitFor(()=>expect(c!.fontSize).toBe(wantFont))
 expect(f.calls.length).toBeLessThanOrEqual(failure?5:4)
 if(mode==='same'||mode==='independent')expect(f.calls).toHaveLength(2)
 for(const call of f.calls.slice(2)){
  for(const [k,v] of Object.entries(call.patch))expect(v).toBe(k===font?wantRaw:mode==='null'?null:wantTheme)
 }
}
it.each(permutations)('R3-T %s all independent commit/ACK orders',async(_name,...order)=>matrix(order))
it.each(['theme','null','same','both','independent'] as const)('R3-T06 extension %s',async mode=>matrix(['Bc','Ac','Aa','Ba'],mode))
it('R3-T06 correction failure and explicit retry',async()=>matrix(['Bc','Ac','Aa','Ba'],'font',true))
it('R3-T06 new tab initializes during old commit/ACK split',async()=>matrix(['Bc','Ac','Aa','Ba'],'font',false,'initialize'))

function faultPut(){
 const put=db.preferences.put.bind(db.preferences);let fail=false,failures=0
 vi.spyOn(db.preferences,'put').mockImplementation((...args)=>{if(fail){failures++;return Dexie.Promise.reject(new Error('controlled local quota'))}return put(...args)})
 return {set:(v:boolean)=>{fail=v},failures:()=>failures}
}
async function storage(mode:string,initial:Model<'Settings'>={[font]:20,[theme]:'paper'},edit:(s:Store)=>void=s=>s.setFont(26),want:PreferencePatch={[font]:26}){
 const f=fixture(initial,1),a=newStore();await a.initialize('a');const q=faultPut()
 if(mode!=='S01'&&mode!=='S06')q.set(true)
 edit(a);await vi.waitFor(()=>expect(f.calls).toHaveLength(1))
 const before=await db.preferences.get('a')
 if(mode!=='S01'&&mode!=='S06'){expect(q.failures()).toBeGreaterThan(0);expect(before?.pending).toEqual({});expect(before?.inFlight).toEqual({})}
 if(mode==='S06'){expect(Object.keys(before?.inFlight??{})).toHaveLength(1);q.set(true)}
 if(mode==='S03'||mode==='S05'||mode==='S07'){
  if(mode==='S05')q.set(false)
  f.calls[0]!.reject();await a.sync()
  expect(a.dirty).toBe(true);expect(a.saveStatus).not.toBe('阅读设置已同步')
  if(mode==='S07'){f.failNext();await a.retry();expect(a.dirty).toBe(true);q.set(false);await a.retry()}
  else if(mode==='S05'){expect((await db.preferences.get('a'))?.pending).toMatchObject(want);await a.retry()}
 }else{
  f.calls[0]!.commit()
  if(mode==='S04'||mode==='S08'||mode==='S09')q.set(false)
  let b:Store|undefined
  if(mode==='S08'){a.setFont(28);want={[font]:28}}
  if(mode==='S09'){b=newStore();await b.initialize('a');b.setFont(29);await b.sync();want={[font]:29}}
  f.calls[0]!.ack();await a.sync()
  const row=await db.preferences.get('a')
  console.log('R3 STORAGE',JSON.stringify({mode,initial,want,failures:q.failures(),before,events:f.events,server:f.server(),row,status:a.saveStatus,font:a.fontSize}))
  expect(f.server()).toMatchObject(want);expect(a.dirty).toBe(false)
  if(mode==='S02'||mode==='S06')expect(a.saveStatus).toContain('本机缓存不可用')
  else{await vi.waitFor(()=>expect(a.saveStatus).toBe('阅读设置已同步'));expect(row?.pending).toEqual({});expect(row?.inFlight).toEqual({})}
  if(b)await vi.waitFor(()=>expect(b!.fontSize).toBe(29))
  if(mode==='S01'||mode==='S02'||mode==='S04'||mode==='S06')expect(f.calls).toHaveLength(1)
 }
 console.log('R3 STORAGE END',JSON.stringify({mode,failures:q.failures(),events:f.events,server:f.server(),row:await db.preferences.get('a'),status:a.saveStatus}))
 if(mode==='S03'){expect(a.saveStatus).toContain('本机也未确认保存')}
 else{expect(f.server()).toMatchObject(want);expect(a.dirty).toBe(false)}
}
it.each(['S01','S02','S03','S04','S05','S06','S07','S08','S09'])('R3-S %s storage recovery matrix',async mode=>storage(mode))
it('R3-S04 absent font recovery',async()=>storage('S04',{[theme]:'paper'}))
it('R3-S04 explicit null font recovery',async()=>storage('S04',{[font]:null,[theme]:'paper'}))
it('R3-S04 theme night→green recovery',async()=>storage('S04',{[font]:20,[theme]:'night'},s=>s.setTheme('green'),{[theme]:'green'}))
it('R3-S04 restore defaults recovery',async()=>storage('S04',{[font]:24,[theme]:'night'},s=>s.restoreDefaults(),{[font]:null,[theme]:null}))
it('R3-S04 multi-field recovery',async()=>storage('S04',{[font]:20,[theme]:'night'},s=>{s.setTheme('green');s.setFont(26)},{[font]:26,[theme]:'green'}))
it('R3-T04 full reload after old commit before ACK preserves latest intent',async()=>matrix(['Bc','Ba','Ac','Aa'],'font',false,'reload'))
it('R3-T abandoned flight expiration and clean recovery',async()=>{
 const f=fixture({[font]:20,[theme]:'paper'},1),a=newStore()
 await a.initialize('a');a.setFont(21);await vi.waitFor(()=>expect(f.calls).toHaveLength(1))
 a.$dispose();f.calls[0]!.commit();f.calls[0]!.ack();await a.sync()
 vi.useFakeTimers({toFake:['Date']});vi.setSystemTime(Date.now()+31_000)
 const b=newStore();await b.initialize('a');await b.sync()
 expect(f.server()[font]).toBe(21);expect(b.fontSize).toBe(21);expect((await db.preferences.get('a'))?.inFlight).toEqual({});expect(b.dirty).toBe(false)
})
it('R3-S06 restores shared ACK state after local quota recovery without replay',async()=>{
 const f=fixture({[font]:20,[theme]:'paper'},1),a=newStore();await a.initialize('a');const q=faultPut()
 a.setFont(26);await vi.waitFor(()=>expect(f.calls).toHaveLength(1))
 q.set(true);f.calls[0]!.commit();f.calls[0]!.ack();await a.sync()
 expect(a.saveStatus).toContain('本机缓存不可用');expect(q.failures()).toBeGreaterThan(0);expect(a.dirty).toBe(false)
 q.set(false);await a.retry()
 console.log('R3 S06 RECOVERY',JSON.stringify({events:f.events,row:await db.preferences.get('a'),status:a.saveStatus}))
 expect(f.calls).toHaveLength(1);expect(f.server()[font]).toBe(26);expect(a.fontSize).toBe(26)
 const final=await db.preferences.get('a');expect(final?.values.fontSize).toBe(26);expect(final?.pending).toEqual({});expect(final?.inFlight).toEqual({});expect(final?.overlapRisk??{}).toEqual({});expect(a.saveStatus).toBe('阅读设置已同步')
})
it.each(['same-owner','different-owner'] as const)('R3-S local-only old ACK after session cancellation: %s',async kind=>{
 const f=fixture({[font]:20,[theme]:'paper'},1),a=newStore();await a.initialize('a');const q=faultPut();q.set(true)
 a.setFont(26);await vi.waitFor(()=>expect(f.calls).toHaveLength(1));expect(q.failures()).toBeGreaterThan(0);f.calls[0]!.commit();q.set(false)
 const next=kind==='same-owner'?'a':'b'
 setSession(session(next,'replacement-session'));await a.initialize(next)
 a.setFont(28);await a.sync();const count=f.calls.length;f.calls[0]!.ack();await a.sync()
 expect(a.fontSize).toBe(28);expect(f.server()[font]).toBe(28);expect(f.calls).toHaveLength(count)
 expect(await db.preferences.get(next)).toMatchObject({values:{fontSize:28},pending:{}})
})
it('R3-T06 known overlapping ACK plus local quota and correction failure never reports synchronized',async()=>{
 const f=fixture({[font]:20,[theme]:'paper'}),a=newStore(),b=newStore()
 await a.initialize('a');await b.initialize('a');a.setFont(21);await vi.waitFor(()=>expect(f.calls).toHaveLength(1));b.setFont(26);await vi.waitFor(()=>expect(f.calls).toHaveLength(2))
 f.calls[1]!.commit();f.calls[0]!.commit();f.calls[0]!.ack();await a.sync()
 const q=faultPut();q.set(true);f.failNext();f.calls[1]!.ack();await b.sync()
 console.log('R3 COMBINED FAILURE',JSON.stringify({events:f.events,server:f.server(),row:await db.preferences.get('a'),status:b.saveStatus}))
 expect(q.failures()).toBeGreaterThan(0);expect(b.dirty).toBe(true);expect(b.saveStatus).not.toBe('阅读设置已同步');expect(b.saveStatus).not.toContain('云端已同步')
 q.set(false);await b.retry()
 expect(f.server()[font]).toBe(26);expect(b.fontSize).toBe(26);const row=await db.preferences.get('a');expect(row?.pending).toEqual({});expect(row?.inFlight).toEqual({});expect(row?.overlapRisk??{}).toEqual({});expect(f.calls.length).toBeLessThanOrEqual(5)
})
it('R3-S04 unreadable shared baseline does not invent a newer writer from the recovered old record',async()=>{
 await db.preferences.put({owner:'a',values:{theme:'paper',fontSize:20},pending:{},confirmed:'old',confirmedIntent:{[font]:20,[theme]:'paper'},confirmedWriters:{[font]:'historical-user-writer'}})
 const f=fixture({[font]:20,[theme]:'paper'},1),a=newStore()
 const get=db.preferences.get.bind(db.preferences);let failRead=true
 vi.spyOn(db.preferences,'get').mockImplementation((...args)=>failRead?Dexie.Promise.reject(new Error('controlled read failure')):get(...args))
 const q=faultPut();q.set(true);await a.initialize('a');a.setFont(26);await vi.waitFor(()=>expect(f.calls).toHaveLength(1));f.calls[0]!.commit()
 failRead=false;q.set(false);f.calls[0]!.ack();await a.sync()
 expect(f.calls).toHaveLength(1);expect(f.server()[font]).toBe(26);expect(a.fontSize).toBe(26)
 const row=await db.preferences.get('a');expect(row?.pending).toEqual({});expect(row?.inFlight).toEqual({});expect(row?.overlapRisk??{}).toEqual({});expect(row?.values.fontSize).toBe(26)
})
it('R3-S09 later shared user edit survives a GET of an unregistered older commit before ACK',async()=>{
 const f=fixture({[font]:20,[theme]:'paper'},1),a=newStore(),b=newStore();await a.initialize('a');await b.initialize('a')
 const q=faultPut();q.set(true);a.setFont(26);await vi.waitFor(()=>expect(f.calls).toHaveLength(1));expect(q.failures()).toBeGreaterThan(0)
 q.set(false);b.setFont(29);await b.sync();expect(f.server()[font]).toBe(29)
 f.calls[0]!.commit();expect(f.server()[font]).toBe(26)
 await b.reload();expect(f.events.filter(e=>e.event==='GET').at(-1)?.snapshot?.[font]).toBe(26)
 f.calls[0]!.ack();await a.sync()
 console.log('R3 S09 UNREGISTERED OLD COMMIT+GET',JSON.stringify({events:f.events,server:f.server(),row:await db.preferences.get('a')}))
 expect(f.server()[font]).toBe(29)
 await vi.waitFor(async()=>{expect(a.fontSize).toBe(29);expect(b.fontSize).toBe(29);const row=await db.preferences.get('a');expect(row?.pending).toEqual({});expect(row?.inFlight).toEqual({})})
 expect(f.calls).toHaveLength(3)
})
it('R3-T06 registration-only local failure cannot lose the newer writer when an early corrective attempt fails',async()=>{
 const f=fixture({[font]:20,[theme]:'paper'}),a=newStore(),b=newStore();await a.initialize('a');await b.initialize('a')
 a.setFont(21);await vi.waitFor(()=>expect(f.calls).toHaveLength(1))
 const put=db.preferences.put.bind(db.preferences);let faults=0
 vi.spyOn(db.preferences,'put').mockImplementation((item,key)=>{
  if(!faults&&Object.values(item.inFlight??{}).some(x=>x.fields[font]===26)){faults++;return Dexie.Promise.reject(new Error('only in-flight registration unavailable'))}
  return put(item,key)
 })
 b.setFont(26);await vi.waitFor(()=>expect(f.calls).toHaveLength(2));expect(faults).toBe(1)
 const pre=await db.preferences.get('a');expect(pre?.pending[font]).toBe(26);expect(Object.values(pre?.inFlight??{}).some(x=>x.fields[font]===26)).toBe(false)
 f.calls[1]!.commit();f.calls[0]!.commit();f.failNext();f.calls[0]!.ack();await a.sync();f.calls[1]!.ack();await b.sync()
 console.log('R3 REGISTRATION-ONLY',JSON.stringify({events:f.events,server:f.server(),row:await db.preferences.get('a'),a:a.saveStatus,b:b.saveStatus}))
 if(a.error)await a.retry()
 expect(f.server()[font]).toBe(26);await vi.waitFor(async()=>{const row=await db.preferences.get('a');expect(row?.pending).toEqual({});expect(row?.inFlight).toEqual({});expect(row?.overlapRisk??{}).toEqual({});expect(a.fontSize).toBe(26);expect(b.fontSize).toBe(26)})
 expect(f.calls.length).toBeLessThanOrEqual(5)
})
it('R3-T06 observed earlier registered writer can overwrite a later entirely unregistered cloud request before its ACK',async()=>{
 const f=fixture({[font]:20,[theme]:'paper'}),a=newStore(),b=newStore();await a.initialize('a');await b.initialize('a')
 a.setFont(21);await vi.waitFor(()=>expect(f.calls).toHaveLength(1));await vi.waitFor(()=>expect(b.fontSize).toBe(21))
 const q=faultPut();q.set(true);b.setFont(26);await vi.waitFor(()=>expect(f.calls).toHaveLength(2));expect(q.failures()).toBeGreaterThan(0);q.set(false)
 f.calls[1]!.commit();f.calls[0]!.commit();f.calls[0]!.ack();await a.sync();f.calls[1]!.ack();await b.sync()
 console.log('R3 UNREGISTERED LATER WRITER',JSON.stringify({events:f.events,server:f.server(),row:await db.preferences.get('a'),a:a.saveStatus,b:b.saveStatus}))
 expect(f.server()[font]).toBe(26);await vi.waitFor(async()=>{const row=await db.preferences.get('a');expect(row?.pending).toEqual({});expect(row?.inFlight).toEqual({});expect(row?.overlapRisk??{}).toEqual({});expect(a.fontSize).toBe(26);expect(b.fontSize).toBe(26)})
 expect(f.calls).toHaveLength(3)
})
it('R3-S04 unknown baseline plus a recovered competing pending writer stays uncertain instead of reversing the accepted cloud edit',async()=>{
 await db.preferences.put({owner:'a',values:{theme:'paper',fontSize:21},pending:{[font]:21},pendingWriters:{[font]:'unobserved-writer'},confirmedIntent:{[font]:20,[theme]:'paper'}})
 const f=fixture({[font]:20,[theme]:'paper'},1),a=newStore()
 const get=db.preferences.get.bind(db.preferences);let failRead=true
 vi.spyOn(db.preferences,'get').mockImplementation((...args)=>failRead?Dexie.Promise.reject(new Error('controlled baseline unavailable')):get(...args))
 const q=faultPut();q.set(true);await a.initialize('a');a.setFont(26);await vi.waitFor(()=>expect(f.calls).toHaveLength(1));f.calls[0]!.commit()
 failRead=false;q.set(false);f.calls[0]!.ack();await a.sync()
 console.log('R3 UNKNOWN ORDER',JSON.stringify({events:f.events,server:f.server(),row:await db.preferences.get('a'),status:a.saveStatus,error:a.error}))
 expect(f.calls).toHaveLength(1);expect(f.server()[font]).toBe(26);expect(a.saveStatus).not.toBe('阅读设置已同步');expect(a.error).toContain('未确认')
 // The user explicitly chooses the final value rather than an automatic
 // reversal based on an order that could not be observed.
 a.setFont(26);await a.sync();expect(f.server()[font]).toBe(26);expect(a.fontSize).toBe(26);expect(a.saveStatus).toBe('阅读设置已同步')
})
