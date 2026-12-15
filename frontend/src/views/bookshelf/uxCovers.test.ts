import { createApp, h, nextTick, type App, type VNode } from 'vue'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { afterEach, expect, it, vi } from 'vitest'
import { api } from '@/api/reader'
import { setSession, type Model } from '@/api/client'
import BookshelfView from './BookshelfView.vue'
import { loadBookCover } from './coverCache'

vi.mock('element-plus', async () => {
  const { h } = await import('vue')
  const panels = Object.fromEntries(['ElButton', 'ElAlert', 'ElEmpty', 'ElPagination', 'ElTabs', 'ElTabPane', 'ElSkeleton', 'ElForm', 'ElFormItem', 'ElSelect', 'ElOption', 'ElTag']
    .map(name => [name, (_: unknown, { slots, attrs }: { slots: { default?: () => VNode[] }; attrs: Record<string, unknown> }) => h('div', attrs, slots.default?.())]))
  return {
    ...panels,
    ElDialog: (_: unknown, { slots, attrs }: { slots: { default?: () => VNode[] }; attrs: Record<string, unknown> }) =>
      attrs.modelValue ? h('div', { role: 'dialog', 'aria-label': attrs.title }, slots.default?.()) : null,
    ElInput: (_: unknown, { attrs }: { attrs: Record<string, unknown> }) => h('input', { 'aria-label': attrs['aria-label'], value: attrs.modelValue }),
    ElMessageBox: { confirm: vi.fn() },
  }
})
let app: App | undefined
let host: HTMLDivElement
afterEach(() => { app?.unmount(); app = undefined; host?.remove(); setSession(null); vi.unstubAllGlobals(); vi.restoreAllMocks() })
async function mount() {
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/', component: BookshelfView }] })
  await router.push('/')
  host = document.createElement('div'); document.body.append(host)
  app = createApp({ render: () => h(RouterView) }); app.use(router); app.mount(host)
  await nextTick()
  return router
}
it('prioritizes the three visible cards of a nine-book shelf without extra requests or cross-account reuse', async () => {
  type Observer = { callback: IntersectionObserverCallback; node?: Element }
  const observers: Observer[]=[]
  vi.stubGlobal('IntersectionObserver', class {
    constructor(public callback: IntersectionObserverCallback) { observers.push(this) }
    node?: Element
    observe(node: Element) { this.node=node }
    disconnect() {}
  })
  const sess = (id: string, token: string): Model<'TokensResponse'> => ({access_token:token,refresh_token:'fixture-r',token_type:'Bearer',expires_in:900,
    user:{id,username:id,role:'user',token_version:1,created_at:''}})
  setSession(sess('fixture-shelf-a','fixture-old'))
  const shelf = Array.from({length:9}, (_,i) => ({id:'ux-'+i,name:'样书'+i,book_type:'online',cover_url:'https://covers.fixture.invalid/'+i,active_book_url:'https://src.fixture.invalid/book',total_chapters:12}))
  vi.spyOn(api,'books').mockResolvedValue({items:shelf,total:9,page:1,page_size:20} as Model<'BookPage'>)
  const realURL=URL
  let created=0
  const revoke=vi.fn()
  vi.stubGlobal('URL',class extends realURL { static createObjectURL(){return 'blob:ux-'+(++created)} static revokeObjectURL=revoke })
  let clock=0, peak=0
  const queue=new Map<number,{at:number; finish:(response:Response)=>void}>()
  const ordered: number[]=[]
  const fetcher=vi.fn(async (url:string,options:RequestInit) => {
    const i=Number(url.match(/\/books\/ux-(\d+)\/cover$/)?.[1])
    if(!Number.isInteger(i)) throw new Error('unexpected fixture URL')
    expect(new Headers(options.headers).get('X-YLReader-Session')).toMatch(/^fixture-/)
    ordered.push(i)
    return new Promise<Response>(finish => {
      expect(queue.has(i)).toBe(false)
      queue.set(i,{ at:clock+(i<3?20:100), finish }); peak=Math.max(peak,queue.size)
    })
  })
  vi.stubGlobal('fetch',fetcher)
  await mount()
  await vi.waitFor(()=>expect(observers).toHaveLength(9))
  function intersect(i:number,visible:boolean) {
    const target=observers[i]!
    const top=visible?0:window.innerHeight+12
    target.callback([{target:target.node!,isIntersecting:true,boundingClientRect:new DOMRect(0,top,110,160)} as IntersectionObserverEntry], {} as IntersectionObserver)
  }
  // Deliberately deliver overscan notifications first, in the same sampling turn.
  for(let i=3;i<9;i++) intersect(i,false)
  for(let i=0;i<3;i++) intersect(i,true)
  const settled=()=>new Promise<void>(done=>setTimeout(done,0))
  await settled(); await settled()
  const placeholder=Boolean(host.querySelector('.book-cover')?.textContent?.includes('样书0'))
  const starts=ordered.slice(0,4)
  let first: number | undefined, viewport: number | undefined
  for(clock=20;clock<=400;clock+=20) {
    for(const [i, job] of queue) if(job.at<=clock) {
      queue.delete(i); job.finish(new Response(new Blob(['fixture'],{type:'image/png'}),{headers:{'Content-Type':'image/png'}}))
    }
    await settled()
    if(first===undefined && host.querySelector('.book-cover img')) first=clock
    if(viewport===undefined && [...host.querySelectorAll('.book-cover')].slice(0,3).every(card=>card.querySelector('img'))) viewport=clock
  }
  const cold=fetcher.mock.calls.length
  const coldImages=host.querySelectorAll('.book-cover img').length
  const source = shelf[0]!
  await Promise.all([
    loadBookCover('fixture-shelf-a',source.id,source.cover_url),
    loadBookCover('fixture-shelf-a',source.id,source.cover_url),
  ])
  const afterDuplicate=fetcher.mock.calls.length
  setSession(sess('fixture-shelf-a','fixture-old'))
  await settled()
  const afterRefresh=fetcher.mock.calls.length
  app!.unmount(); app=undefined; host.remove()
  await mount()
  await vi.waitFor(()=>expect(host.querySelectorAll('.book-cover img')).toHaveLength(9))
  const warm=fetcher.mock.calls.length-afterRefresh
  setSession(null)
  await settled()
  const afterLogout=host.querySelectorAll('.book-cover img').length
  const released=revoke.mock.calls.length
  console.log('UX03_METRICS '+JSON.stringify({cold,coldImages,duplicates:afterDuplicate-cold,refresh:afterRefresh-afterDuplicate,warm,peak,first,viewport,starts,placeholder,afterLogout,released}))
  expect({cold,coldImages,afterDuplicate,afterRefresh,warm,peak,afterLogout,released}).toEqual({cold:9,coldImages:9,afterDuplicate:9,afterRefresh:9,warm:0,peak:4,afterLogout:0,released:9})
  expect(starts.slice(0,3)).toEqual([0,1,2])
  expect({first,viewport,placeholder}).toEqual({first:20,viewport:20,placeholder:true})
})

