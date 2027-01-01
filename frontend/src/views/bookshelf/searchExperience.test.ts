import { createApp, h, nextTick, type App, type VNode } from 'vue'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { api } from '@/api/reader'
import { ApiError, setSession, type Model } from '@/api/client'
import { clearMutationFenceMemory, createMutationFence } from '@/views/reader/mutationFence'
import BookshelfView from './BookshelfView.vue'

vi.mock('element-plus', async () => {
  const { h, defineComponent } = await import('vue')
  const names = ['ElEmpty','ElPagination','ElTabs','ElTabPane','ElSkeleton','ElForm','ElFormItem','ElSelect','ElOption','ElTag']
  return {
    ...Object.fromEntries(names.map(name => [name, (_: unknown, { slots }: { slots: { default?: () => VNode[] } }) => h('div', slots.default?.())])),
    ElButton: (_: unknown, { attrs, slots }: { attrs: Record<string, unknown>; slots: { default?: () => VNode[] } }) => h('button', attrs, slots.default?.()),
    ElAlert: defineComponent({ props: {title:String,closable:Boolean}, emits:['close'], setup(props,{emit}) {
      return ()=>h('div',{title:props.title},[props.title,props.closable ? h('button',{class:'fixture-close-notice',onClick:()=>emit('close')},'close') : null])
    }}),
    ElInput: defineComponent({ props: ['modelValue'], emits: ['update:modelValue'], setup(props, { attrs, emit }) {
      return () => h('input', { 'aria-label': attrs['aria-label'], value: props.modelValue, onInput: (e: Event) => emit('update:modelValue', (e.target as HTMLInputElement).value) })
    } }),
    ElDialog: () => null, ElMessageBox: { confirm: vi.fn() },
  }
})
let app: App | undefined, host: HTMLDivElement
function owner(id?:string) {
  setSession(id ? {access_token:'fixture-'+id,user:{id,username:id,role:'user',created_at:''}} : null)
}
const group=(source_id:string,names:string[]):Model<'SearchGroup'>=>({source_id,source_name:'源 '+source_id,items:names.map((name,i)=>({source_id,name,author:'作者',book_url:'https://fixture.invalid/'+source_id+'/'+i}))})
const a=group('a',['无关','关键词','关键词续集']), b=group('b',['关键词','关键词续集']), c=group('c',['另一部'])
const response=(groups:Model<'SearchGroup'>[]):Model<'SearchResponse'>=>({keyword:'关键词',groups,failures:[],total:groups.reduce((n,g)=>n+g.items.length,0)})
const shelfBook={id:'fixture-added',name:'关键词',author:'作者',book_type:'online',status:'unknown',total_chapters:1} as Model<'Book'>
beforeEach(()=>{ localStorage.clear(); sessionStorage.clear(); clearMutationFenceMemory(); owner('alpha'); host=document.createElement('div'); document.body.append(host); vi.spyOn(api,'books').mockResolvedValue({items:[],total:0,page:1,page_size:20}) })
afterEach(()=>{app?.unmount();app=undefined;host?.remove();owner();localStorage.clear();sessionStorage.clear();clearMutationFenceMemory();vi.restoreAllMocks()})
async function mount() {
  const router=createRouter({history:createMemoryHistory(),routes:[{path:'/',component:BookshelfView},{path:'/reader/:bookId',component:{render:()=>h('div')}}]})
  await router.push('/');app=createApp({render:()=>h(RouterView)}).use(router);app.mount(host);await nextTick();return router
}
const names=()=>[...host.querySelectorAll('.search-result h3')].map(e=>e.textContent)
const find=<T extends HTMLElement>(selector:string)=>host.querySelector<T>(selector)!
function type(term:string){ const input=find<HTMLInputElement>('input[aria-label="搜索书籍"]'); input.value=term;input.dispatchEvent(new Event('input',{bubbles:true})) }
function submit(term:string){type(term);find<HTMLFormElement>('.discovery-search-row').dispatchEvent(new Event('submit',{bubbles:true,cancelable:true}))}
function select(label:string,value:string){const el=find<HTMLSelectElement>('select[aria-label="'+label+'"]');el.value=value;el.dispatchEvent(new Event('change',{bubbles:true}))}
function deferred<T>(){let resolve!:(x:T)=>void;const promise=new Promise<T>(r=>{resolve=r});return {promise,resolve}}
it('ranks streaming results with the submitted term, keeps original arrival order after final response, combines local filters without requests',async()=>{
  const done=deferred<Model<'SearchResponse'>>();let onGroup!:(g:Model<'SearchGroup'>)=>void
  const search=vi.spyOn(api,'search').mockImplementation((_term,_signal,cb)=>{onGroup=cb!;return done.promise})
  await mount();submit('关键词');onGroup(a);await nextTick()
  expect(names()).toEqual(['关键词','关键词续集','无关'])
  type('无关');await nextTick();expect(names()).toEqual(['关键词','关键词续集','无关'])
  onGroup(b);onGroup(c);await nextTick()
  expect(names()).toEqual(['关键词','关键词续集','无关','另一部'])
  expect(find<HTMLButtonElement>('.history-term').disabled).toBe(true)
  // The authoritative final groups are deliberately delivered in a different order.
  done.resolve(response([c,b,a]));await vi.waitFor(()=>expect(find<HTMLButtonElement>('.history-term').disabled).toBe(false))
  select('搜书结果排序','arrival');await nextTick();expect(names()).toEqual(['无关','关键词','关键词续集','另一部'])
  select('搜书结果排序','sources_desc');await nextTick();expect(names()).toEqual(['关键词','关键词续集','无关','另一部'])
  find<HTMLInputElement>('input[aria-label="仅看多源命中"]').click();await nextTick();expect(names()).toEqual(['关键词','关键词续集'])
  select('按来源筛选已返回结果','a');await nextTick();expect(names()).toEqual(['关键词','关键词续集'])
  expect([...host.querySelectorAll('.search-result small')].map(v=>v.textContent)).toEqual(['源 a','源 a'])
  select('按来源筛选已返回结果','c');await nextTick();expect(names()).toEqual([]);expect(host.textContent).toContain('当前筛选条件下没有匹配结果')
  expect(search).toHaveBeenCalledTimes(1)
  const clear=[...host.querySelectorAll<HTMLButtonElement>('.discovery-search-row button')].find(x=>x.textContent==='清空')!
  clear.click();await nextTick();expect(names()).toEqual([])
  search.mockResolvedValue(response([a,b,c]));submit('关键词');await vi.waitFor(()=>expect(names()).toHaveLength(4))
  expect(find<HTMLSelectElement>('select[aria-label="搜书结果排序"]').value).toBe('relevance')
  expect(find<HTMLInputElement>('input[aria-label="仅看多源命中"]').checked).toBe(false)
})
it('repeats history immediately, clears only current owner, hides history and aborts pending search on account change',async()=>{
  localStorage.setItem('ylreader:search-history:alpha',JSON.stringify(['旧词']))
  localStorage.setItem('ylreader:search-history:beta',JSON.stringify(['乙词']))
  const held=deferred<Model<'SearchResponse'>>()
  const search=vi.spyOn(api,'search').mockReturnValueOnce(held.promise).mockResolvedValue(response([c]))
  await mount();expect(find('.history-term').textContent).toBe('旧词')
  find<HTMLButtonElement>('.history-term').click();expect(search.mock.calls[0]?.[0]).toBe('旧词')
  await nextTick();expect(find<HTMLButtonElement>('.history-term').disabled).toBe(true)
  const signal=search.mock.calls[0]?.[1]
  owner('beta');await nextTick();expect(signal?.aborted).toBe(true);expect(find('.history-term').textContent).toBe('乙词')
  held.resolve(response([a]));await nextTick();expect(names()).toEqual([])
  find<HTMLButtonElement>('.history-term').click();await vi.waitFor(()=>expect(names()).toEqual(['另一部']))
  expect(search.mock.calls[1]?.[0]).toBe('乙词')
  find<HTMLButtonElement>('.history-clear').click();await nextTick();expect(host.querySelector('.search-history')).toBeNull()
  expect(search).toHaveBeenCalledTimes(2);expect(localStorage.getItem('ylreader:search-history:alpha')).toBe(JSON.stringify(['旧词']))
  owner();await nextTick();expect(host.querySelector('.search-history')).toBeNull()
  owner('alpha');await nextTick();expect(find('.history-term').textContent).toBe('旧词')
})
it('adds selected book, shows exactly one result button and an external quick-read to the returned id',async()=>{
  vi.spyOn(api,'search').mockResolvedValue(response([a,b]))
  const add=vi.spyOn(api,'addBook').mockResolvedValue(shelfBook)
  const router=await mount();submit('关键词');await vi.waitFor(()=>expect(names()).toHaveLength(3))
  const row=find<HTMLElement>('.search-result')
  expect(row.querySelectorAll('button')).toHaveLength(1)
  const variant=row.querySelector<HTMLSelectElement>('select')!
  variant.selectedIndex=1;variant.dispatchEvent(new Event('change',{bubbles:true}));await nextTick()
  row.querySelector('button')!.click()
  await vi.waitFor(()=>expect(find('.added-read')?.textContent).toBe('立即阅读'))
  expect(add).toHaveBeenCalledExactlyOnceWith(b.items[0], expect.any(AbortSignal))
  expect(row.querySelectorAll('button')).toHaveLength(1);expect(row.querySelector('button')?.textContent).toBe('已放入书架')
  expect(find('.added-read').closest('.search-result')).toBeNull()
  find<HTMLButtonElement>('.added-read').click();await vi.waitFor(()=>expect(router.currentRoute.value.path).toBe('/reader/fixture-added'))
})
it('clears quick read on notice close, clear search and owner change, ignores late add completion after clear',async()=>{
  vi.spyOn(api,'search').mockResolvedValue(response([a]))
  const held=deferred<Model<'Book'>>();const add=vi.spyOn(api,'addBook').mockResolvedValueOnce(shelfBook).mockReturnValueOnce(held.promise).mockResolvedValue(shelfBook)
  await mount();submit('关键词');await vi.waitFor(()=>expect(names()).toHaveLength(3))
  find<HTMLButtonElement>('.search-result button').click();await vi.waitFor(()=>expect(find('.added-read')).not.toBeNull())
  find<HTMLButtonElement>('.fixture-close-notice').click();await nextTick();expect(host.querySelector('.added-read')).toBeNull()
  const clear=()=>[...host.querySelectorAll<HTMLButtonElement>('.discovery-search-row button')].find(x=>x.textContent==='清空')!.click()
  clear();await nextTick();expect(names()).toEqual([]);submit('关键词');await vi.waitFor(()=>expect(names()).toHaveLength(3))
  find<HTMLButtonElement>('.search-result button').click();await nextTick();expect(add).toHaveBeenCalledTimes(2)
  clear();held.resolve(shelfBook);await nextTick();await nextTick();expect(host.querySelector('.added-read')).toBeNull()
  owner('beta');await nextTick();expect(names()).toEqual([]);submit('关键词');await vi.waitFor(()=>expect(names()).toHaveLength(3));find<HTMLButtonElement>('.search-result button').click()
  await vi.waitFor(()=>expect(find('.added-read')).not.toBeNull());owner('gamma');await nextTick();expect(host.querySelector('.added-read')).toBeNull()
})

