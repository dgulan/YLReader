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
async function open(degraded=false, setup?:()=>Promise<void>, ready=true){
  visible.offset=0
  for(const name of ['showModal','close'] as const)if(!HTMLDialogElement.prototype[name])Object.defineProperty(HTMLDialogElement.prototype,name,{configurable:true,value(this:HTMLDialogElement){this.open=name==='showModal'}})
  if(!Range.prototype.getBoundingClientRect)Object.defineProperty(Range.prototype,'getBoundingClientRect',{configurable:true,value:()=>new DOMRect(0,100,1,1)})
  await Promise.all([db.books.clear(),db.chapters.clear(),db.positions.clear(),db.preferences.clear()])
  setSession(account())
  vi.stubGlobal('fetch',vi.fn(()=>Promise.reject(new Error('unexpected fetch'))))
  vi.spyOn(api,'settings').mockResolvedValue({})
  vi.spyOn(api,'replaceRules').mockResolvedValue([])
  vi.spyOn(api,'book').mockImplementation(async bookId=>({id:bookId,name:'合成书',book_type:'online',status:'unknown',active_source_id:source,total_chapters:1,version:1} as Model<'Book'>))
  const toc=vi.spyOn(api,'chapters')
  if(degraded)toc.mockRejectedValue(new TypeError('offline catalog'));else toc.mockImplementation(async bookId=>({book_id:bookId,source_id:source,total:1,items:[row]}))
  vi.spyOn(api,'progress').mockImplementation(async bookId=>({...base,book_id:bookId}))
  vi.spyOn(api,'content').mockResolvedValue({chapter:row,source_id:source,cached:false,is_overridden:false,word_count:12,content:'合成正文足够用于偏移验证'})
  let finish!: (v:Model<'Progress'>)=>void
  const save=vi.spyOn(api,'saveProgress').mockImplementation(()=>new Promise(resolve=>{finish=resolve}))
  await setup?.()
  const router=createRouter({history:createMemoryHistory(),routes:[{path:'/reader/:bookId',component:ReaderView},{path:'/bookshelf',component:{render:()=>h('div','书架')}}]})
  await router.push('/reader/'+id);host=document.createElement('div');document.body.append(host);pinia=createPinia()
  app=createApp({render:()=>h(RouterView)});app.use(pinia).use(router).mount(host)
  if(ready) await vi.waitFor(async()=>{expect(host!.querySelector('.chapter-body')?.textContent).toContain('合成正文');expect(await db.positions.get(key)).toBeDefined();expect(host!.querySelector('.reader-viewport')?.getAttribute('aria-busy')).toBe('false')})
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

it('P1-1 preserves another tab checkpoint written while bootstrap waits and never replays stale draft',async()=>{
 let release!: (p:Model<'Progress'>)=>void
 const q=await open(false,async()=>{
  await db.positions.put({key,owner,base,index:0,offset:2,dirty:true,writer:'tab-b'})
  vi.mocked(api.progress).mockImplementation(()=>new Promise(r=>{release=r}))
 },false)
 await vi.waitFor(()=>expect(release).toBeDefined())
 const newer={key,owner,base,index:0,offset:7,dirty:true,writer:'tab-a'}
 await db.positions.put(newer);release(base)
 await vi.waitFor(()=>expect(host!.querySelector('.reader-viewport')?.getAttribute('aria-busy')).toBe('false'))
 await new Promise(r=>setTimeout(r,40))
 expect(await db.positions.get(key)).toEqual(newer)
 expect(q.save).not.toHaveBeenCalled()
})
it('P1-2 checkpoints latest scroll after prior slow failed PUT',async()=>{
 const q=await open();let reject!:(e:unknown)=>void
 q.save.mockImplementation(()=>new Promise((_r,j)=>{reject=j}))
 visible.offset=2;host!.querySelector('.reader-viewport')!.dispatchEvent(new Event('scroll'))
 await vi.waitFor(()=>expect(q.save).toHaveBeenCalledTimes(1),{timeout:2000})
 visible.offset=7;host!.querySelector('.reader-viewport')!.dispatchEvent(new Event('scroll'))
 await new Promise(r=>setTimeout(r,700));reject(new TypeError('offline'))
 await vi.waitFor(()=>expect(host!.textContent).toContain('保存结果待确认'))
 expect(await db.positions.get(key)).toMatchObject({offset:7,dirty:true})
})
it('P2-1 new book saves independently of old slow PUT',async()=>{
 const q=await open();visible.offset=2;window.dispatchEvent(new Event('pagehide'))
 await vi.waitFor(()=>expect(q.save).toHaveBeenCalledTimes(1))
 await q.router.push('/reader/second-book')
 await vi.waitFor(async()=>expect(await db.positions.get(bookKey(owner,'second-book'))).toBeDefined())
 visible.offset=6;window.dispatchEvent(new Event('pagehide'))
 await vi.waitFor(()=>expect(q.save.mock.calls.map(c=>c[0])).toEqual([id,'second-book']))
})
it('P2-5 canceled navigation during a slow chapter reload restores usable reader',async()=>{
 const q=await open(); const original=vi.mocked(api.content).getMockImplementation()!
 let started=false
 vi.mocked(api.content).mockImplementationOnce((_id,_i,signal)=>new Promise((_r,j)=>{started=true;signal?.addEventListener('abort',()=>j(new DOMException('Aborted','AbortError')),{once:true})}))
 const btn=(t:string)=>[...host!.querySelectorAll('button')].find(b=>b.textContent?.trim()===t)!
 btn('设置').click();await vi.waitFor(()=>expect(btn('刷新本章')).toBeDefined());btn('刷新本章').click()
 await vi.waitFor(()=>expect(started).toBe(true))
 vi.mocked(api.content).mockImplementation(original)
 const off=q.router.beforeEach(()=>false);await q.router.push('/bookshelf');off()
 expect(q.router.currentRoute.value.path).toBe('/reader/'+id)
 await vi.waitFor(()=>expect(host!.querySelector('.reader-viewport')?.getAttribute('aria-busy')).toBe('false'))
 expect(host!.querySelector('.chapter-body')?.textContent).toContain('合成正文')
})
it('P2-6 retains opened chapter if second ratio progress lookup fails',async()=>{
 await open(false,async()=>{
  vi.mocked(api.progress).mockResolvedValueOnce({...base,chapter_ratio:.5}).mockRejectedValueOnce(new TypeError('offline check'))
 },false)
 await vi.waitFor(()=>expect(host!.querySelector('.reader-viewport')?.getAttribute('aria-busy')).toBe('false'))
 await vi.waitFor(()=>expect(awaitableArticle()).toBe(true))
 function awaitableArticle(){const node=host!.querySelector<HTMLElement>('.reader-article'); return !!node && node.style.display!=='none' && !!node.textContent?.includes('合成正文')}
 expect(await db.positions.get(key)).toBeDefined()
})
function mockBookWithProgress() {
  vi.mocked(api.book).mockResolvedValue({
    id, name:'合成书', author:'', book_type:'online', status:'unknown', active_source_id:source,
    total_chapters:1, version:1, created_at:'', updated_at:'', progress:{...base},
  })
}

it.each([false, true])('P2-3 override refresh updates cached directory to match offline refreshed content (progress=%s)',async withProgress=>{
 const q=await open(false, async () => { if (withProgress) mockBookWithProgress() })
 vi.spyOn(api,'sources').mockResolvedValue({items:[],total:0,page:1,page_size:100})
 vi.spyOn(api,'setChapterOverride').mockResolvedValue({book_id:id,chapter_index:0,source_id:'override',source_name:'Fixture',chapter_url:'https://fixture.invalid/new',content_preview:'合成正文',status:'active',created_at:'',updated_at:''})
 const target = {...row,is_overridden:true,override_status:'active' as const,override_source_id:'override',override_url:'https://fixture.invalid/new',override_source_version:3}
 // For the partial TOC, only overrideUpdated can fill in the source and URL from the body.
 const refreshed = withProgress ? {...row, is_overridden:true} : target
 vi.mocked(api.chapters).mockResolvedValue({book_id:id,source_id:source,source_version:1,total:1,items:[refreshed]})
 vi.mocked(api.content).mockResolvedValue({chapter:target,source_id:'override',source_version:3,cached:true,is_overridden:true,word_count:12,content:'合成替换正文'})
 const btn=(t:string)=>[...host!.querySelectorAll('button')].find(b=>b.textContent?.trim()===t)!
 btn('设置').click();await vi.waitFor(()=>expect(btn('单章换源')).toBeDefined());btn('单章换源').click()
 await vi.waitFor(()=>expect(host!.querySelector<HTMLDialogElement>('dialog.override-dialog')?.open).toBe(true))
 await vi.waitFor(()=>expect(host!.querySelector<HTMLInputElement>('dialog.override-dialog input[type=url]')?.disabled).toBe(false))
 const input=host!.querySelector<HTMLInputElement>('dialog.override-dialog input[type=url]')!;input.value='https://fixture.invalid/new';input.dispatchEvent(new Event('input'))
 await vi.waitFor(()=>expect(input.disabled).toBe(false))
 input.closest('form')!.dispatchEvent(new Event('submit',{cancelable:true}))
 await vi.waitFor(()=>expect(host!.querySelector('.chapter-body')?.textContent).toContain('合成替换正文'))
 expect(vi.mocked(api.content).mock.calls.at(-1)?.[3]).not.toBe(true)
 await vi.waitFor(async()=>expect((await db.chapters.get(key+':0'))?.content).toMatchObject({source_id:'override',source_version:3,chapter:target}))
 await vi.waitFor(async()=>expect((await db.books.get(key))?.toc.items[0]).toMatchObject({is_overridden:true,override_source_id:'override',override_url:'https://fixture.invalid/new'}))
 if (withProgress) expect((await db.books.get(key))?.book.progress).toEqual(base)
 expect(host!.textContent).not.toContain('本机目录缓存不可用')
 expect(q.save).not.toHaveBeenCalled()
})

it('persists a refreshed directory and matching body when the book has nested progress', async () => {
  const target = { ...row, url: 'https://fixture.invalid/moved', title: '新章名' }
  await open(false, async () => {
    mockBookWithProgress()
    vi.mocked(api.chapters)
      .mockResolvedValueOnce({ book_id:id, source_id:source, source_version:1, total:1, items:[row] })
      .mockResolvedValueOnce({ book_id:id, source_id:source, source_version:2, total:1, items:[target] })
    vi.mocked(api.content).mockResolvedValue({
      chapter:target, source_id:source, source_version:2, is_overridden:false, cached:false, word_count:4, content:'合成正文',
    })
  })
  expect(api.chapters).toHaveBeenCalledTimes(2)
  expect(await db.books.get(key)).toMatchObject({ book:{ progress:base }, toc:{ source_version:2, items:[target] } })
  expect((await db.chapters.get(key+':0'))?.content.chapter).toEqual(target)
  expect(host!.textContent).not.toContain('本机目录缓存不可用')
})

it('R2-FE02 remote resolution cannot replace an unseen peer draft', async () => {
  await open(false, async () => {
    await db.positions.put({ key, owner, base: {...base,version:2}, index:0, offset:2, dirty:true, writer:'old' })
  })
  const button = host!.querySelectorAll<HTMLButtonElement>('.reader-conflict button')[1]!
  await vi.waitFor(async () => expect((await db.positions.get(key))?.writer).not.toBe('old'))
  const peer = { key, owner, base, index:0, offset:8, dirty:true, writer:'peer' }
  await db.positions.put(peer)
  button.click()
  await vi.waitFor(() => expect(host!.querySelector('.reader-conflict') === null || host!.textContent?.includes('另一标签页')).toBe(true))
  expect(await db.positions.get(key)).toEqual(peer)
  expect(host!.querySelector('.reader-conflict')).toBeTruthy()
})
