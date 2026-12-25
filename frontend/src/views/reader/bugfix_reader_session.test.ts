import 'fake-indexeddb/auto'
import { createApp, h, type App } from 'vue'
import { createPinia, disposePinia, type Pinia } from 'pinia'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { afterEach, expect, it, vi } from 'vitest'
import { setSession, type Model } from '@/api/client'
import { api } from '@/api/reader'
import { bookKey, db } from '@/db/chapters'
import ReaderView from './ReaderView.vue'
const owner='reader-session-fixture',id='fixture-book',source='fixture-source'
const key=bookKey(owner,id)
const row:Model<'Chapter'>={id:1,chapter_index:0,sort_order:0,title:'合成章节标题',normalized_title:'fixture chapter',url:'https://fixture.invalid/ch',word_count:12,is_volume:false,is_overridden:false}
const base:Model<'Progress'>={book_id:id,chapter_index:0,char_offset:0,chapter_ratio:0,version:3}
const visible=vi.hoisted(()=>({offset:0}))
vi.mock('./position',async orig=>({...await orig<typeof import('./position')>(),visibleOffset:()=>visible.offset}))
let app:App|undefined,host:HTMLDivElement|undefined,pinia:Pinia|undefined
const account=(who=owner)=>({user:{id:who,username:who,role:'user' as const,created_at:''}})
async function open(degraded=false){
  visible.offset=0
  for(const name of ['showModal','close'] as const)if(!HTMLDialogElement.prototype[name])Object.defineProperty(HTMLDialogElement.prototype,name,{configurable:true,value(this:HTMLDialogElement){this.open=name==='showModal'}})
  if(!Range.prototype.getBoundingClientRect)Object.defineProperty(Range.prototype,'getBoundingClientRect',{configurable:true,value:()=>new DOMRect(0,100,1,1)})
  await Promise.all([db.books.clear(),db.chapters.clear(),db.positions.clear(),db.preferences.clear()])
  setSession(account())
  vi.stubGlobal('fetch',vi.fn(()=>Promise.reject(new Error('unexpected fetch'))))
  vi.spyOn(api,'settings').mockResolvedValue({})
  vi.spyOn(api,'book').mockImplementation(async bookId=>({id:bookId,name:'合成书',book_type:'online',status:'unknown',active_source_id:source,total_chapters:1,version:1} as Model<'Book'>))
  const toc=vi.spyOn(api,'chapters')
  if(degraded)toc.mockRejectedValue(new TypeError('offline catalog'));else toc.mockImplementation(async bookId=>({book_id:bookId,source_id:source,total:1,items:[row]}))
  vi.spyOn(api,'progress').mockImplementation(async bookId=>({...base,book_id:bookId}))
  vi.spyOn(api,'content').mockResolvedValue({chapter:row,source_id:source,cached:false,is_overridden:false,word_count:12,content:'合成正文足够用于偏移验证'})
  let finish!: (v:Model<'Progress'>)=>void
  const save=vi.spyOn(api,'saveProgress').mockImplementation(()=>new Promise(resolve=>{finish=resolve}))
  const router=createRouter({history:createMemoryHistory(),routes:[{path:'/reader/:bookId',component:ReaderView},{path:'/bookshelf',component:{render:()=>h('div','书架')}}]})
  await router.push('/reader/'+id);host=document.createElement('div');document.body.append(host);pinia=createPinia()
  app=createApp({render:()=>h(RouterView)});app.use(pinia).use(router).mount(host)
  await vi.waitFor(async()=>{expect(host!.querySelector('.chapter-body')?.textContent).toContain('合成正文');expect(await db.positions.get(key)).toBeDefined();expect(host!.querySelector('.reader-viewport')?.getAttribute('aria-busy')).toBe('false')})
  return {router,save,ack:(offset:number)=>finish({...base,version:save.mock.calls.at(-1)![2]+1,char_offset:offset})}
}
afterEach(()=>{app?.unmount();app=undefined;if(pinia)disposePinia(pinia);pinia=undefined;host?.remove();host=undefined;setSession(null);vi.unstubAllGlobals();vi.restoreAllMocks()})
it('YLB-007 starts bounded progress PUT before navigation without waiting for response',async()=>{
  const q=await open();visible.offset=3
  await q.router.push('/bookshelf')
  expect(q.router.currentRoute.value.path).toBe('/bookshelf')
  expect(q.save).toHaveBeenCalledTimes(1)
  expect(q.save.mock.calls[0]![1]).toMatchObject({char_offset:3})
  expect(await db.positions.get(key)).toMatchObject({offset:3,dirty:true,base:{version:3}})
  q.ack(3)
  await vi.waitFor(async()=>expect(await db.positions.get(key)).toMatchObject({offset:3,dirty:false,base:{version:4}}))
})
it('YLB-026 saves chapter metadata from current content when degraded directory has no rows',async()=>{
  const q=await open(true);visible.offset=4
  window.dispatchEvent(new Event('pagehide'))
  await vi.waitFor(()=>expect(q.save).toHaveBeenCalledTimes(1))
  expect(q.save.mock.calls[0]![1]).toMatchObject({chapter_title:row.title,normalized_title:row.normalized_title})
  q.ack(4);await vi.waitFor(async()=>expect(await db.positions.get(key)).toMatchObject({base:{version:4}}))
})