it('P2-17 clear search keeps in-flight add lock and suppresses stale receipt',async()=>{
 const held=deferred<Model<'Book'>>(),added=vi.spyOn(api,'addBook').mockReturnValue(held.promise)
 vi.spyOn(api,'search').mockResolvedValue(response([a]));await mount();submit('关键词');await vi.waitFor(()=>expect(names()).toHaveLength(3))
 const plus=()=>[...host.querySelectorAll<HTMLButtonElement>('.search-result button')].find(x=>x.textContent?.includes('加入书架'))!
 plus().click();await vi.waitFor(()=>expect(added).toHaveBeenCalledTimes(1))
 try{[...host.querySelectorAll<HTMLButtonElement>('.discovery-search-row button')].find(x=>x.textContent==='清空')!.click();await nextTick();submit('关键词');await vi.waitFor(()=>expect(names()).toHaveLength(3))
 expect(plus().disabled).toBe(true);plus().click();expect(added).toHaveBeenCalledTimes(1)}
 finally{held.resolve(shelfBook)}
 await vi.waitFor(()=>expect(host.querySelector('.added-read')).toBeNull())
})

it('offers reselect-source action when a search result matches a needs_source book on the shelf', async () => {
  const orphanBook = {
    id: 'book-orphan',
    name: '从金刚功开始肉身成圣',
    author: '作者：不偷半日闲',
    book_type: 'online',
    status: 'unknown',
    total_chapters: 650,
    active_source_id: null,
    active_book_url: null,
    needs_source: true,
  } as Model<'Book'>
  vi.spyOn(api, 'books').mockResolvedValue({ items: [orphanBook], total: 1, page: 1, page_size: 20 })
  vi.spyOn(api, 'search').mockResolvedValue({
    keyword: '从金刚功开始肉身成圣',
    total: 1,
    failures: [],
    groups: [{
      source_id: 'src-sudugu',
      source_name: '速读谷',
      items: [{
        source_id: 'src-sudugu',
        book_url: 'https://www.sudugu520.com/426/',
        toc_url: 'https://www.sudugu520.com/426/toc',
        name: '从金刚功开始肉身成圣',
        author: '不偷半日闲',
      }],
    }],
  } as Model<'SearchResponse'>)
  const mappings = vi.spyOn(api, 'mappings').mockResolvedValue([])
  const addMapping = vi.spyOn(api, 'addMapping').mockResolvedValue({
    id: 'm-new',
    book_id: 'book-orphan',
    source_id: 'src-sudugu',
    book_url: 'https://www.sudugu520.com/426/',
    sync_status: 'pending',
  } as Model<'BookSourceMapping'>)
  const addBook = vi.spyOn(api, 'addBook')

  const router = await mount()
  await vi.waitFor(() => expect(host.textContent).toContain('需要重新选源'))
  submit('从金刚功开始肉身成圣')
  await vi.waitFor(() => expect(names()).toEqual(['从金刚功开始肉身成圣']))

  const action = find<HTMLButtonElement>('.search-result button')
  expect(action.textContent).toBe('重新选源')
  expect(action.disabled).toBe(false)
  action.click()

  await vi.waitFor(() => expect(router.currentRoute.value.path).toBe('/reader/book-orphan'))
  expect(router.currentRoute.value.query.switch_source).toBe('src-sudugu')
  expect((router.options.history.state as { reselectBookUrl?: string }).reselectBookUrl).toBe('https://www.sudugu520.com/426/')
  expect(mappings).toHaveBeenCalledWith('book-orphan', expect.any(AbortSignal))
  expect(addMapping).toHaveBeenCalledWith('book-orphan', {
    source_id: 'src-sudugu',
    book_url: 'https://www.sudugu520.com/426/',
    toc_url: 'https://www.sudugu520.com/426/toc',
  }, expect.any(AbortSignal))
  expect(addBook).not.toHaveBeenCalled()
})