it('ignores late cover bytes from a previous bookshelf after switching accounts', async () => {
  const session=(id:string):Model<'TokensResponse'>=>({access_token:id,refresh_token:'fixture',token_type:'Bearer',expires_in:900,user:{id,username:id,role:'user',token_version:1,created_at:''}})
  setSession(session('fixture-before'))
  const book=(id:string):Model<'BookPage'>=>({items:[{id,name:id,book_type:'online',cover_url:'https://covers.fixture.invalid/'+id,total_chapters:1}],total:1,page:1,page_size:20} as Model<'BookPage'>)
  vi.spyOn(api,'books').mockResolvedValueOnce(book('old')).mockResolvedValue(book('new'))
  const RealURL=URL
  const create=vi.fn(()=> 'blob:new-fixture')
  vi.stubGlobal('URL',class extends RealURL { static createObjectURL=create; static revokeObjectURL=vi.fn() })
  let finish!: (response:Response)=>void
  const img=()=>new Response(new Blob(['synthetic'],{type:'image/png'}),{headers:{'Content-Type':'image/png'}})
  const fetcher=vi.fn((_url:string, _opts:RequestInit)=>Promise.resolve(img())).mockImplementationOnce(()=>new Promise(resolve=>{finish=resolve}))
  vi.stubGlobal('fetch',fetcher)
  await mount()
  await vi.waitFor(()=>expect(fetcher).toHaveBeenCalledTimes(1))
  const oldSignal=fetcher.mock.calls[0]?.[1].signal
  setSession(session('fixture-after'))
  finish(img())
  await vi.waitFor(()=> expect(host.querySelector('img.book-cover-img')?.getAttribute('alt')).toBe('new'))
  expect(oldSignal?.aborted).toBe(true)
  expect(fetcher.mock.calls.map(([url])=>url)).toEqual(['/api/v1/books/old/cover','/api/v1/books/new/cover'])
  expect(create).toHaveBeenCalledTimes(1)
})

it('requests an imported local book cover without an external URL, and never exposes it after logout', async () => {
  setSession({access_token:'fixture-local',refresh_token:'fixture-local',token_type:'Bearer',expires_in:900,
    user:{id:'local-owner',username:'local-owner',role:'user',token_version:1,created_at:''}})
  vi.spyOn(api, 'books').mockResolvedValue({items:[{id:'local-epub',name:'Imported fixture',book_type:'local',cover_url:null,total_chapters:1}],
    total:1,page:1,page_size:20} as Model<'BookPage'>)
  const RealURL = URL
  const revoke = vi.fn()
  vi.stubGlobal('URL', class extends RealURL {
    static createObjectURL() { return 'blob:local-fixture' }
    static revokeObjectURL = revoke
  })
  const fetcher = vi.fn(async (url: string) => {
    expect(url).toMatch(/\/books\/local-epub\/cover$/)
    return new Response(new Blob(['fixture'], {type:'image/png'}), {headers:{'Content-Type':'image/png'}})
  })
  vi.stubGlobal('fetch', fetcher)
  await mount()
  await vi.waitFor(() => expect(host.querySelector('.book-cover img')?.getAttribute('src')).toBe('blob:local-fixture'))
  expect(fetcher).toHaveBeenCalledTimes(1)
  setSession(null)
  await vi.waitFor(() => expect(host.querySelector('.book-cover img')).toBeNull())
  expect(revoke).toHaveBeenCalledWith('blob:local-fixture')
})