it('remains responsive with a five-second pending leave PUT and later acknowledges the original checkpoint',async()=>{
  const q=await open();visible.offset=3;vi.useFakeTimers({toFake:['setTimeout','clearTimeout']})
  try {
    await q.router.push('/bookshelf')
    expect(q.save).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(5000)
    expect(q.router.currentRoute.value.path).toBe('/bookshelf')
    expect(q.save.mock.calls[0]![3]?.aborted).toBe(false)
    expect(await db.positions.get(key)).toMatchObject({dirty:true,base:{version:3}})
    q.ack(3)
    await vi.waitFor(async()=>expect(await db.positions.get(key)).toMatchObject({dirty:false,base:{version:4}}))
  } finally {vi.useRealTimers()}
})
it.each(['other','same-generation-change','logout'])('does not write a late leave receipt after session fence: %s',async(mode)=>{
  const q=await open();visible.offset=3;await q.router.push('/bookshelf')
  const before=await db.positions.get(key);expect(before?.dirty).toBe(true)
  if(mode==='logout')setSession(null)
  else if(mode==='other')setSession(account('another-owner'))
  else setSession({...account(),access_token:'new-fixture-device'})
  const tx=vi.spyOn(db,'transaction')
  q.ack(3);await new Promise(r=>setTimeout(r,40))
  expect(tx).not.toHaveBeenCalled();expect(await db.positions.get(key)).toEqual(before)
  expect(await db.positions.get(bookKey('another-owner',id))).toBeUndefined()
})
it('allows an already-issued PUT to acknowledge its base without overwriting a newer leave draft',async()=>{
  const q=await open();visible.offset=2;window.dispatchEvent(new Event('pagehide'))
  await vi.waitFor(()=>expect(q.save).toHaveBeenCalledTimes(1))
  visible.offset=5;await q.router.push('/bookshelf')
  expect(q.save).toHaveBeenCalledTimes(1)
  expect(await db.positions.get(key)).toMatchObject({offset:5,dirty:true,base:{version:3}})
  q.ack(2)
  await vi.waitFor(async()=>expect(await db.positions.get(key)).toMatchObject({offset:5,dirty:true,base:{version:4,char_offset:2}}))
})
it('does not overwrite a different writer or resurrect a cleared checkpoint on delayed acknowledgment',async()=>{
  const q=await open();visible.offset=3;await q.router.push('/bookshelf')
  const stored=(await db.positions.get(key))!
  const newer={...stored,writer:'newer-tab',offset:6,dirty:true}
  await db.positions.put(newer);q.ack(3);await new Promise(r=>setTimeout(r,40))
  expect(await db.positions.get(key)).toEqual(newer)
})
it('does not replay a timed-out/unknown PUT on reconnect or leave',async()=>{
  const q=await open();q.save.mockRejectedValueOnce(new TypeError('offline'));visible.offset=3
  window.dispatchEvent(new Event('pagehide'))
  await vi.waitFor(()=>expect(host?.textContent).toContain('保存结果待确认'))
  window.dispatchEvent(new Event('online'));await q.router.push('/bookshelf')
  expect(q.save).toHaveBeenCalledTimes(1)
  expect(await db.positions.get(key)).toMatchObject({dirty:true,offset:3,base:{version:3}})
})