it('refuses duplicate same-source different-URL binding during discovery reselect to preserve catalogue ownership', async () => {
  const orphanBook = {
    id: 'book-orphan',
    name: '从金刚功开始肉身成圣',
    author: '作者：不偷半日闲',
    book_type: 'online',
    status: 'unknown',
    total_chapters: 650,
    active_source_id: null,
    active_book_url: null,
    needs_source: true,
  } as Model<'Book'>
  vi.spyOn(api, 'books').mockResolvedValue({ items: [orphanBook], total: 1, page: 1, page_size: 20 })
  vi.spyOn(api, 'search').mockResolvedValue({
    keyword: '从金刚功开始肉身成圣',
    total: 1,
    failures: [],
    groups: [{
      source_id: 'src-sudugu',
      source_name: '速读谷',
      items: [{
        source_id: 'src-sudugu',
        book_url: 'https://www.sudugu520.com/426-alt/',
        name: '从金刚功开始肉身成圣',
        author: '不偷半日闲',
      }],
    }],
  } as Model<'SearchResponse'>)
  vi.spyOn(api, 'mappings').mockResolvedValue([{
    id: 'm-existing',
    book_id: 'book-orphan',
    source_id: 'src-sudugu',
    book_url: 'https://www.sudugu520.com/426/',
    sync_status: 'pending',
  } as Model<'BookSourceMapping'>])
  const addMapping = vi.spyOn(api, 'addMapping')

  const router = await mount()
  await vi.waitFor(() => expect(host.textContent).toContain('需要重新选源'))
  submit('从金刚功开始肉身成圣')
  await vi.waitFor(() => expect(names()).toEqual(['从金刚功开始肉身成圣']))

  find<HTMLButtonElement>('.search-result button').click()
  await vi.waitFor(() => expect(host.textContent).toContain('同源多址冲突'))
  expect(addMapping).not.toHaveBeenCalled()
  expect(router.currentRoute.value.path).toBe('/')
})

