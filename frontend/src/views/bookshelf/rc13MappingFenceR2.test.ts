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
const inProgress='正在核对最新列表'
function settled(e:Editor,rows:Mapping[],pending=0){
 expect(e.mappingBusy.value).toBe(false);expect(e.busy.value).toBe(false);expect(e.writing.value).toBe(false)
 expect(e.mappings.value).toEqual(rows);expect(tokens()).toHaveLength(pending)
 expect(e.mappingUncertain.value).toBe(pending>0);expect(e.mappingCleanupPending.value).toBe(false)
 expect(e.mappingNotice.value).not.toContain(inProgress)
}
async function autoAdd(e:Editor,pending=0){
 const h=await delayedAdd(e);const a=hold<Mapping[]>();list.mockImplementationOnce(()=>a.promise);server=[active,backup];h.resolve(backup);await flush()
 expect(tokens()).toHaveLength(pending);expect(e.mappingBusy.value).toBe(true);expect(e.mappingNotice.value).toContain(inProgress);return a
}
async function autoDelete(e:Editor){
 const h=await delayedRemove(e);const a=hold<Mapping[]>();list.mockImplementationOnce(()=>a.promise);server=[active];h.resolve();await flush()
 expect(tokens()).toHaveLength(0);expect(e.mappingBusy.value).toBe(true);expect(e.mappingNotice.value).toContain(inProgress);return a
}
it('R2-A01 late201 then automatic A superseded by successful reload B; late A cannot leave loading notice',async()=>{
 vi.useFakeTimers();const {editor:e}=await start();const a=await autoAdd(e);await e.load();a.resolve([active,other]);await flush();settled(e,server);expect(e.mappingError.value).toBe('');expect(add).toHaveBeenCalledTimes(1)
})
it('R2-A02 late204 then automatic A superseded by successful reload B; no resurrection or loading notice',async()=>{
 vi.useFakeTimers();server=[active,backup];const {editor:e}=await start();const a=await autoDelete(e);await e.load();a.resolve([active,backup]);await flush();settled(e,server);expect(e.mappingError.value).toBe('');expect(remove).toHaveBeenCalledTimes(1)
})
it('R2-A03 A superseded by failed B mapping read; result known but list refresh failed',async()=>{
 vi.useFakeTimers();const {editor:e}=await start();const a=await autoAdd(e);list.mockRejectedValueOnce(new TypeError('B GET failed'));await e.load();const failure=e.mappingError.value;expect(failure).not.toBe('');a.resolve(server);await flush();settled(e,[active]);expect(e.mappingError.value).toBe(failure);expect(e.mappingNotice.value).toContain('已确认');expect(e.mappingNotice.value).toContain('列表未能刷新');expect(add).toHaveBeenCalledTimes(1)
})
it('R2-A04 superseding B times out; no permanent busy or loading notice',async()=>{
 vi.useFakeTimers();const {editor:e}=await start();const a=await autoAdd(e),b=hold<Mapping[]>();list.mockImplementationOnce(()=>b.promise);const reload=e.load();await vi.advanceTimersByTimeAsync(15001);await reload;a.resolve(server);b.resolve(server);await flush();settled(e,[active]);expect(e.mappingError.value).not.toBe('');expect(e.mappingNotice.value).toContain('已确认');expect(add).toHaveBeenCalledTimes(1)
})
it('R2-A05 B succeeded then A failed; no old error or loading notice',async()=>{
 vi.useFakeTimers();const {editor:e}=await start();const a=await autoAdd(e);await e.load();a.reject(new TypeError('old A fails'));await flush();settled(e,server);expect(e.mappingError.value).toBe('');expect(add).toHaveBeenCalledTimes(1)
})
it('R2-A06 B failed then A successful; new failure preserved and confirmed result known',async()=>{
 vi.useFakeTimers();const {editor:e}=await start();const a=await autoAdd(e);list.mockRejectedValueOnce(new TypeError('B fails'));await e.load();const failure=e.mappingError.value;a.resolve(server);await flush();settled(e,[active]);expect(e.mappingError.value).toBe(failure);expect(failure).not.toBe('');expect(e.mappingNotice.value).toContain('已确认');expect(add).toHaveBeenCalledTimes(1)
})
it('R2-A07 reload book GET fails before mapping read; no stale progress',async()=>{
 vi.useFakeTimers();const {editor:e}=await start();const a=await autoAdd(e);vi.mocked(api.book).mockRejectedValueOnce(new TypeError('book GET fails'));await e.load();a.resolve(server);await flush();settled(e,[active]);expect(e.error.value).not.toBe('');expect(e.mappingNotice.value).toContain('已确认');expect(e.mappingNotice.value).toContain('列表未能刷新');expect(add).toHaveBeenCalledTimes(1)
})
it('R2-A08 superseding mapping GET fails and later manual recovery succeeds without write replay',async()=>{
 vi.useFakeTimers();const {editor:e}=await start();const a=await autoAdd(e);list.mockRejectedValueOnce(new TypeError('B fails'));await e.load();a.resolve(server);await flush();settled(e,[active]);expect(e.mappingNotice.value).toContain('列表未能刷新');await e.load();settled(e,server);expect(e.mappingError.value).toBe('');expect(e.mappingNotice.value).toContain('已核对');expect(e.mappingNotice.value).not.toContain('列表未能刷新');expect(add).toHaveBeenCalledTimes(1)
})
it('R2-A09 close during auto-read; disposed refs remain reset after late success',async()=>{
 vi.useFakeTimers();const a=await start();const old=await autoAdd(a.editor);a.scope.stop();old.resolve([active,backup]);await flush();settled(a.editor,[]);expect(a.editor.mappingError.value).toBe('');expect(a.editor.mappingNotice.value).toBe('');expect(add).toHaveBeenCalledTimes(1)
})
it('R2-A10 switch book during auto-read; old result cannot alter new list or messages',async()=>{
 vi.useFakeTimers();const a=await start();const old=await autoAdd(a.editor);a.bookId.value='book2';server=[other];await a.editor.load();old.resolve([active,backup]);await flush();settled(a.editor,[other]);expect(a.editor.book.value?.id).toBe('book2');expect(a.editor.mappingError.value).toBe('');expect(a.editor.mappingNotice.value).toBe('');expect(add).toHaveBeenCalledTimes(1)
})
it('R2-A11 switch account during auto-read; old response cannot alter current projection',async()=>{
 vi.useFakeTimers();const {editor:e}=await start();const a=await autoAdd(e);session('owner-b');server=[other];await e.load();a.resolve([active,backup]);await flush();settled(e,[other]);expect(e.mappingError.value).toBe('');expect(e.mappingNotice.value).toBe('');expect(add).toHaveBeenCalledTimes(1)
})
it('R2-A12 repeated reloads before old automatic response; most recent list and terminal notice',async()=>{
 vi.useFakeTimers();const {editor:e}=await start();const a=await autoAdd(e);await e.load();server=[active,backup,other];await e.load();a.resolve([active]);await flush();settled(e,server);expect(e.mappingError.value).toBe('');expect(add).toHaveBeenCalledTimes(1)
})
it('R2-A13 normal automatic read fails, manual reload recovers, no repeated write',async()=>{
 vi.useFakeTimers();const {editor:e}=await start();const a=await autoAdd(e);a.reject(new TypeError('list fails'));await flush();settled(e,[active]);expect(e.mappingNotice.value).toContain('已确认');expect(e.mappingNotice.value).toContain('列表未能刷新');await e.load();settled(e,server);expect(e.mappingError.value).toBe('');expect(e.mappingNotice.value).toContain('已核对');expect(e.mappingNotice.value).not.toContain('列表未能刷新');expect(add).toHaveBeenCalledTimes(1)
})
it('R2-A14 unknown sibling and acknowledged late add retain independent token and terminal notice',async()=>{
 vi.useFakeTimers();const {editor:e}=await start();add.mockRejectedValueOnce(new TypeError('sibling unknown'));await append(e,other);const prior=tokens();const a=await autoAdd(e,1)
 a.resolve(server);await flush();settled(e,server,1);expect(tokens()).toEqual(prior);expect(e.mappingError.value).toContain('结果待确认');expect(add).toHaveBeenCalledTimes(2)
})
