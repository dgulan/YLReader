import { effectScope, ref } from 'vue'
import { beforeEach, afterEach, expect, it, vi, type MockInstance } from 'vitest'
import { api } from '@/api/reader'
import { ApiError, setSession, type Model } from '@/api/client'
import { useBookEditor } from './bookEditor'

type Mapping=Model<'BookSourceMapping'>
const active:Mapping={id:'active',book_id:'book',source_id:'active-src',book_url:'https://example.test/active',sync_status:'active'}
const backup:Mapping={id:'backup',book_id:'book',source_id:'src-b',book_url:'https://example.test/backup',sync_status:'pending'}
const other:Mapping={id:'other',book_id:'book',source_id:'src-b',book_url:'https://example.test/other',sync_status:'pending'}
const scopes:ReturnType<typeof effectScope>[]=[]
const session=(id:string)=>setSession({access_token:'fixture',user:{id,username:id,role:'user',created_at:''}})
let server:Mapping[]
let list:MockInstance<typeof api.mappings>
let add:MockInstance<typeof api.addMapping>
let remove:MockInstance<typeof api.deleteMapping>
function open(id='book'){const scope=effectScope();scopes.push(scope);return {scope,editor:scope.run(()=>useBookEditor(ref(id)))!}}
async function start(id='book'){const x=open(id);await x.editor.load();return x}
function pendingCount(){return Object.keys(sessionStorage).filter(k=>k.includes('unconfirmed-reader')).length}
beforeEach(()=>{
 sessionStorage.clear();session('owner-a');server=[active]
 vi.spyOn(api,'book').mockImplementation(async id=>({id,name:'测试书',book_type:'online',status:'unknown',version:1,active_source_id:'active-src'} as Model<'Book'>))
 vi.spyOn(api,'sources').mockResolvedValue({items:[],page:1,page_size:100,total:0})
 list=vi.spyOn(api,'mappings').mockImplementation(async()=>server)
 add=vi.spyOn(api,'addMapping').mockImplementation(async(_id,body)=>({...backup,source_id:body.source_id,book_url:body.book_url}))
 remove=vi.spyOn(api,'deleteMapping').mockResolvedValue(undefined)
})
afterEach(()=>{scopes.splice(0).forEach(s=>s.stop());setSession(null);sessionStorage.clear();vi.useRealTimers();vi.restoreAllMocks()})
it('D01 committed add but ACK lost preserves uncertainty and stops blind repeat',async()=>{
 const {editor:e}=await start()
 add.mockImplementationOnce(async()=>{server=[active,backup];throw new TypeError('lost ack')})
 expect(await e.addBackupMapping(backup.source_id,backup.book_url)).toBe(false)
 expect(e.mappingError.value).toContain('结果待确认')
 expect(pendingCount()).toBe(1)
 expect(await e.addBackupMapping(backup.source_id,backup.book_url)).toBe(false)
 expect(add).toHaveBeenCalledTimes(1)
 await e.load();expect(e.mappings.value).toContainEqual(backup);expect(pendingCount()).toBe(0)
})
it('D02 committed delete but ACK lost preserves uncertainty and stops blind repeat',async()=>{
 server=[active,backup];const {editor:e}=await start()
 remove.mockImplementationOnce(async()=>{server=[active];throw new TypeError('lost ack')})
 expect(await e.removeBackupMapping(backup)).toBe(false)
 expect(e.mappingError.value).toContain('结果待确认')
 expect(await e.removeBackupMapping(backup)).toBe(false);expect(remove).toHaveBeenCalledTimes(1)
 await e.load();expect(e.mappings.value).toEqual([active]);expect(pendingCount()).toBe(0)
})
it('D03 add writes durable intent before call, deadline leaves fence even before writer settles',async()=>{
 vi.useFakeTimers();const {editor:e}=await start()
 let finish!:(m:Mapping)=>void;let persisted=0
 add.mockImplementationOnce(()=>{persisted=pendingCount();return new Promise(r=>finish=r)})
 const write=e.addBackupMapping(backup.source_id,backup.book_url);await vi.advanceTimersByTimeAsync(15001)
 expect(persisted).toBe(1);expect(await write).toBe(false);expect(e.mappingBusy.value).toBe(false)
 await e.load();expect(await e.addBackupMapping(backup.source_id,backup.book_url)).toBe(false);expect(add).toHaveBeenCalledTimes(1)
 server=[active,backup];finish(backup);await e.load();expect(pendingCount()).toBe(0)
})
it('D04 delete deadline without writer settlement does not clear fence when row still exists',async()=>{
 vi.useFakeTimers();server=[active,backup];const {editor:e}=await start()
 let finish!:()=>void;remove.mockImplementationOnce(()=>new Promise(r=>finish=r))
 const write=e.removeBackupMapping(backup);await vi.advanceTimersByTimeAsync(15001)
 expect(await write).toBe(false);expect(e.mappingBusy.value).toBe(false)
 await e.load();expect(await e.removeBackupMapping(backup)).toBe(false);expect(remove).toHaveBeenCalledTimes(1)
 server=[active];finish();await e.load();expect(pendingCount()).toBe(0)
})
it('D05 unknown disconnect where write did not reach server must not treat absence as proof of failure',async()=>{
 const {editor:e}=await start();add.mockRejectedValueOnce(new TypeError('network offline'))
 await e.addBackupMapping(backup.source_id,backup.book_url);await e.load()
 expect(await e.addBackupMapping(backup.source_id,backup.book_url)).toBe(false);expect(add).toHaveBeenCalledTimes(1)
})
it('D06 missing ACK fence remains through editor dispose / modal reopen',async()=>{
 const a=await start();add.mockRejectedValueOnce(new ApiError(503,'internal_error',null));await a.editor.addBackupMapping(backup.source_id,backup.book_url)
 a.scope.stop();const b=await start();expect(b.editor.mappingError.value).toContain('结果待确认')
 expect(await b.editor.addBackupMapping(backup.source_id,backup.book_url)).toBe(false);expect(add).toHaveBeenCalledTimes(1)
})
it('D07 fresh editor reads persistent exact intent from native session storage after remount',async()=>{
 const a=await start();add.mockRejectedValueOnce(new TypeError('lost ack'));await a.editor.addBackupMapping(backup.source_id,backup.book_url)
 const witness=Object.keys(sessionStorage).find(k=>k.includes('unconfirmed-reader'));expect(witness).toBeTruthy()
 const intent=JSON.parse(sessionStorage.getItem(witness!)!);expect(intent).toMatchObject({source:backup.source_id,url:backup.book_url})
 a.scope.stop();const b=await start();expect(await b.editor.addBackupMapping(backup.source_id,backup.book_url)).toBe(false)
})
it('D08 repeated click while pending and after unknown response sends only once',async()=>{
 const {editor:e}=await start();let fail!:(e:Error)=>void;add.mockImplementationOnce(()=>new Promise((_,rej)=>fail=rej))
 const first=e.addBackupMapping(backup.source_id,backup.book_url);expect(await e.addBackupMapping(backup.source_id,backup.book_url)).toBe(false)
 await Promise.resolve();fail(new TypeError('lost'));await first
 expect(await e.addBackupMapping(backup.source_id,backup.book_url)).toBe(false);expect(add).toHaveBeenCalledTimes(1)
})
it('D09 failed authority GET does not clear prior unknown fence',async()=>{
 const {editor:e}=await start();add.mockRejectedValueOnce(new TypeError('lost'));await e.addBackupMapping(backup.source_id,backup.book_url)
 list.mockRejectedValueOnce(new TypeError('GET lost'));await e.load()
 expect(await e.addBackupMapping(backup.source_id,backup.book_url)).toBe(false);expect(add).toHaveBeenCalledTimes(1);expect(pendingCount()).toBe(1)
})
it('D10 earlier GET without target cannot release in-flight unknown operation',async()=>{
 const {editor:e}=await start();add.mockRejectedValueOnce(new TypeError('lost'));await e.addBackupMapping(backup.source_id,backup.book_url)
 await e.load();expect(pendingCount()).toBe(1)
 expect(await e.addBackupMapping(backup.source_id,backup.book_url)).toBe(false);expect(add).toHaveBeenCalledTimes(1)
})
it('D11 authority confirms exact added URL, not sibling with same source',async()=>{
 const {editor:e}=await start();add.mockRejectedValueOnce(new TypeError('lost'));await e.addBackupMapping(backup.source_id,backup.book_url)
 server=[active,other];await e.load();expect(pendingCount()).toBe(1)
 server=[active,other,backup];await e.load();expect(pendingCount()).toBe(0);expect(e.mappings.value).toContainEqual(backup)
})
it('D12 authority confirms deletion only by exact mapping id absence; sibling survives',async()=>{
 server=[active,backup,other];const {editor:e}=await start();remove.mockRejectedValueOnce(new TypeError('lost'));await e.removeBackupMapping(backup)
 await e.load();expect(pendingCount()).toBe(1)
 server=[active,other];await e.load();expect(pendingCount()).toBe(0);expect(e.mappings.value).toEqual([active,other])
})
it.each([400,409,422])('D13 definite HTTP %i permits explicit manual retry without fence',async(status)=>{
 const {editor:e}=await start();add.mockRejectedValueOnce(new ApiError(status,'validation_error',null));expect(await e.addBackupMapping(backup.source_id,backup.book_url)).toBe(false)
 expect(pendingCount()).toBe(0);expect(await e.addBackupMapping(backup.source_id,backup.book_url)).toBe(true);expect(add).toHaveBeenCalledTimes(2)
})
it('D14 unknown exact URL does not block deliberate new URL add',async()=>{
 const {editor:e}=await start();add.mockRejectedValueOnce(new TypeError('lost'));await e.addBackupMapping(backup.source_id,backup.book_url)
 expect(await e.addBackupMapping(other.source_id,other.book_url)).toBe(true);expect(add).toHaveBeenCalledTimes(2);expect(pendingCount()).toBe(1)
 expect(await e.addBackupMapping(backup.source_id,backup.book_url)).toBe(false)
})
it('D15 unknown deletion of one URL does not block same source sibling id',async()=>{
 server=[active,backup,other];const {editor:e}=await start();remove.mockRejectedValueOnce(new TypeError('lost'));await e.removeBackupMapping(backup)
 expect(await e.removeBackupMapping(other)).toBe(true);expect(remove).toHaveBeenCalledTimes(2)
 expect(await e.removeBackupMapping(backup)).toBe(false);expect(pendingCount()).toBe(1)
})
it('D16 unconfirmed scope is per account/book, not other book or other account',async()=>{
 const a=await start();add.mockRejectedValueOnce(new TypeError('lost'));await a.editor.addBackupMapping(backup.source_id,backup.book_url)
 const b=await start('another');expect(await b.editor.addBackupMapping(backup.source_id,backup.book_url)).toBe(true)
 session('owner-b');const c=await start();expect(await c.editor.addBackupMapping(backup.source_id,backup.book_url)).toBe(true)
 expect(pendingCount()).toBe(1)
})
it('D17 active source protection unchanged',async()=>{
 const {editor:e}=await start();expect(await e.removeBackupMapping(active)).toBe(false);expect(remove).not.toHaveBeenCalled();expect(pendingCount()).toBe(0)
})
it('D18 acknowledged POST clears fence even if list refresh fails; confirmed row retained',async()=>{
 const {editor:e}=await start();list.mockRejectedValueOnce(new TypeError('GET lost'))
 expect(await e.addBackupMapping(backup.source_id,backup.book_url)).toBe(true);expect(e.mappings.value).toContainEqual(backup);expect(e.mappingNotice.value).toContain('列表未能刷新');expect(pendingCount()).toBe(0)
})
it('D19 logout and reauth same owner preserves unresolved while other account may edit',async()=>{
 const a=await start();add.mockRejectedValueOnce(new TypeError('lost'));await a.editor.addBackupMapping(backup.source_id,backup.book_url);a.scope.stop()
 setSession(null);session('other');const b=await start();expect(await b.editor.addBackupMapping(backup.source_id,backup.book_url)).toBe(true);b.scope.stop()
 setSession(null);session('owner-a');const c=await start();expect(await c.editor.addBackupMapping(backup.source_id,backup.book_url)).toBe(false);expect(add).toHaveBeenCalledTimes(2)
})
it('D21 storage failure before transmission fails closed, not an unprotected write',async()=>{
 const {editor:e}=await start();vi.spyOn(Storage.prototype,'setItem').mockImplementationOnce(()=>{throw new DOMException('quota','QuotaExceededError')})
 expect(await e.addBackupMapping(backup.source_id,backup.book_url)).toBe(false);expect(add).not.toHaveBeenCalled()
})
it('D22 durable set succeeds but verification read fails: no request and no stale unsent fence after recovery',async()=>{
 const {editor:e}=await start()
 const nativeSet=Storage.prototype.setItem,nativeGet=Storage.prototype.getItem
 let arm=false, failed=false
 vi.spyOn(Storage.prototype,'setItem').mockImplementation(function(this:Storage,k,v){nativeSet.call(this,k,v);if(k.includes('unconfirmed-reader'))arm=true})
 vi.spyOn(Storage.prototype,'getItem').mockImplementation(function(this:Storage,k){if(arm&&!failed&&k.includes('unconfirmed-reader')){failed=true;throw new DOMException('storage temporarily unavailable','SecurityError')}return nativeGet.call(this,k)})
 expect(await e.addBackupMapping(backup.source_id,backup.book_url)).toBe(false)
 expect(failed).toBe(true);expect(add).not.toHaveBeenCalled();expect(pendingCount()).toBe(0)
 expect(await e.addBackupMapping(backup.source_id,backup.book_url)).toBe(true);expect(add).toHaveBeenCalledTimes(1)
})
it('D23 definitive rejection with failed local record removal is known, not an unknown server result; explicit recheck retries cleanup',async()=>{
 const {editor:e}=await start();add.mockRejectedValueOnce(new ApiError(409,'conflict',null))
 const removeStorage=vi.spyOn(Storage.prototype,'removeItem').mockImplementation(()=>{throw new DOMException('storage temporarily unavailable','SecurityError')})
 expect(await e.addBackupMapping(backup.source_id,backup.book_url)).toBe(false)
 expect(pendingCount()).toBe(1);expect(e.mappingError.value).not.toContain('结果待确认');expect(e.mappingError.value).toContain('本机')
 removeStorage.mockRestore();await e.recheckMappings();expect(pendingCount()).toBe(0)
 expect(await e.addBackupMapping(backup.source_id,backup.book_url)).toBe(true);expect(add).toHaveBeenCalledTimes(2)
})
it('D10-extra authority GET started before another editor creates an intent cannot retire that later token',async()=>{
 const first=await start(), writer=await start()
 let finish!:(value:Mapping[])=>void
 list.mockImplementationOnce(()=>new Promise(resolve=>{finish=resolve}))
 const early=first.editor.recheckMappings();await Promise.resolve()
 add.mockRejectedValueOnce(new TypeError('lost ack after possible write'))
 expect(await writer.editor.addBackupMapping(backup.source_id,backup.book_url)).toBe(false)
 expect(pendingCount()).toBe(1)
 finish([active,backup]);await early
 expect(pendingCount()).toBe(1)
 expect(await writer.editor.addBackupMapping(backup.source_id,backup.book_url)).toBe(false);expect(add).toHaveBeenCalledTimes(1)
 server=[active,backup];await writer.editor.recheckMappings();expect(pendingCount()).toBe(0)
})