it('detects needs_source books hidden on later shelf pages via active_source_id === null and routes to source reselect', async () => {
  vi.spyOn(api, 'books').mockResolvedValue({ items: [], total: 25, page: 1, page_size: 20 })
  vi.spyOn(api, 'search').mockResolvedValue({
    keyword: '从金刚功开始肉身成圣',
    total: 1,
    failures: [],
    groups: [{
      source_id: 'src-sudugu',
      source_name: '速读谷',
      items: [{
        source_id: 'src-sudugu',
        book_url: 'https://www.sudugu520.com/426/',
        name: '从金刚功开始肉身成圣',
        author: '不偷半日闲',
      }],
    }],
  } as Model<'SearchResponse'>)
  // Intentionally omit needs_source to verify active_source_id === null fallback too.
  vi.spyOn(api, 'addBook').mockResolvedValue({
    id: 'book-page-2',
    name: '从金刚功开始肉身成圣',
    author: '作者：不偷半日闲',
    book_type: 'online',
    status: 'unknown',
    total_chapters: 650,
    active_source_id: null,
    active_book_url: null,
  } as Model<'Book'>)

  const router = await mount()
  submit('从金刚功开始肉身成圣')
  await vi.waitFor(() => expect(names()).toEqual(['从金刚功开始肉身成圣']))

  const action = find<HTMLButtonElement>('.search-result button')
  expect(action.textContent).toBe('加入书架')
  action.click()

  await vi.waitFor(() => expect(router.currentRoute.value.path).toBe('/reader/book-page-2'))
  expect(router.currentRoute.value.query.switch_source).toBe('src-sudugu')
  expect((router.options.history.state as { reselectBookUrl?: string }).reselectBookUrl).toBe('https://www.sudugu520.com/426/')
})

it('does not force navigation when search is cleared while reselect mapping request is still in flight', async () => {
  const orphanBook = {
    id: 'book-orphan',
    name: '从金刚功开始肉身成圣',
    author: '作者：不偷半日闲',
    book_type: 'online',
    status: 'unknown',
    total_chapters: 650,
    active_source_id: null,
    active_book_url: null,
    needs_source: true,
  } as Model<'Book'>
  vi.spyOn(api, 'books').mockResolvedValue({ items: [orphanBook], total: 1, page: 1, page_size: 20 })
  vi.spyOn(api, 'search').mockResolvedValue({
    keyword: '从金刚功开始肉身成圣',
    total: 1,
    failures: [],
    groups: [{
      source_id: 'src-sudugu',
      source_name: '速读谷',
      items: [{
        source_id: 'src-sudugu',
        book_url: 'https://www.sudugu520.com/426/',
        name: '从金刚功开始肉身成圣',
        author: '不偷半日闲',
      }],
    }],
  } as Model<'SearchResponse'>)
  vi.spyOn(api, 'mappings').mockResolvedValue([])
  const pendingMapping = deferred<Model<'BookSourceMapping'>>()
  vi.spyOn(api, 'addMapping').mockReturnValue(pendingMapping.promise)

  const router = await mount()
  await vi.waitFor(() => expect(host.textContent).toContain('需要重新选源'))
  submit('从金刚功开始肉身成圣')
  await vi.waitFor(() => expect(names()).toEqual(['从金刚功开始肉身成圣']))

  find<HTMLButtonElement>('.search-result button').click()
  await vi.waitFor(() => expect(api.addMapping).toHaveBeenCalledTimes(1))

  const clearBtn = [...host.querySelectorAll<HTMLButtonElement>('.discovery-search-row button')].find(x => x.textContent === '清空')!
  clearBtn.click()
  await nextTick()

  pendingMapping.resolve({
    id: 'm-new',
    book_id: 'book-orphan',
    source_id: 'src-sudugu',
    book_url: 'https://www.sudugu520.com/426/',
    sync_status: 'pending',
  } as Model<'BookSourceMapping'>)
  await nextTick()
  await nextTick()

  expect(router.currentRoute.value.path).toBe('/')
})

