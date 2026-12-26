import { createApp, h, nextTick, type App, type VNode } from 'vue'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { api } from '@/api/reader'
import { setSession, type Model } from '@/api/client'
import BookshelfView from './BookshelfView.vue'

vi.mock('element-plus', async () => {
  const { h, defineComponent } = await import('vue')
  const names = ['ElEmpty','ElPagination','ElTabPane','ElSkeleton','ElForm','ElFormItem','ElSelect','ElOption','ElTag']
  return {
    ...Object.fromEntries(names.map(name => [name, (_: unknown, { slots }: { slots: { default?: () => VNode[] } }) => h('div', slots.default?.())])),
    ElTabs: defineComponent({props:['modelValue'],emits:['update:modelValue'],setup(props,{slots,emit}){return ()=>h('div',[h('button',{class:'fixture-search-tab',onClick:()=>emit('update:modelValue','search')},'发现新书'),...slots.default?.()??[]])}}),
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
beforeEach(()=>{ localStorage.clear(); owner('alpha'); host=document.createElement('div'); document.body.append(host); vi.spyOn(api,'books').mockResolvedValue({items:[],total:0,page:1,page_size:20}) })
afterEach(()=>{app?.unmount();app=undefined;host?.remove();owner();localStorage.clear();vi.restoreAllMocks()})
async function mount() {
  const router=createRouter({history:createMemoryHistory(),routes:[{path:'/',component:BookshelfView},{path:'/reader/:bookId',component:{render:()=>h('div')}}]})
  await router.push('/');app=createApp({render:()=>h(RouterView)}).use(router);app.mount(host);await nextTick();return router
}
const source=(id:string,group='甲',failure=0,other:Partial<Model<'Source'>>={}):Model<'Source'>=>({id,book_source_name:'源 '+id,book_source_group:group,book_source_url:'https://fixture.invalid/'+id,book_source_type:0,enabled:true,weight:1,version:1,created_at:'',updated_at:'',rules:{search:{searchUrl:'url',bookList:'list'}},failure_count:failure,...other})
const scopePage=(items:Model<'Source'>[],total=items.length,page=1):Model<'SourcePage'>=>({items,total,page,page_size:100})
const find=<T extends HTMLElement>(selector:string)=>host.querySelector<T>(selector)!
const scope=()=>find<HTMLSelectElement>('select[aria-label="搜书范围"]')
const refresh=()=>find<HTMLButtonElement>('.scope-refresh')
const switchAll=()=>find<HTMLButtonElement>('.scope-all')
function select(value:string){scope().value=value;scope().dispatchEvent(new Event('change',{bubbles:true}))}
function submit(term:string){const input=find<HTMLInputElement>('input[aria-label="搜索书籍"]');input.value=term;input.dispatchEvent(new Event('input',{bubbles:true}));find('.discovery-search-row').dispatchEvent(new Event('submit',{bubbles:true,cancelable:true}))}
function deferred<T>(){let resolve!:(v:T)=>void;const promise=new Promise<T>(r=>{resolve=r});return {promise,resolve}}
const rows=[source('a'),source('b','甲',4),source('c','乙'),source('d','乙',0,{enabled:false}),source('e','乙',0,{book_source_type:3})]
it('does not fetch on shelf mount; lazy loads two pages, limits 200 and exposes partial catalog',async()=>{
  const first=Array.from({length:100},(_,i)=>source('a'+i)),second=Array.from({length:100},(_,i)=>source('b'+i))
  const sources=vi.spyOn(api,'sources').mockResolvedValueOnce(scopePage(first,260)).mockResolvedValueOnce(scopePage(second,260,2))
  await mount();expect(sources).not.toHaveBeenCalled()
  find<HTMLButtonElement>('.fixture-search-tab').click()
  await vi.waitFor(()=>expect(scope()?.querySelectorAll('optgroup[label="指定单个书源"] option')).toHaveLength(200))
  expect(sources.mock.calls.map(([page,q,opt])=>[page,q,opt?.enabled])).toEqual([[1,'',true],[2,'',true]])
  expect(sources.mock.calls[0]?.[2]?.signal).toBe(sources.mock.calls[1]?.[2]?.signal)
  expect(host.textContent).toContain('前 200 个启用书源')
  expect(scope().value).toBe('all')
})
it('sends healthy, group and single IDs precisely; clear preserves scope and switch-all is local',async()=>{
  vi.spyOn(api,'sources').mockResolvedValue(scopePage(rows))
  const search=vi.spyOn(api,'search').mockResolvedValue(response([a]))
  await mount();refresh().click();await vi.waitFor(()=>expect(scope()?.querySelector('option[value="healthy"]')).not.toBeNull())
  const run=async(value:string,expected:string[])=>{select(value);await nextTick();submit('关键词');await vi.waitFor(()=>expect(scope().disabled).toBe(false));expect(search.mock.lastCall?.[4]).toEqual(expected);expect(host.querySelector('.active-search-scope')?.textContent).toContain('搜索范围')}
  await run('healthy',['a','c'])
  const clear=[...host.querySelectorAll<HTMLButtonElement>('.discovery-search-row button')].find(x=>x.textContent==='清空')!
  clear.click();await nextTick();expect(scope().value).toBe('healthy');expect(host.querySelector('.active-search-scope')).toBeNull()
  const groupOption=[...scope().querySelectorAll('optgroup[label="按书源分组"] option')].find(x=>x.textContent?.includes('甲')) as HTMLOptionElement
  await run(groupOption.value,['a','b']);await run('source:b',['b'])
  const calls=search.mock.calls.length;switchAll().click();await nextTick();expect(scope().value).toBe('all');expect(search).toHaveBeenCalledTimes(calls)
  submit('关键词');await vi.waitFor(()=>expect(search.mock.calls.length).toBe(calls+1));expect(search.mock.lastCall).toHaveLength(4)
})
it('keeps all-source search available when source catalog request fails',async()=>{
  vi.spyOn(api,'sources').mockRejectedValue(new Error('fixture-private-internal'))
  const search=vi.spyOn(api,'search').mockResolvedValue(response([a]))
  await mount();refresh().click();await vi.waitFor(()=>expect(host.textContent).toContain('书源范围加载失败'))
  expect(host.textContent).not.toContain('fixture-private-internal');submit('关键词');await vi.waitFor(()=>expect(search).toHaveBeenCalledTimes(1));expect(search.mock.lastCall).toHaveLength(4)
})
it('aborts old scope loads on owner change and logout, ignores late response, clears scoped selection',async()=>{
  const old=deferred<Model<'SourcePage'>>(),pending=deferred<Model<'SourcePage'>>()
  const sources=vi.spyOn(api,'sources').mockReturnValueOnce(old.promise).mockResolvedValueOnce(scopePage(rows)).mockReturnValueOnce(pending.promise)
  await mount();refresh().click();expect(sources).toHaveBeenCalledTimes(1);const signal=sources.mock.calls[0]?.[2]?.signal
  owner('beta');await nextTick();expect(signal?.aborted).toBe(true);expect(scope().value).toBe('all')
  old.resolve(scopePage([source('private-alpha','私有分组')],9));await nextTick();await nextTick();expect(host.textContent).not.toContain('private-alpha');expect(sources).toHaveBeenCalledTimes(1)
  refresh().click();await vi.waitFor(()=>expect(scope().querySelector('option[value="source:b"]')).not.toBeNull())
  select('source:b');await nextTick();refresh().click();const signal2=sources.mock.calls[2]?.[2]?.signal
  owner();await nextTick();expect(signal2?.aborted).toBe(true);expect(host.textContent).not.toContain('源 b')
  pending.resolve(scopePage([source('private-beta')]));await nextTick();expect(host.textContent).not.toContain('private-beta')
  owner('gamma');await nextTick();expect(scope().value).toBe('all')
})
it('aborts scope loading on pagehide and unmount, and disables controls while search runs',async()=>{
  const held=deferred<Model<'SourcePage'>>(),run=deferred<Model<'SearchResponse'>>(),another=deferred<Model<'SourcePage'>>()
  const sources=vi.spyOn(api,'sources').mockReturnValueOnce(held.promise).mockResolvedValueOnce(scopePage(rows)).mockReturnValueOnce(another.promise)
  vi.spyOn(api,'search').mockReturnValue(run.promise)
  await mount();refresh().click();window.dispatchEvent(new PageTransitionEvent('pagehide',{persisted:true}))
  expect(sources.mock.calls[0]?.[2]?.signal?.aborted).toBe(true)
  held.resolve(scopePage([source('old')]));await nextTick();window.dispatchEvent(new PageTransitionEvent('pageshow',{persisted:true}))
  refresh().click();await vi.waitFor(()=>expect(scope().querySelector('option[value="source:b"]')).not.toBeNull())
  select('source:b');await nextTick();submit('关键词');await nextTick();expect(scope().disabled).toBe(true);expect(refresh().disabled).toBe(true)
  run.resolve(response([a]));await vi.waitFor(()=>expect(refresh().disabled).toBe(false))
  refresh().click();app!.unmount();app=undefined;expect(sources.mock.calls[2]?.[2]?.signal?.aborted).toBe(true);another.resolve(scopePage(rows))
})
it('refresh removes stale explicit scope without sending an empty or unintended search',async()=>{
  const sources=vi.spyOn(api,'sources').mockResolvedValueOnce(scopePage(rows)).mockResolvedValueOnce(scopePage([source('z','新组')]))
  const search=vi.spyOn(api,'search').mockResolvedValue(response([a]))
  await mount();refresh().click();await vi.waitFor(()=>expect(scope()?.querySelector('option[value="source:b"]')).not.toBeNull())
  select('source:b');await nextTick();refresh().click();await vi.waitFor(()=>expect(scope().querySelector('option[value="source:z"]')).not.toBeNull())
  expect(scope().value).toBe('all');expect(host.textContent).toContain('原搜索范围已失效');expect(search).not.toHaveBeenCalled();expect(sources).toHaveBeenCalledTimes(2)
})
it('does not send a stale scope while refreshing; healthy option disappears when all sources are healthy',async()=>{
  const fresh=deferred<Model<'SourcePage'>>()
  vi.spyOn(api,'sources').mockResolvedValueOnce(scopePage(rows)).mockReturnValueOnce(fresh.promise)
  const search=vi.spyOn(api,'search').mockResolvedValue(response([a]))
  await mount();refresh().click();await vi.waitFor(()=>expect(scope()?.querySelector('option[value="healthy"]')).not.toBeNull())
  select('healthy');await nextTick();refresh().click();submit('关键词');await nextTick()
  expect(search).not.toHaveBeenCalled();expect(host.textContent).toContain('请先加载有效书源范围')
  fresh.resolve(scopePage([source('a'),source('b')]))
  await vi.waitFor(()=>expect(refresh().disabled).toBe(false))
  expect(scope().querySelector('option[value="healthy"]')).toBeNull();expect(scope().value).toBe('all')
  expect(host.textContent).toContain('原搜索范围已失效');expect(search).not.toHaveBeenCalled()
})
it('ignores page two after account changes and never displays partial old catalog',async()=>{
  const second=deferred<Model<'SourcePage'>>()
  const sources=vi.spyOn(api,'sources').mockResolvedValueOnce(scopePage([source('alpha-only')],2)).mockReturnValueOnce(second.promise)
  await mount();refresh().click();await vi.waitFor(()=>expect(sources).toHaveBeenCalledTimes(2))
  const signal=sources.mock.calls[1]?.[2]?.signal;owner('beta');await nextTick()
  expect(signal?.aborted).toBe(true);second.resolve(scopePage([source('alpha-late')],2,2));await nextTick();await nextTick()
  expect(host.textContent).not.toContain('alpha-only');expect(host.textContent).not.toContain('alpha-late');expect(scope().value).toBe('all')
})

it('UXS-1/2 keeps a compact heading and native collapsed scope with live selection and failure summary', async()=>{
  const sources=vi.spyOn(api,'sources').mockResolvedValue(scopePage(rows))
  await mount()
  expect(host.querySelector('h1')?.textContent).toBe('我的书房')
  expect(host.textContent).not.toContain('把想读的故事放在这里')
  const panel=find<HTMLDetailsElement>('details.search-scope-panel')
  expect(panel.open).toBe(false)
  expect(panel.querySelector('summary')?.textContent).toContain('全部启用书源')
  expect(panel.contains(scope())).toBe(true)
  panel.open=true
  refresh().click()
  await vi.waitFor(()=>expect(scope().querySelector('option[value="source:b"]')).not.toBeNull())
  select('source:b'); await nextTick()
  expect(panel.querySelector('summary')?.textContent).toContain('源 b')
  switchAll().click(); await nextTick()
  expect(panel.querySelector('summary')?.textContent).toContain('全部启用书源')
  sources.mockRejectedValueOnce(new Error('synthetic failed load'))
  refresh().click()
  await vi.waitFor(()=>expect(panel.querySelector('summary')?.textContent).toContain('加载失败'))
  owner('beta'); await nextTick()
  expect(panel.querySelector('summary')?.textContent).not.toContain('加载失败')
})
