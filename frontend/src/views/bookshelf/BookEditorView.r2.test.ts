import 'fake-indexeddb/auto'
import { createApp, h, nextTick, type App } from 'vue'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { beforeEach, afterEach, expect, it, vi, type MockInstance } from 'vitest'
import { ElMessageBox, type MessageBoxData } from 'element-plus'
import { api } from '@/api/reader'
import { ApiError, setSession, type Model } from '@/api/client'
import BookEditorView from './BookEditorView.vue'

// Actual SFC, router, Element Plus native buttons/forms/inputs/alerts/tabs.
// Replace only option popover with native select/option so jsdom can choose values.
vi.mock('element-plus',async importOriginal=>{
 const actual=await importOriginal<typeof import('element-plus')>()
 const {defineComponent,h}=await import('vue')
 return {...actual,
 ElSelect:defineComponent({props:['modelValue'],emits:['update:modelValue'],setup(p,{attrs,slots,emit}){return()=>h('select',{...attrs,value:p.modelValue,onChange:(e:Event)=>emit('update:modelValue',(e.target as HTMLSelectElement).value)},slots.default?.())}}),
 ElOption:defineComponent({props:['label','value'],setup(p){return()=>h('option',{value:p.value},p.label)}}),
 }
})
type Mapping=Model<'BookSourceMapping'>
const active:Mapping={id:'active',book_id:'book',source_id:'src-a',book_url:'https://example.test/active',source_name:'Active',sync_status:'active'}
const backup:Mapping={id:'backup',book_id:'book',source_id:'src-b',book_url:'https://example.test/backup',source_name:'Backup',sync_status:'pending'}
const other:Mapping={id:'other',book_id:'book',source_id:'src-b',book_url:'https://example.test/other',source_name:'Backup',sync_status:'pending'}
const book=(id='book',name='测试书')=>({id,name,book_type:'online',status:'unknown',version:1,active_source_id:'src-a',active_book_url:active.book_url,intro:'test intro'} as Model<'Book'>)
const session=(id:string)=>setSession({access_token:'fixture',user:{id,username:id,role:'user',created_at:''}})
// Element Plus confirm resolves the action string at runtime in non-prompt mode.
const confirmAction='confirm' as unknown as MessageBoxData
const err=(status:number)=>new ApiError(status,'validation_error',null)
function hold<T>(){let resolve!:(x:T)=>void,reject!:(x:unknown)=>void;const promise=new Promise<T>((a,b)=>{resolve=a;reject=b});return {promise,resolve,reject}}
async function flush(){for(let i=0;i<60;i++)await Promise.resolve();await nextTick()}
let app:App|undefined,host:HTMLDivElement
let rows:Mapping[]
let add:MockInstance<typeof api.addMapping>,del:MockInstance<typeof api.deleteMapping>,save:MockInstance<typeof api.updateBook>,remove:MockInstance<typeof api.deleteBook>,get:MockInstance<typeof api.mappings>
let confirm:MockInstance<typeof ElMessageBox.confirm>
beforeEach(()=>{
 sessionStorage.clear();session('owner-a');rows=[active,backup]
 vi.stubGlobal('ResizeObserver',class{observe(){} unobserve(){} disconnect(){}})
 vi.spyOn(api,'book').mockImplementation(async id=>book(id))
 vi.spyOn(api,'sources').mockResolvedValue({items:[{id:'src-b',book_source_name:'Backup',enabled:true,book_source_type:0} as Model<'Source'>],page:1,page_size:100,total:1})
 vi.spyOn(api,'source').mockResolvedValue({id:'src-a',book_source_name:'Active'} as Model<'Source'>)
 get=vi.spyOn(api,'mappings').mockImplementation(async()=>rows)
 add=vi.spyOn(api,'addMapping').mockImplementation(async()=>{rows=[...rows,other];return other})
 del=vi.spyOn(api,'deleteMapping').mockImplementation(async(_id,mapping)=>{rows=rows.filter(r=>r.id!==mapping)})
 save=vi.spyOn(api,'updateBook').mockImplementation(async(id,body)=>book(id,body.name??'测试书'))
 remove=vi.spyOn(api,'deleteBook').mockResolvedValue(undefined)
 confirm=vi.spyOn(ElMessageBox,'confirm').mockResolvedValue(confirmAction)
})
afterEach(()=>{app?.unmount();app=undefined;host?.remove();setSession(null);sessionStorage.clear();vi.useRealTimers();vi.unstubAllGlobals();vi.restoreAllMocks()})
async function mount(id='book'){
 const router=createRouter({history:createMemoryHistory(),routes:[{path:'/:bookId',component:BookEditorView}]})
 await router.push('/'+id);host=document.createElement('div');document.body.append(host);app=createApp({render:()=>h(RouterView)});app.use(router);app.mount(host);await flush()
 expect(btn('保存书籍信息')).toBeTruthy();return router
}
function btn(text:string,root:ParentNode=host):HTMLButtonElement{
 const b=[...root.querySelectorAll('button')].find(b=>b.textContent?.trim()===text)
 if(!b)throw new Error('missing DOM button '+text)
 return b as HTMLButtonElement
}
const enabled=(t:string)=>!btn(t).disabled
function rowButton(m:Mapping){const r=[...host.querySelectorAll('.mapping-row')].find(r=>r.textContent?.includes(m.book_url));if(!r)throw new Error('missing mapping row '+m.id);return btn('移除',r)}
function input(label:string,value:string){const i=host.querySelector<HTMLInputElement>('[aria-label="'+label+'"]')!;expect(i).toBeTruthy();i.value=value;i.dispatchEvent(new Event('input',{bubbles:true}));return i}
async function fill(url=other.book_url){const select=host.querySelector<HTMLSelectElement>('select[aria-label="选择备用书源"]')!;select.value='src-b';select.dispatchEvent(new Event('change',{bubbles:true}));input('备用书源书籍地址',url);await nextTick()}
async function beginAdd(){await fill();const h=hold<Mapping>();add.mockReturnValueOnce(h.promise);btn('追加备用源').click();await flush();expect(add).toHaveBeenCalledTimes(1);return h}
async function beginRemove(){const h=hold<void>();del.mockReturnValueOnce(h.promise);rowButton(backup).click();await flush();expect(del).toHaveBeenCalledTimes(1);return h}
async function beginSave(){input('编辑书名','未保存草稿');await nextTick();const h=hold<Model<'Book'>>();save.mockReturnValueOnce(h.promise);btn('保存书籍信息').click();await flush();expect(save).toHaveBeenCalledTimes(1);return h}
async function unknown(){await fill();add.mockRejectedValueOnce(new TypeError('lost'));btn('追加备用源').click();await flush();expect(add).toHaveBeenCalledTimes(1);expect(btn('核对书源绑定状态')).toBeTruthy()}
function currentForm(label:string){return host.querySelector('[aria-label="'+label+'"]')!.closest('form')!}
function submit(form:HTMLFormElement){form.dispatchEvent(new Event('submit',{bubbles:true,cancelable:true}))}
it('R2-B01 map POST in flight disables save while book text draft remains editable',async()=>{await mount();const h=await beginAdd();expect(enabled('保存书籍信息')).toBe(false);const i=input('编辑书名','still editable');expect(i.disabled).toBe(false);btn('保存书籍信息').click();await flush();expect(save).not.toHaveBeenCalled();h.reject(err(422));await flush();expect(enabled('保存书籍信息')).toBe(true);expect(i.value).toBe('still editable')})
it('R2-B02 map DELETE in flight disables save and prevents silent submission',async()=>{await mount();const h=await beginRemove();expect(enabled('保存书籍信息')).toBe(false);btn('保存书籍信息').click();await flush();expect(save).not.toHaveBeenCalled();h.resolve();await flush();expect(enabled('保存书籍信息')).toBe(true)})
it('R2-B03 mapping write disallows opening destructive confirmation',async()=>{await mount();const h=await beginAdd();expect(enabled('删除书籍')).toBe(false);btn('删除书籍').click();await flush();expect(confirm).not.toHaveBeenCalled();expect(remove).not.toHaveBeenCalled();h.reject(err(422));await flush();expect(enabled('删除书籍')).toBe(true)})
it('R2-B04 mapping write disables both reload controls; no new book GET',async()=>{await mount();const h=await beginAdd();const buttons=[...host.querySelectorAll('button')].filter(b=>b.textContent?.trim()==='重新加载书籍');expect(buttons.length).toBeGreaterThan(0);expect(buttons.every(b=>b.disabled)).toBe(true);for(const b of buttons)b.click();await flush();expect(api.book).toHaveBeenCalledTimes(1);h.reject(err(422));await flush();expect(enabled('重新加载书籍')).toBe(true)})
it('R2-B05 book save in flight disables map add',async()=>{await mount();await fill();const h=await beginSave();expect(enabled('追加备用源')).toBe(false);btn('追加备用源').click();await flush();expect(add).not.toHaveBeenCalled();h.reject(err(422));await flush();expect(enabled('追加备用源')).toBe(true)})
it('R2-B06 book save in flight disables backup removal',async()=>{await mount();const h=await beginSave();expect(rowButton(backup).disabled).toBe(true);rowButton(backup).click();await flush();expect(del).not.toHaveBeenCalled();h.reject(err(422));await flush();expect(rowButton(backup).disabled).toBe(false)})
it('R2-B07 book save in flight disables explicit mapping check',async()=>{await mount();await unknown();const h=await beginSave();const calls=get.mock.calls.length;expect(enabled('核对书源绑定状态')).toBe(false);btn('核对书源绑定状态').click();await flush();expect(get).toHaveBeenCalledTimes(calls);h.reject(err(422));await flush();expect(enabled('核对书源绑定状态')).toBe(true)})
it('R2-B08 deletion in flight gates all write controls; failure releases',async()=>{await mount();await fill();const h=hold<void>();remove.mockReturnValueOnce(h.promise);btn('删除书籍').click();await flush();expect(remove).toHaveBeenCalledTimes(1);expect(enabled('保存书籍信息')).toBe(false);expect(enabled('追加备用源')).toBe(false);expect(rowButton(backup).disabled).toBe(true);expect(enabled('重新加载书籍')).toBe(false);h.reject(err(422));await flush();expect(enabled('保存书籍信息')).toBe(true);expect(enabled('追加备用源')).toBe(true)})
it('R2-B09 delete confirmation followed by mapping write must stop with visible cancellation, not queue',async()=>{await mount();const c=hold<MessageBoxData>();confirm.mockReturnValueOnce(c.promise);btn('删除书籍').click();await flush();expect(confirm).toHaveBeenCalledTimes(1);const h=await beginAdd();c.resolve(confirmAction);await flush();expect(remove).not.toHaveBeenCalled();expect(host.textContent).toMatch(/未删除|取消删除|删除.*重试/);h.reject(err(422));await flush();expect(remove).not.toHaveBeenCalled()})
it('R2-B10 switch account while delete confirmation open prevents deletion',async()=>{await mount();const c=hold<MessageBoxData>();confirm.mockReturnValueOnce(c.promise);btn('删除书籍').click();await flush();session('owner-b');c.resolve(confirmAction);await flush();expect(remove).not.toHaveBeenCalled()})
it('R2-B11 switch route book while delete confirmation open prevents deletion',async()=>{const router=await mount();const c=hold<MessageBoxData>();confirm.mockReturnValueOnce(c.promise);btn('删除书籍').click();await flush();await router.push('/book2');await flush();c.resolve(confirmAction);await flush();expect(remove).not.toHaveBeenCalled();expect(api.book).toHaveBeenLastCalledWith('book2',expect.any(AbortSignal))})
it('R2-B12 ordinary recheck retains legal reload supersession',async()=>{await mount();await unknown();const a=hold<Mapping[]>();get.mockReturnValueOnce(a.promise);btn('核对书源绑定状态').click();await flush();expect(enabled('重新加载书籍')).toBe(true);btn('重新加载书籍').click();await flush();expect(api.book).toHaveBeenCalledTimes(2);a.resolve(rows);await flush();expect(enabled('重新加载书籍')).toBe(true)})
it('R2-B13 timeout same target stays disabled; no blind repeat',async()=>{await mount();vi.useFakeTimers();const h=await beginAdd();await vi.advanceTimersByTimeAsync(15001);await flush();expect(enabled('追加备用源')).toBe(false);submit(currentForm('备用书源书籍地址'));await flush();expect(add).toHaveBeenCalledTimes(1);h.reject(new TypeError('lost'))})
it('R2-B14 timeout unknown one target leaves a different URL enabled and callable',async()=>{await mount();vi.useFakeTimers();const h=await beginAdd();await vi.advanceTimersByTimeAsync(15001);await flush();await fill('https://example.test/new');expect(enabled('追加备用源')).toBe(true);btn('追加备用源').click();await flush();expect(add).toHaveBeenCalledTimes(2);h.reject(new TypeError('lost'))})
it('R2-B15 definite rejection restores write controls and target',async()=>{await mount();const h=await beginAdd();h.reject(err(422));await flush();expect(enabled('追加备用源')).toBe(true);expect(enabled('保存书籍信息')).toBe(true);expect(rowButton(backup).disabled).toBe(false)})
it('R2-B16 failed save retains edited draft and restores map/book actions',async()=>{await mount();const h=await beginSave();h.reject(err(422));await flush();expect(host.querySelector<HTMLInputElement>('[aria-label="编辑书名"]')!.value).toBe('未保存草稿');expect(enabled('保存书籍信息')).toBe(true);expect(enabled('追加备用源')).toBe(true)})
it('R2-B17 acknowledged mapping write restores legal actions and preserves active guard',async()=>{await mount();const h=await beginAdd();rows=[active,backup,other];h.resolve(other);await flush();expect(enabled('保存书籍信息')).toBe(true);expect(enabled('删除书籍')).toBe(true);expect(enabled('重新加载书籍')).toBe(true);expect(enabled('追加备用源')).toBe(true);expect(rowButton(active).disabled).toBe(true);expect(rowButton(other).disabled).toBe(false)})
it('R2-B18 keyboard form submit cannot bypass mapping-write guard; disabled submit button communicates eligibility',async()=>{await mount();const h=await beginAdd();expect(enabled('保存书籍信息')).toBe(false);submit(currentForm('编辑书名'));await flush();expect(save).not.toHaveBeenCalled();h.reject(err(422));await flush();expect(enabled('保存书籍信息')).toBe(true)})
it('R2-B19 rapid duplicate click produces one mapping write',async()=>{await mount();await fill();const h=hold<Mapping>();add.mockReturnValueOnce(h.promise);const button=btn('追加备用源');button.click();button.click();await flush();expect(add).toHaveBeenCalledTimes(1);h.reject(err(422));await flush()})
it('R2-B20 active mapping remains non-removable',async()=>{await mount();expect(rowButton(active).disabled).toBe(true);rowButton(active).click();await flush();expect(del).not.toHaveBeenCalled()})
it('R2-B21 close/reopen mounts fresh busy state; prior unknown same target remains blocked but others legal',async()=>{await mount();await unknown();app!.unmount();app=undefined;host.remove();await mount();await fill();expect(enabled('追加备用源')).toBe(false);await fill('https://example.test/another');expect(enabled('追加备用源')).toBe(true);expect(enabled('保存书籍信息')).toBe(true)})
it('R2-B22 simulated mobile width and touch-generated click: in-flight add disables delete/save',async()=>{vi.stubGlobal('innerWidth',375);await mount();const h=await beginAdd();const saveButton=btn('保存书籍信息'),deleteButton=btn('删除书籍');expect(saveButton.disabled).toBe(true);expect(deleteButton.disabled).toBe(true);saveButton.dispatchEvent(new Event('touchend',{bubbles:true}));saveButton.click();await flush();expect(save).not.toHaveBeenCalled();expect(remove).not.toHaveBeenCalled();h.reject(err(422));await flush();expect(enabled('保存书籍信息')).toBe(true)})