it('NEW-12 cancels stale navigation when user switches search result variant while reselect binding is in flight', async () => {
  const orphanBook = {
    id: 'book-orphan',
    name: '从金刚功开始肉身成圣',
    author: '作者：不偷半日闲',
    book_type: 'online',
    status: 'unknown',
    total_chapters: 650,
    active_source_id: null,
    active_book_url: null,
    needs_source: true,
  } as Model<'Book'>
  vi.spyOn(api, 'books').mockResolvedValue({ items: [orphanBook], total: 1, page: 1, page_size: 20 })
  vi.spyOn(api, 'search').mockResolvedValue({
    keyword: '从金刚功开始肉身成圣',
    total: 2,
    failures: [],
    groups: [
      {
        source_id: 'src-a',
        source_name: '源A',
        items: [{
          source_id: 'src-a',
          book_url: 'https://a.fixture.invalid/426/',
          name: '从金刚功开始肉身成圣',
          author: '不偷半日闲',
        }],
      },
      {
        source_id: 'src-b',
        source_name: '源B',
        items: [{
          source_id: 'src-b',
          book_url: 'https://b.fixture.invalid/426/',
          name: '从金刚功开始肉身成圣',
          author: '不偷半日闲',
        }],
      },
    ],
  } as Model<'SearchResponse'>)
  vi.spyOn(api, 'mappings').mockResolvedValue([])
  const pendingMapping = deferred<Model<'BookSourceMapping'>>()
  vi.spyOn(api, 'addMapping').mockReturnValue(pendingMapping.promise)

  const router = await mount()
  await vi.waitFor(() => expect(host.textContent).toContain('需要重新选源'))
  submit('从金刚功开始肉身成圣')
  await vi.waitFor(() => expect(names()).toEqual(['从金刚功开始肉身成圣']))

  // Start reselect on variant A, then switch dropdown to variant B before A resolves.
  find<HTMLButtonElement>('.search-result button').click()
  await vi.waitFor(() => expect(api.addMapping).toHaveBeenCalledTimes(1))

  const picker = find<HTMLSelectElement>('.variant-picker')
  picker.selectedIndex = 1
  picker.dispatchEvent(new Event('change', { bubbles: true }))
  await nextTick()

  pendingMapping.resolve({
    id: 'm-a',
    book_id: 'book-orphan',
    source_id: 'src-a',
    book_url: 'https://a.fixture.invalid/426/',
    sync_status: 'pending',
  } as Model<'BookSourceMapping'>)
  await nextTick()
  await nextTick()

  expect(router.currentRoute.value.path).toBe('/')
})

it('NEW-14 uses mutationFence to prevent blind retry after unknown ACK and reconciles on authoritative read', async () => {
  const orphanBook = {
    id: 'book-orphan',
    name: '从金刚功开始肉身成圣',
    author: '作者：不偷半日闲',
    book_type: 'online',
    status: 'unknown',
    total_chapters: 650,
    active_source_id: null,
    active_book_url: null,
    needs_source: true,
  } as Model<'Book'>
  vi.spyOn(api, 'books').mockResolvedValue({ items: [orphanBook], total: 1, page: 1, page_size: 20 })
  vi.spyOn(api, 'search').mockResolvedValue({
    keyword: '从金刚功开始肉身成圣',
    total: 1,
    failures: [],
    groups: [{
      source_id: 'src-sudugu',
      source_name: '速读谷',
      items: [{
        source_id: 'src-sudugu',
        book_url: 'https://www.sudugu520.com/426/',
        name: '从金刚功开始肉身成圣',
        author: '不偷半日闲',
      }],
    }],
  } as Model<'SearchResponse'>)

  const mappingsSpy = vi.spyOn(api, 'mappings')
    .mockResolvedValueOnce([])
    .mockResolvedValueOnce([])
    .mockResolvedValueOnce([{
      id: 'm-committed',
      book_id: 'book-orphan',
      source_id: 'src-sudugu',
      book_url: 'https://www.sudugu520.com/426/',
      sync_status: 'pending',
    } as Model<'BookSourceMapping'>])
  const addMappingSpy = vi.spyOn(api, 'addMapping')
    .mockRejectedValueOnce(new ApiError(503, 'service_unavailable', { error: { code: 'service_unavailable' } }))

  const router = await mount()
  await vi.waitFor(() => expect(host.textContent).toContain('需要重新选源'))
  submit('从金刚功开始肉身成圣')
  await vi.waitFor(() => expect(names()).toEqual(['从金刚功开始肉身成圣']))

  // 1st click: POST fails with 503 unknown ACK -> fence retains unconfirmed intent.
  find<HTMLButtonElement>('.search-result button').click()
  await vi.waitFor(() => expect(host.textContent).toContain('尚未确认'))
  expect(addMappingSpy).toHaveBeenCalledTimes(1)
  expect(router.currentRoute.value.path).toBe('/')

  // 2nd click while server still hasn't committed (GET /mappings returns []) -> MUST NOT blind retry POST!
  find<HTMLButtonElement>('.search-result button').click()
  await vi.waitFor(() => expect(mappingsSpy).toHaveBeenCalledTimes(2))
  expect(addMappingSpy).toHaveBeenCalledTimes(1)
  expect(host.textContent).toContain('尚未确认')
  expect(router.currentRoute.value.path).toBe('/')

  // 3rd click after delayed commit becomes visible on GET /mappings -> clears fence and navigates without another POST.
  find<HTMLButtonElement>('.search-result button').click()
  await vi.waitFor(() => expect(router.currentRoute.value.path).toBe('/reader/book-orphan'))
  expect(addMappingSpy).toHaveBeenCalledTimes(1)
})

