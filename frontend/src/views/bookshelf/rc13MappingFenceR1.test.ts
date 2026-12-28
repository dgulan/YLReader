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
function open(id='book'){const scope=effectScope(),bookId=ref(id);scopes.push(scope);return {scope,bookId,editor:scope.run(()=>useBookEditor(bookId))!}}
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
type Editor=ReturnType<typeof useBookEditor>
function hold<T>(){let resolve!:(x:T)=>void,reject!:(x:unknown)=>void;const promise=new Promise<T>((a,b)=>{resolve=a;reject=b});return {promise,resolve,reject}}
const flush=async()=>{for(let i=0;i<30;i++)await Promise.resolve()}
const tokens=()=>Object.keys(sessionStorage).filter(k=>k.includes('unconfirmed-reader')).map(k=>JSON.parse(sessionStorage.getItem(k)!).token as string)
const err=(status:number,code='validation_error')=>new ApiError(status,code,null)
const append=(e:Editor,m=backup)=>e.addBackupMapping(m.source_id,m.book_url)
async function delayedAdd(e:Editor,m=backup){const h=hold<Mapping>();add.mockImplementationOnce(()=>h.promise);const write=append(e,m);await vi.advanceTimersByTimeAsync(15001);expect(await write).toBe(false);expect(e.mappingBusy.value).toBe(false);return h}
async function delayedRemove(e:Editor){const h=hold<void>();remove.mockImplementationOnce(()=>h.promise);const write=e.removeBackupMapping(backup);await vi.advanceTimersByTimeAsync(15001);expect(await write).toBe(false);expect(e.mappingBusy.value).toBe(false);return h}
async function unknown(e:Editor){add.mockRejectedValueOnce(new TypeError('lost ack'));expect(await append(e)).toBe(false);expect(tokens()).toHaveLength(1)}
function beginRead(e:Editor){const h=hold<Mapping[]>();list.mockImplementationOnce(()=>h.promise);const read=e.recheckMappings();return {h,read}}
it('R1-A01 POST late 422 releases exact marker and permits manual retry',async()=>{
 vi.useFakeTimers();const {editor:e}=await start();const h=await delayedAdd(e);expect(tokens()).toHaveLength(1)
 h.reject(err(422));await flush();expect(tokens()).toHaveLength(0);expect(e.mappingUncertain.value).toBe(false);expect(e.isAddBlocked(backup.source_id,backup.book_url)).toBe(false);expect(add).toHaveBeenCalledTimes(1);expect(await append(e)).toBe(true);expect(add).toHaveBeenCalledTimes(2)
})
it('R1-A02 DELETE late 409 releases marker and permits manual retry',async()=>{
 vi.useFakeTimers();server=[active,backup];const {editor:e}=await start();const h=await delayedRemove(e)
 h.reject(err(409));await flush();expect(tokens()).toHaveLength(0);expect(e.isRemoveBlocked(backup.id)).toBe(false);expect(remove).toHaveBeenCalledTimes(1);expect(await e.removeBackupMapping(backup)).toBe(true)
})
it('R1-A03 POST late 201 releases token; read confirms target',async()=>{
 vi.useFakeTimers();const {editor:e}=await start();const h=await delayedAdd(e);server=[active,backup];h.resolve(backup);await flush();expect(tokens()).toHaveLength(0);expect(add).toHaveBeenCalledTimes(1);await e.recheckMappings();expect(e.mappings.value).toEqual(server)
})
it('R1-A04 DELETE late 204 releases token; read confirms absence',async()=>{
 vi.useFakeTimers();server=[active,backup];const {editor:e}=await start();const h=await delayedRemove(e);server=[active];h.resolve();await flush();expect(tokens()).toHaveLength(0);expect(remove).toHaveBeenCalledTimes(1);await e.recheckMappings();expect(e.mappings.value).toEqual(server)
})
it('R1-A05 late ordinary 400 is definitive',async()=>{
 vi.useFakeTimers();const {editor:e}=await start();const h=await delayedAdd(e);h.reject(err(400));await flush();expect(tokens()).toHaveLength(0);expect(e.mappingUncertain.value).toBe(false);expect(add).toHaveBeenCalledTimes(1)
})
it.each([[503,'internal_error'],[409,'stale_session_projection'],[409,'session_account_changed']] as const)('R1-A%# uncertain status %i (%s) retains marker [A06/A14]',async(status,code)=>{
 vi.useFakeTimers();const {editor:e}=await start();const h=await delayedAdd(e);const prior=tokens();h.reject(err(status,code));await flush();expect(tokens()).toEqual(prior);expect(e.mappingUncertain.value).toBe(true);expect(await append(e)).toBe(false);expect(add).toHaveBeenCalledTimes(1)
})
it('R1-A07 late network failure retains marker',async()=>{
 vi.useFakeTimers();const {editor:e}=await start();const h=await delayedAdd(e);const prior=tokens();h.reject(new TypeError('offline'));await flush();expect(tokens()).toEqual(prior);expect(e.mappingUncertain.value).toBe(true);expect(add).toHaveBeenCalledTimes(1)
})
it('R1-A08 indefinitely hung request is bounded at 15s, same target stays blocked',async()=>{
 vi.useFakeTimers();const {editor:e}=await start();const h=hold<Mapping>();add.mockImplementationOnce(()=>h.promise);const p=append(e);await vi.advanceTimersByTimeAsync(14999);expect(e.mappingBusy.value).toBe(true);await vi.advanceTimersByTimeAsync(2);expect(await p).toBe(false);expect(e.mappingBusy.value).toBe(false);expect(e.writing.value).toBe(false);expect(tokens()).toHaveLength(1);expect(await append(e)).toBe(false);expect(add).toHaveBeenCalledTimes(1)
})
it('R1-A09 contrary authority read while writer pending cannot retire marker',async()=>{
 vi.useFakeTimers();const {editor:e}=await start();const h=await delayedAdd(e);const old=tokens();await e.recheckMappings();expect(e.mappings.value).toEqual([active]);expect(tokens()).toEqual(old);expect(await append(e)).toBe(false);h.reject(new TypeError('offline'));await flush();expect(add).toHaveBeenCalledTimes(1)
})
it('R1-A10 obsolete ACK cannot remove replacement token',async()=>{
 vi.useFakeTimers();const {editor:e}=await start();const h=await delayedAdd(e);const old=tokens();server=[active,backup];await e.recheckMappings();expect(tokens()).toHaveLength(0);server=[active];await e.recheckMappings();const newer=await delayedAdd(e);const current=tokens();expect(current).not.toEqual(old);h.resolve(backup);await flush();expect(tokens()).toEqual(current);expect(e.mappingUncertain.value).toBe(true);expect(add).toHaveBeenCalledTimes(2);newer.reject(new TypeError('lost'))
})
it('R1-A11 late rejection after close does not mutate disposed refs, re-open clears marker',async()=>{
 vi.useFakeTimers();const a=await start();const h=await delayedAdd(a.editor);a.scope.stop();const old=a.editor.mappingError.value;h.reject(err(422));await flush();expect(tokens()).toHaveLength(0);expect(a.editor.mappingError.value).toBe(old);const b=await start();expect(b.editor.mappingUncertain.value).toBe(false);expect(add).toHaveBeenCalledTimes(1)
})
it('R1-A12 late completion on old book cannot alter new book',async()=>{
 vi.useFakeTimers();const a=await start();const h=await delayedAdd(a.editor);a.bookId.value='book2';server=[other];await a.editor.load();h.reject(err(422));await flush();expect(tokens()).toHaveLength(0);expect(a.editor.book.value?.id).toBe('book2');expect(a.editor.mappings.value).toEqual([other]);expect(a.editor.mappingError.value).toBe('');expect(add).toHaveBeenCalledTimes(1)
})
it('R1-A13 late completion on prior account cannot alter current account',async()=>{
 vi.useFakeTimers();const a=await start();const h=await delayedAdd(a.editor);session('owner-b');server=[other];await a.editor.load();h.reject(err(422));await flush();expect(tokens()).toHaveLength(0);expect(a.editor.mappings.value).toEqual([other]);expect(a.editor.mappingError.value).toBe('');expect(add).toHaveBeenCalledTimes(1)
})
it('R1-A15 late definite response plus storage cleanup error is known cleanup, not unknown',async()=>{
 vi.useFakeTimers();const {editor:e}=await start();const h=await delayedAdd(e);const s=vi.spyOn(Storage.prototype,'removeItem').mockImplementation(()=>{throw new DOMException('storage','SecurityError')})
 h.reject(err(422));await flush();expect(tokens()).toHaveLength(1);expect(e.mappingUncertain.value).toBe(false);expect(e.mappingCleanupPending.value).toBe(true);expect(add).toHaveBeenCalledTimes(1)
 s.mockRestore();await e.recheckMappings();expect(tokens()).toHaveLength(0)
})
it('R1-A16 late definite rejection during authority GET does not repeat write or retain known token',async()=>{
 vi.useFakeTimers();const {editor:e}=await start();const h=await delayedAdd(e);const a=beginRead(e);await flush();h.reject(err(422));await flush();a.h.resolve([active]);await a.read;expect(tokens()).toHaveLength(0);expect(e.mappings.value).toEqual([active]);expect(add).toHaveBeenCalledTimes(1);expect(e.mappingUncertain.value).toBe(false)
})
it('R1-B01 recheck A then reload B, B first, A cannot replace B',async()=>{
 const {editor:e}=await start();const a=beginRead(e);await flush();server=[active,other];await e.load();a.h.resolve([active,backup]);await a.read;expect(e.mappings.value).toEqual(server)
})
it('R1-B02 lost ACK, old GET captured added mapping, reload confirms, DELETE, then old GET cannot revive',async()=>{
 const {editor:e}=await start();await unknown(e);server=[active,backup];const a=beginRead(e);await flush();await e.load();expect(tokens()).toHaveLength(0)
 remove.mockImplementationOnce(async()=>{server=[active]});expect(await e.removeBackupMapping(backup)).toBe(true);a.h.resolve([active,backup]);await a.read
 expect(e.mappings.value).toEqual(server);expect(remove).toHaveBeenCalledTimes(1);expect(add).toHaveBeenCalledTimes(1);expect(tokens()).toHaveLength(0);expect(e.mappingNotice.value).toContain('已移除')
})
it('R1-B03 stale missing-target GET cannot erase confirmed add',async()=>{
 const {editor:e}=await start();const a=beginRead(e);await flush();await e.load();add.mockImplementationOnce(async()=>{server=[active,backup];return backup});expect(await append(e)).toBe(true);a.h.resolve([active]);await a.read;expect(e.mappings.value).toEqual(server);expect(e.mappingNotice.value).toContain('已添加');expect(add).toHaveBeenCalledTimes(1)
})
it('R1-B04 GET captured before deletion cannot revive removed row after reload and DELETE',async()=>{
 server=[active,backup,other];const {editor:e}=await start();const a=beginRead(e);await flush();await e.load();remove.mockImplementationOnce(async()=>{server=[active,other]});await e.removeBackupMapping(backup);a.h.resolve([active,backup,other]);await a.read;expect(e.mappings.value).toEqual(server);expect(remove).toHaveBeenCalledTimes(1)
})
it('R1-B05 GET captured before POST cannot delete acknowledged new sibling',async()=>{
 server=[active,other];const {editor:e}=await start();const a=beginRead(e);await flush();await e.load();add.mockImplementationOnce(async()=>{server=[active,other,backup];return backup});await append(e);a.h.resolve([active,other]);await a.read;expect(e.mappings.value).toEqual(server);expect(add).toHaveBeenCalledTimes(1)
})
it('R1-B06 old GET failure never replaces successful latest load',async()=>{
 const {editor:e}=await start();const a=beginRead(e);await flush();server=[active,other];await e.load();a.h.reject(new TypeError('old GET failed'));await a.read;expect(e.mappingError.value).toBe('');expect(e.mappings.value).toEqual(server)
})
it('R1-B07 old GET success never replaces latest genuine GET failure',async()=>{
 const {editor:e}=await start();const a=beginRead(e);await flush();list.mockRejectedValueOnce(new TypeError('new GET failed'));await e.load();const failure=e.mappingError.value;expect(failure).not.toBe('');a.h.resolve([active,backup]);await a.read;expect(e.mappingError.value).toBe(failure);expect(e.mappings.value).toEqual([active])
})
it('R1-B08 old finally cannot clear loading while newer list is pending',async()=>{
 const {editor:e}=await start();const a=beginRead(e);await flush();const b=hold<Mapping[]>();list.mockImplementationOnce(()=>b.promise);const reload=e.load();await flush();expect(e.mappingBusy.value).toBe(true);a.h.resolve([active,backup]);await a.read;expect(e.mappingBusy.value).toBe(true);b.resolve([active,other]);await reload;expect(e.mappingBusy.value).toBe(false);expect(e.mappings.value).toEqual([active,other])
})
it('R1-B09 old GET predating new token cannot clear newer protection or replace list',async()=>{
 const {editor:e}=await start();const a=beginRead(e);await flush();await e.load();await unknown(e);const token=tokens();a.h.resolve([active,backup]);await a.read;expect(tokens()).toEqual(token);expect(e.mappings.value).toEqual([active]);expect(await append(e)).toBe(false);expect(add).toHaveBeenCalledTimes(1)
})
it('R1-B10 three same-book list reads reversed: latest ownership wins',async()=>{
 const {editor:e}=await start();const a=beginRead(e);await flush();await e.load();const c=beginRead(e);await flush();c.h.resolve([active,other]);await c.read;a.h.resolve([active,backup]);await a.read;expect(e.mappings.value).toEqual([active,other]);expect(e.mappingBusy.value).toBe(false)
})
it('R1-B11 close / reopen during GET prevents old state pollution',async()=>{
 const a=await start();const old=beginRead(a.editor);await flush();a.scope.stop();server=[active,other];const b=await start();old.h.resolve([active,backup]);await old.read;expect(b.editor.mappings.value).toEqual(server);expect(a.editor.mappings.value).toEqual([])
})
it('R1-B12 switch book during GET prevents old state pollution',async()=>{
 const a=await start();const old=beginRead(a.editor);await flush();a.bookId.value='book2';server=[other];await a.editor.load();old.h.resolve([active,backup]);await old.read;expect(a.editor.book.value?.id).toBe('book2');expect(a.editor.mappings.value).toEqual(server)
})
it('R1-B13 switch account during GET prevents old state pollution',async()=>{
 const a=await start();const old=beginRead(a.editor);await flush();session('owner-b');server=[other];await a.editor.load();old.h.resolve([active,backup]);await old.read;expect(a.editor.mappings.value).toEqual(server);expect(a.editor.mappingError.value).toBe('')
})
it('R1-B14 reload supersedes old read, pending write admits no duplicate, old read cannot clear write busy',async()=>{
 const {editor:e}=await start();const a=beginRead(e);await flush();await e.load();const h=hold<Mapping>();add.mockImplementationOnce(()=>h.promise);const p=append(e);await flush();expect(await append(e)).toBe(false);a.h.resolve([active,other]);await a.read;expect(e.mappingBusy.value).toBe(true);expect(e.mappings.value).toEqual([active]);server=[active,backup];h.resolve(backup);expect(await p).toBe(true);expect(e.mappings.value).toEqual(server);expect(add).toHaveBeenCalledTimes(1)
})
it('R1-B15 late successful write plus newer read preserves newer list and exact token',async()=>{
 vi.useFakeTimers();const {editor:e}=await start();const h=await delayedAdd(e);const a=beginRead(e);await flush();server=[active,backup,other];await e.load();h.resolve(backup);await flush();a.h.resolve([active]);await a.read;expect(tokens()).toHaveLength(0);expect(e.mappings.value).toEqual(server);expect(add).toHaveBeenCalledTimes(1)
})
it('R1-B16 late definite rejection must not clear unrelated new write protection or its busy state',async()=>{
 vi.useFakeTimers();const {editor:e}=await start();const h=await delayedAdd(e);const prior=tokens();const later=hold<Mapping>();add.mockImplementationOnce(()=>later.promise);const p=append(e,other);await flush();const both=tokens();expect(both).toHaveLength(2);h.reject(err(422));await flush();expect(tokens()).toEqual(both.filter(t=>!prior.includes(t)));expect(e.mappingBusy.value).toBe(true);expect(e.isAddBlocked(other.source_id,other.book_url)).toBe(true);later.reject(new TypeError('lost'));expect(await p).toBe(false);expect(tokens()).toHaveLength(1);expect(add).toHaveBeenCalledTimes(2)
})
it('R1-A11-extra reopened editor before late rejection can explicitly recheck and retry',async()=>{
 vi.useFakeTimers();const a=await start();const h=await delayedAdd(a.editor);a.scope.stop();const b=await start();expect(b.editor.mappingUncertain.value).toBe(true);h.reject(err(422));await flush()
 expect(tokens()).toHaveLength(0);expect(a.editor.mappings.value).toEqual([]);await b.editor.recheckMappings();expect(b.editor.mappingUncertain.value).toBe(false);expect(b.editor.isAddBlocked(backup.source_id,backup.book_url)).toBe(false);expect(await append(b.editor)).toBe(true);expect(add).toHaveBeenCalledTimes(2)
})
it('R1-B14-extra a reload cannot seize projection during live mapping write',async()=>{
 const {editor:e}=await start();const h=hold<Mapping>();add.mockImplementationOnce(()=>h.promise);const p=append(e);await flush();const calls=list.mock.calls.length;await e.load();expect(list).toHaveBeenCalledTimes(calls);expect(e.mappingBusy.value).toBe(true);expect(e.writing.value).toBe(true)
 server=[active,backup];h.resolve(backup);expect(await p).toBe(true);expect(e.mappings.value).toEqual(server);expect(e.writing.value).toBe(false);expect(add).toHaveBeenCalledTimes(1)
})
it('R1-B08-extra mapping readiness spans intro refresh; no competing write before reload settles',async()=>{
 const {editor:e}=await start();const h=hold<Model<'Book'>>();vi.spyOn(api,'updateBook').mockImplementationOnce(()=>h.promise)
 const load=e.load(true);await flush();expect(e.writing.value).toBe(true);expect(e.mappingBusy.value).toBe(true);expect(await append(e)).toBe(false);expect(add).not.toHaveBeenCalled()
 h.resolve({id:'book',name:'测试书',book_type:'online',status:'unknown',version:1,active_source_id:'active-src',intro:'new'} as Model<'Book'>);await load;expect(e.mappingBusy.value).toBe(false);expect(e.writing.value).toBe(false)
})
it('R1-B15-inverse newer GET captured precommit, late success requires fresh authoritative read after owner settles',async()=>{
 vi.useFakeTimers();const {editor:e}=await start();const h=await delayedAdd(e);const a=beginRead(e);await flush();const calls=list.mock.calls.length
 // Server commit occurs after A captured its old list. ACK arrives before A.
 server=[active,backup];h.resolve(backup);await flush();expect(e.mappingBusy.value).toBe(true);expect(list).toHaveBeenCalledTimes(calls)
 a.h.resolve([active]);await a.read;await flush()
 expect(tokens()).toHaveLength(0);expect(e.mappings.value).toEqual([active,backup]);expect(e.mappingBusy.value).toBe(false);expect(list).toHaveBeenCalledTimes(calls+1);expect(add).toHaveBeenCalledTimes(1)
})
it('R1-B15-inverse-after newer precommit GET already returned, late DELETE success must refresh absence',async()=>{
 vi.useFakeTimers();server=[active,backup];const {editor:e}=await start();const h=await delayedRemove(e);await e.recheckMappings();expect(e.mappings.value).toEqual([active,backup]);const calls=list.mock.calls.length
 server=[active];h.resolve();await flush();expect(tokens()).toHaveLength(0);expect(e.mappings.value).toEqual([active]);expect(list).toHaveBeenCalledTimes(calls+1);expect(remove).toHaveBeenCalledTimes(1)
})
it('R1-A03-extra late success followup finishes with confirmed notice, not permanent loading',async()=>{
 vi.useFakeTimers();const {editor:e}=await start();const h=await delayedAdd(e);server=[active,backup];h.resolve(backup);await flush()
 expect(tokens()).toHaveLength(0);expect(e.mappings.value).toEqual(server);expect(e.mappingBusy.value).toBe(false);expect(e.mappingNotice.value).not.toContain('正在核对');expect(e.mappingNotice.value).toContain('已核对')
})
it('R1-A04-extra late success but fresh GET fails: known result remains acknowledged, no indefinite loading',async()=>{
 vi.useFakeTimers();server=[active,backup];const {editor:e}=await start();const h=await delayedRemove(e);server=[active];list.mockRejectedValueOnce(new TypeError('GET lost'));h.resolve();await flush()
 expect(tokens()).toHaveLength(0);expect(e.mappingBusy.value).toBe(false);expect(e.mappingNotice.value).not.toContain('正在核对');expect(e.mappingNotice.value).toContain('列表未能刷新');expect(remove).toHaveBeenCalledTimes(1)
})