it('on cutover to a second book, an old in-flight acknowledgement only rebases the original book',async()=>{
  const q=await open();visible.offset=2;window.dispatchEvent(new Event('pagehide'))
  await vi.waitFor(()=>expect(q.save).toHaveBeenCalledTimes(1))
  visible.offset=5;await q.router.push('/reader/second-book')
  expect(q.save).toHaveBeenCalledTimes(1)
  const other=bookKey(owner,'second-book')
  await vi.waitFor(async()=>expect(await db.positions.get(other)).toBeDefined())
  q.ack(2)
  await vi.waitFor(async()=>expect(await db.positions.get(key)).toMatchObject({offset:5,dirty:true,base:{version:4}}))
  expect(await db.positions.get(other)).toMatchObject({base:{book_id:'second-book',version:3}})
})
it('does not block a later save if navigation was canceled while the leave PUT was in flight',async()=>{
  const q=await open();const unguard=q.router.beforeEach(()=>false)
  visible.offset=3;await q.router.push('/bookshelf')
  expect(q.router.currentRoute.value.path).toBe('/reader/'+id);expect(q.save).toHaveBeenCalledTimes(1)
  q.ack(3);await vi.waitFor(async()=>expect(await db.positions.get(key)).toMatchObject({dirty:false,base:{version:4}}))
  unguard();visible.offset=5;await q.router.push('/bookshelf')
  expect(q.save).toHaveBeenCalledTimes(2);expect(q.save.mock.calls[1]![2]).toBe(4)
  q.ack(5);await vi.waitFor(async()=>expect(await db.positions.get(key)).toMatchObject({offset:5,dirty:false,base:{version:5}}))
})

it('a query-only change on the same reader does not suppress subsequent progress synchronization',async()=>{
  const q=await open()
  await q.router.push('/reader/'+id+'?view=1')
  expect(q.save).not.toHaveBeenCalled()
  visible.offset=4;window.dispatchEvent(new Event('pagehide'))
  await vi.waitFor(()=>expect(q.save).toHaveBeenCalledTimes(1))
  q.ack(4);await vi.waitFor(async()=>expect(await db.positions.get(key)).toMatchObject({offset:4,dirty:false,base:{version:4}}))
})

it.each([false,true])('keeps the acknowledged CAS version when a delayed guard cancels after the PUT completes (in-flight=%s)',async(inFlight)=>{
  const q=await open()
  let rejectNavigation!: ()=>void
  const guard=new Promise<false>(resolve=>{rejectNavigation=()=>resolve(false)})
  const unguard=q.router.beforeEach(()=>guard)
  if(inFlight){visible.offset=2;window.dispatchEvent(new Event('pagehide'));await vi.waitFor(()=>expect(q.save).toHaveBeenCalledTimes(1))}
  visible.offset=3
  const nav=q.router.push('/bookshelf')
  await vi.waitFor(async()=>{expect(q.save).toHaveBeenCalledTimes(1);expect(await db.positions.get(key)).toMatchObject({offset:3,dirty:true})})
  q.ack(inFlight?2:3)
  await vi.waitFor(async()=>expect(await db.positions.get(key)).toMatchObject({base:{version:4}}))
  rejectNavigation();await nav;unguard()
  expect(q.router.currentRoute.value.path).toBe('/reader/'+id)
  visible.offset=5;await q.router.push('/bookshelf')
  expect(q.save).toHaveBeenCalledTimes(2);expect(q.save.mock.calls[1]![2]).toBe(4)
  q.ack(5);await vi.waitFor(async()=>expect(await db.positions.get(key)).toMatchObject({offset:5,dirty:false,base:{version:5}}))
})