it('NEW-14 verifies 409 conflict via authoritative mappings read instead of blindly swallowing it', async () => {
  const orphanBook = {
    id: 'book-orphan',
    name: '从金刚功开始肉身成圣',
    author: '作者：不偷半日闲',
    book_type: 'online',
    status: 'unknown',
    total_chapters: 650,
    active_source_id: null,
    active_book_url: null,
    needs_source: true,
  } as Model<'Book'>
  vi.spyOn(api, 'books').mockResolvedValue({ items: [orphanBook], total: 1, page: 1, page_size: 20 })
  vi.spyOn(api, 'search').mockResolvedValue({
    keyword: '从金刚功开始肉身成圣',
    total: 1,
    failures: [],
    groups: [{
      source_id: 'src-sudugu',
      source_name: '速读谷',
      items: [{
        source_id: 'src-sudugu',
        book_url: 'https://www.sudugu520.com/426-new/',
        name: '从金刚功开始肉身成圣',
        author: '不偷半日闲',
      }],
    }],
  } as Model<'SearchResponse'>)

  // Initial GET returns empty, concurrent writer binds another URL -> POST returns 409 -> authoritative re-read sees different URL.
  vi.spyOn(api, 'mappings')
    .mockResolvedValueOnce([])
    .mockResolvedValueOnce([{
      id: 'm-other',
      book_id: 'book-orphan',
      source_id: 'src-sudugu',
      book_url: 'https://www.sudugu520.com/426-old/',
      sync_status: 'pending',
    } as Model<'BookSourceMapping'>])
  vi.spyOn(api, 'addMapping').mockRejectedValueOnce(new ApiError(409, 'conflict', { error: { code: 'conflict' } }))

  const router = await mount()
  await vi.waitFor(() => expect(host.textContent).toContain('需要重新选源'))
  submit('从金刚功开始肉身成圣')
  await vi.waitFor(() => expect(names()).toEqual(['从金刚功开始肉身成圣']))

  find<HTMLButtonElement>('.search-result button').click()
  await vi.waitFor(() => expect(host.textContent).toContain('同源多址冲突'))
  expect(router.currentRoute.value.path).toBe('/')
})

it('NEW-18 cancels stale navigation after source filter round-trip (all -> B -> all) while reselect request is in flight', async () => {
  const orphanBook = {
    id: 'book-orphan',
    name: '从金刚功开始肉身成圣',
    author: '作者：不偷半日闲',
    book_type: 'online',
    status: 'unknown',
    total_chapters: 650,
    active_source_id: null,
    active_book_url: null,
    needs_source: true,
  } as Model<'Book'>
  vi.spyOn(api, 'books').mockResolvedValue({ items: [orphanBook], total: 1, page: 1, page_size: 20 })
  vi.spyOn(api, 'search').mockResolvedValue({
    keyword: '从金刚功开始肉身成圣',
    total: 2,
    failures: [],
    groups: [
      {
        source_id: 'src-a',
        source_name: '源A',
        items: [{
          source_id: 'src-a',
          book_url: 'https://a.fixture.invalid/426/',
          name: '从金刚功开始肉身成圣',
          author: '不偷半日闲',
        }],
      },
      {
        source_id: 'src-b',
        source_name: '源B',
        items: [{
          source_id: 'src-b',
          book_url: 'https://b.fixture.invalid/426/',
          name: '从金刚功开始肉身成圣',
          author: '不偷半日闲',
        }],
      },
    ],
  } as Model<'SearchResponse'>)
  vi.spyOn(api, 'mappings').mockResolvedValue([])
  const pendingMapping = deferred<Model<'BookSourceMapping'>>()
  vi.spyOn(api, 'addMapping').mockReturnValue(pendingMapping.promise)

  const router = await mount()
  await vi.waitFor(() => expect(host.textContent).toContain('需要重新选源'))
  submit('从金刚功开始肉身成圣')
  await vi.waitFor(() => expect(names()).toEqual(['从金刚功开始肉身成圣']))

  // Start reselect on A, filter to B, then restore to all (effective variant round-trips A -> B -> A).
  find<HTMLButtonElement>('.search-result button').click()
  await vi.waitFor(() => expect(api.addMapping).toHaveBeenCalledTimes(1))

  select('按来源筛选已返回结果', 'src-b')
  await nextTick()
  select('按来源筛选已返回结果', '')
  await nextTick()

  pendingMapping.resolve({
    id: 'm-a',
    book_id: 'book-orphan',
    source_id: 'src-a',
    book_url: 'https://a.fixture.invalid/426/',
    sync_status: 'pending',
  } as Model<'BookSourceMapping'>)
  await nextTick()
  await nextTick()

  expect(router.currentRoute.value.path).toBe('/')
})

it('NEW-19 protects addBook unknown ACK with mutationFence and reconciles via authoritative books/mappings lookup', async () => {
  const hiddenOrphan = {
    id: 'book-page-2',
    name: '从金刚功开始肉身成圣',
    author: '作者：不偷半日闲',
    book_type: 'online',
    status: 'unknown',
    total_chapters: 650,
    active_source_id: null,
    active_book_url: null,
    needs_source: true,
  } as Model<'Book'>
  vi.spyOn(api, 'books')
    .mockResolvedValueOnce({ items: [], total: 25, page: 1, page_size: 20 })
    .mockResolvedValueOnce({ items: [], total: 0, page: 1, page_size: 20 })
    .mockResolvedValueOnce({ items: [], total: 0, page: 1, page_size: 20 })
    .mockResolvedValueOnce({ items: [hiddenOrphan], total: 1, page: 1, page_size: 20 })
  vi.spyOn(api, 'mappings').mockResolvedValueOnce([{
    id: 'm-sudugu',
    book_id: 'book-page-2',
    source_id: 'src-sudugu',
    book_url: 'https://www.sudugu520.com/426/',
    sync_status: 'pending',
  } as Model<'BookSourceMapping'>])
  vi.spyOn(api, 'search').mockResolvedValue({
    keyword: '从金刚功开始肉身成圣',
    total: 1,
    failures: [],
    groups: [{
      source_id: 'src-sudugu',
      source_name: '速读谷',
      items: [{
        source_id: 'src-sudugu',
        book_url: 'https://www.sudugu520.com/426/',
        name: '从金刚功开始肉身成圣',
        author: '不偷半日闲',
      }],
    }],
  } as Model<'SearchResponse'>)
  const addBookSpy = vi.spyOn(api, 'addBook')
    .mockRejectedValueOnce(new ApiError(503, 'service_unavailable', { error: { code: 'service_unavailable' } }))

  const router = await mount()
  submit('从金刚功开始肉身成圣')
  await vi.waitFor(() => expect(names()).toEqual(['从金刚功开始肉身成圣']))

  // 1st click: 503 unknown ACK -> retained in fence.
  find<HTMLButtonElement>('.search-result button').click()
  await vi.waitFor(() => expect(host.textContent).toContain('尚未确认'))
  expect(addBookSpy).toHaveBeenCalledTimes(1)

  // 2nd click: authoritative books lookup still misses -> refuses blind POST retry.
  find<HTMLButtonElement>('.search-result button').click()
  await vi.waitFor(() => expect(find('.add-recovery button')).not.toBeNull())
  expect(api.books).toHaveBeenCalledTimes(3)
  expect(addBookSpy).toHaveBeenCalledTimes(1)
  expect(router.currentRoute.value.path).toBe('/')

  // 3rd click: authoritative books + mappings lookup confirms commit -> clears fence and navigates without re-POSTing.
  find<HTMLButtonElement>('.search-result button').click()
  await vi.waitFor(() => expect(router.currentRoute.value.path).toBe('/reader/book-page-2'))
  expect(addBookSpy).toHaveBeenCalledTimes(1)
})

it('NEW-20 shares in-memory mutationFence across components when sessionStorage quota fails', async () => {
  const orphanBook = {
    id: 'book-orphan',
    name: '从金刚功开始肉身成圣',
    author: '作者：不偷半日闲',
    book_type: 'online',
    status: 'unknown',
    total_chapters: 650,
    active_source_id: null,
    active_book_url: null,
    needs_source: true,
  } as Model<'Book'>
  vi.spyOn(api, 'books').mockResolvedValue({ items: [orphanBook], total: 1, page: 1, page_size: 20 })
  vi.spyOn(api, 'search').mockResolvedValue({
    keyword: '从金刚功开始肉身成圣',
    total: 1,
    failures: [],
    groups: [{
      source_id: 'src-sudugu',
      source_name: '速读谷',
      items: [{
        source_id: 'src-sudugu',
        book_url: 'https://www.sudugu520.com/426/',
        name: '从金刚功开始肉身成圣',
        author: '不偷半日闲',
      }],
    }],
  } as Model<'SearchResponse'>)
  vi.spyOn(api, 'mappings').mockResolvedValue([])
  vi.spyOn(api, 'addMapping').mockRejectedValueOnce(new ApiError(503, 'service_unavailable', { error: { code: 'service_unavailable' } }))
  vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new DOMException('QuotaExceededError', 'QuotaExceededError') })

  await mount()
  await vi.waitFor(() => expect(host.textContent).toContain('需要重新选源'))
  submit('从金刚功开始肉身成圣')
  await vi.waitFor(() => expect(names()).toEqual(['从金刚功开始肉身成圣']))

  find<HTMLButtonElement>('.search-result button').click()
  await vi.waitFor(() => expect(host.textContent).toContain('尚未确认'))

  // A separate fence instance (as created by SourceSwitcher.vue) MUST still observe the unconfirmed intent.
  const switcherFence = createMutationFence()
  const intent = switcherFence.get(switcherFence.key('alpha', 'book-orphan', 'source'))
  expect(intent).toMatchObject({ kind: 'mapping', source: 'src-sudugu', url: 'https://www.sudugu520.com/426/' })
})

const clickAdd = () => find<HTMLButtonElement>('.discovery-add').click()
const unlockButton = () => find<HTMLButtonElement>('.add-recovery button')
const target = b.items[0]!
const activeElsewhere = { ...shelfBook, active_source_id: 'a', active_book_url: a.items[1]!.book_url }
const targetMapping = { source_id: target.source_id, book_url: target.book_url } as Model<'BookSourceMapping'>

async function startUnknownAdd() {
  vi.spyOn(api, 'search').mockResolvedValue(response([group('b', ['关键词'])]))
  const add = vi.spyOn(api, 'addBook').mockRejectedValueOnce(new ApiError(503, 'service_unavailable', null))
    .mockResolvedValue(shelfBook)
  await mount()
  submit('关键词')
  await vi.waitFor(() => expect(names()).toEqual(['关键词']))
  clickAdd()
  await vi.waitFor(() => expect(host.textContent).toContain('尚未确认'))
  expect(unlockButton()).toBeNull()
  return add
}

it('NEW-25 checks a namesake on a different active source before acknowledging a backup mapping', async () => {
  const add = await startUnknownAdd()
  vi.mocked(api.books).mockResolvedValue({ items: [activeElsewhere], total: 1, page: 1, page_size: 20 })
  const mappings = vi.spyOn(api, 'mappings')
    .mockResolvedValueOnce([{ ...targetMapping, book_url: target.book_url + '/other' }])
    .mockResolvedValueOnce([{ ...targetMapping, book_url: ' ' + target.book_url + ' ' }])
  clickAdd()
  await vi.waitFor(() => expect(unlockButton()).not.toBeNull())
  expect(mappings).toHaveBeenCalledWith(shelfBook.id, expect.any(AbortSignal))
  expect(find('.added-read')).toBeNull()
  expect(host.textContent).not.toContain('已加入书架')
  clickAdd()
  await vi.waitFor(() => expect(find('.added-read')).not.toBeNull())
  expect(mappings).toHaveBeenCalledTimes(2)
  expect(add).toHaveBeenCalledTimes(1)
})

it.each(['关键词', ''])('NEW-26 verifies page two with query "%s" and skips mapping lookup for an exact active address', async query => {
  const add = await startUnknownAdd()
  const mappings = vi.spyOn(api, 'mappings')
  const exact = { ...shelfBook, name: query || '《关 键词》', active_source_id: 'b', active_book_url: target.book_url + ' ' }
  vi.mocked(api.books).mockImplementation(async (page, q) => q === query
    ? { items: page === 2 ? [exact] : [{ ...shelfBook, name: '关键词续集' }], page: page!, page_size: 20, total: 21 }
    : { items: [], total: 0, page: 1, page_size: 20 })
  clickAdd()
  await vi.waitFor(() => expect(find('.added-read')).not.toBeNull())
  expect(api.books).toHaveBeenCalledWith(2, query, expect.any(AbortSignal))
  expect(mappings).not.toHaveBeenCalled()
  expect(add).toHaveBeenCalledTimes(1)
})

it('NEW-26 bounds both scans, warns on a partial search and waits for a new click after manual unlock', async () => {
  const add = await startUnknownAdd()
  vi.mocked(api.books).mockClear().mockResolvedValue({ items: [], total: 10000, page_size: 20, page: 1 })
  clickAdd()
  await vi.waitFor(() => expect(unlockButton()).not.toBeNull())
  expect(host.textContent).toContain('仅核对了部分书架')
  expect(api.books).toHaveBeenCalledTimes(10)
  unlockButton().click()
  await nextTick()
  expect(add).toHaveBeenCalledTimes(1)
  expect(unlockButton()).toBeNull()
  clickAdd()
  await vi.waitFor(() => expect(add).toHaveBeenCalledTimes(2))
})

it.each(['mapping', 'switch'] as const)('NEW-26 checks an uncertain %s on a needs_source book before explicit unlock', async kind => {
  const book = { ...shelfBook, active_source_id: null, needs_source: true }
  vi.mocked(api.books).mockResolvedValue({ items: [book], total: 1, page: 1, page_size: 20 })
  vi.spyOn(api, 'search').mockResolvedValue(response([group('b', ['关键词'])]))
  vi.spyOn(api, 'book').mockResolvedValue(book)
  vi.spyOn(api, 'mappings').mockResolvedValue([])
  const addMapping = vi.spyOn(api, 'addMapping').mockResolvedValue(targetMapping)
  const fence = createMutationFence()
  const key = fence.key('alpha', book.id, 'source')
  const intent = { kind, source: 'b', url: target.book_url }
  fence.begin(key, intent)
  await mount()
  submit('关键词')
  await vi.waitFor(() => expect(names()).toEqual(['关键词']))
  clickAdd()
  await vi.waitFor(() => expect(unlockButton()).not.toBeNull())
  if (kind === 'switch') expect(api.book).toHaveBeenCalledWith(book.id, expect.any(AbortSignal))
  const newer = fence.begin(key, intent)
  unlockButton().click()
  expect(fence.get(key)).toEqual(newer)
  clickAdd()
  await vi.waitFor(() => expect(api.mappings).toHaveBeenCalledTimes(2))
  await vi.waitFor(() => expect(unlockButton()).not.toBeNull())
  unlockButton().click()
  await nextTick()
  expect(fence.get(key)).toBeUndefined()
  expect(addMapping).not.toHaveBeenCalled()
  clickAdd()
  await vi.waitFor(() => expect(addMapping).toHaveBeenCalledTimes(1))
})

it('NEW-27 aborts a timed-out add and keeps the fence through a failed read', async () => {
  vi.spyOn(api, 'search').mockResolvedValue(response([group('b', ['关键词'])]))
  const add = vi.spyOn(api, 'addBook').mockImplementation((_book, signal) => new Promise((_, reject) => {
    signal?.addEventListener('abort', () => reject(signal.reason), { once: true })
  }))
  await mount()
  submit('关键词')
  await vi.waitFor(() => expect(names()).toEqual(['关键词']))
  vi.useFakeTimers()
  try {
    clickAdd()
    await vi.advanceTimersByTimeAsync(15001)
    expect(add.mock.calls[0]?.[1]?.aborted).toBe(true)
    expect(host.textContent).toContain('尚未确认')
  } finally { vi.useRealTimers() }
  vi.mocked(api.books).mockRejectedValueOnce(new Error('read unavailable'))
  clickAdd()
  await vi.waitFor(() => expect(api.books).toHaveBeenCalledTimes(2))
  expect(unlockButton()).toBeNull()
  clickAdd()
  await vi.waitFor(() => expect(unlockButton()).not.toBeNull())
  expect(add).toHaveBeenCalledTimes(1)
})

it('NEW-26 keeps a restored add available for verification when the shelf now shows a namesake', async () => {
  const add = await startUnknownAdd()
  app!.unmount()
  vi.mocked(api.books).mockResolvedValue({ items: [activeElsewhere], total: 1, page: 1, page_size: 20 })
  vi.spyOn(api, 'mappings').mockResolvedValue([])
  await mount()
  submit('关键词')
  await vi.waitFor(() => expect(names()).toEqual(['关键词']))
  clickAdd()
  await vi.waitFor(() => expect(unlockButton()).not.toBeNull())
  expect(api.mappings).toHaveBeenCalledOnce()
  unlockButton().click()
  await nextTick()
  expect(add).toHaveBeenCalledOnce()
  clickAdd()
  await vi.waitFor(() => expect(add).toHaveBeenCalledTimes(2))
})
