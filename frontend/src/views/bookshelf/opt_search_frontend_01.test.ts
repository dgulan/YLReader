import { createApp, h, nextTick, type App, type VNode } from 'vue'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { api } from '@/api/reader'
import { setSession, type Model } from '@/api/client'
import BookshelfView from './BookshelfView.vue'
import { normalized, groupSearchResults, sortSearchResults, searchBookIdentity } from './searchResults'

vi.mock('element-plus', async () => {
  const { h, defineComponent } = await import('vue')
  return {
    ...Object.fromEntries(['ElEmpty','ElPagination','ElTabs','ElTabPane','ElSkeleton','ElForm','ElFormItem','ElSelect','ElOption','ElTag'].map(name => [
      name, (_: unknown, { slots }: { slots: { default?: () => VNode[] } }) => h('div', slots.default?.())
    ])),
    ElButton: (_: unknown, { attrs, slots }: { attrs: Record<string, unknown>; slots: { default?: () => VNode[] } }) => h('button', attrs, slots.default?.()),
    ElAlert: () => null,
    ElInput: defineComponent({ props: ['modelValue'], emits: ['update:modelValue'], setup(props, { attrs, emit }) {
      return () => h('input', { 'aria-label': attrs['aria-label'], value: props.modelValue, onInput: (e: Event) => emit('update:modelValue', (e.target as HTMLInputElement).value) })
    } }),
    ElDialog: () => null, ElMessageBox: { confirm: vi.fn() },
  }
})

type SearchBook = Model<'SearchBook'>
const book = (source_id: string, name: string, author: string | null, fields: Partial<SearchBook> = {}): SearchBook => ({
  source_id, book_url: 'https://fixture.invalid/' + source_id, name, author, ...fields,
})
const group = (b: SearchBook): Model<'SearchGroup'> => ({ source_id: b.source_id, source_name: '源 ' + b.source_id, items: [b] })
const response = (...items: SearchBook[]): Model<'SearchResponse'> => ({ keyword: '合成', groups: items.map(group), failures: [], total: items.length })
const sparse = book('a', '诡秘之主', '爱潜水的乌贼')
const rich = book('b', '诡秘之主', '爱潜水的乌贼', { cover_url: 'https://fixture.invalid/cover', latest_chapter: '合成最新章节', intro: '合成简介', word_count: 10 })
const wrapped = book('c', '《诡秘之主》', '作者：爱潜水的乌贼')

let app: App | undefined, host: HTMLDivElement
const login = (id?: string) => setSession(id ? { user: { id, username: id, role: 'user', created_at: '' } } : null)
beforeEach(() => {
  localStorage.clear(); login('alpha')
  host=document.createElement('div');document.body.append(host)
  vi.spyOn(api,'books').mockResolvedValue({items:[],total:0,page:1,page_size:20})
})
afterEach(() => {app?.unmount();app=undefined;host.remove();login();localStorage.clear();vi.restoreAllMocks()})
async function mount() {
  const router=createRouter({history:createMemoryHistory(),routes:[{path:'/',component:BookshelfView},{path:'/reader/:bookId',component:{render:()=>h('div')}}]})
  await router.push('/');app=createApp({render:()=>h(RouterView)}).use(router);app.mount(host);await nextTick()
}
const find=<T extends HTMLElement>(q:string)=>host.querySelector<T>(q)!
const cards=()=>[...host.querySelectorAll<HTMLElement>('.search-result')]
const picker=()=>find<HTMLSelectElement>('.variant-picker')
const current=(b:SearchBook)=>searchBookIdentity(b.source_id,b.book_url)
function submit(term='诡秘之主'){
  const input=find<HTMLInputElement>('input[aria-label="搜索书籍"]');input.value=term;input.dispatchEvent(new Event('input',{bubbles:true}))
  find<HTMLFormElement>('.discovery-search-row').dispatchEvent(new Event('submit',{bubbles:true,cancelable:true}))
}
function choose(el:HTMLSelectElement,value:string){el.value=value;el.dispatchEvent(new Event('change',{bubbles:true}))}
function deferred<T>(){let resolve!:(v:T)=>void;const promise=new Promise<T>(done=>{resolve=done});return {promise,resolve}}
function shelfEntry(name:string,author:string,fields:Partial<Model<'Book'>>={}):Model<'Book'> {
  return {id:'shelf-fixture',book_type:'online',name,author,status:'unknown',total_chapters:1,active_source_id:'other-source',active_book_url:'https://fixture.invalid/original',...fields} as Model<'Book'>
}

it('OPT red/green: dirty title and author formats merge one card while exact source URL and distinct authors stay distinct', () => {
  const third=book('d',' 《 《诡秘之主》 》 ','爱潜水的乌贼 著')
  const other=book('e','诡秘之主','另一作者')
  const malformed=book('f','《诡秘之主','爱潜水的乌贼')
  const groups=groupSearchResults([group(wrapped),group(sparse),group(third),group(wrapped),group(other),group(malformed)])
  expect(groups).toHaveLength(3)
  expect(groups[0]?.variants.map(v=>v.book)).toEqual([wrapped,sparse,third])
  expect(groups[1]?.variants[0]?.book).toBe(other)
  expect(groups[2]?.variants[0]?.book).toBe(malformed)
  expect(wrapped.name).toBe('《诡秘之主》');expect(wrapped.author).toBe('作者：爱潜水的乌贼')
  expect(normalized(' Ａ  B ')).toBe('a b')
  expect(normalized('《书名》')).toBe('《书名》')
})

it('OPT red/green: exact decorated title and author outrank contains/prefix and empty keyword keeps original tie order',()=>{
  const prefix=book('p','诡秘之主续集','甲')
  const exact=book('x','《诡秘之主》','作者：爱潜水的乌贼')
  const authorContains=book('q','合成乙','爱潜水的乌贼朋友')
  const rows=groupSearchResults([group(prefix),group(authorContains),group(exact)])
  expect(sortSearchResults(rows,'诡秘之主','relevance')[0]?.variants[0]?.book).toBe(exact)
  expect(sortSearchResults(rows,'爱潜水的乌贼','relevance')[0]?.variants[0]?.book).toBe(exact)
  expect(sortSearchResults(rows,'《诡秘之主》','relevance')[0]?.variants[0]?.book).toBe(exact)
  expect(sortSearchResults(rows,'作者：爱潜水的乌贼','relevance')[0]?.variants[0]?.book).toBe(exact)
  expect(sortSearchResults(rows,'  ','relevance')).toEqual(rows)
})

it('OPT red/green: complete metadata wins a real result card without altering raw fields or using a shelf cover proxy',async()=>{
  const RealURL = URL
  vi.stubGlobal('URL', class extends RealURL {
    static createObjectURL() { return 'blob:opt-search-cover' }
    static revokeObjectURL() {}
  })
  const coverFetch = vi.fn(async (_url: string, _init?: RequestInit) => new Response(new Blob(['img'], { type: 'image/png' }), { headers: { 'Content-Type': 'image/png' } }))
  vi.stubGlobal('fetch', coverFetch)
  const search = vi.spyOn(api,'search').mockResolvedValue(response(sparse,rich))
  try {
    await mount();submit()
    await vi.waitFor(()=>expect(cards()).toHaveLength(1))
    expect(picker().value).toBe(current(rich))
    expect(cards()[0]?.textContent).toContain('合成最新章节')
    expect(cards()[0]?.querySelector('.intro')?.textContent).toBe('合成简介')
    await vi.waitFor(()=>expect(cards()[0]?.querySelector('img')?.getAttribute('src')).toBe('blob:opt-search-cover'))
    expect(coverFetch.mock.calls[0]?.[0]).toBe('/api/v1/search/cover?source_id=b&url=https%3A%2F%2Ffixture.invalid%2Fcover&book_url=https%3A%2F%2Ffixture.invalid%2Fb')
    expect(search).toHaveBeenCalledTimes(1)
  } finally {
    vi.unstubAllGlobals()
  }
})

it('OPT red/green: shelf match normalizes cross-source metadata; same title other author is not falsely in shelf',async()=>{
  vi.mocked(api.books).mockResolvedValue({items:[shelfEntry('诡秘之主','爱潜水的乌贼')],total:1,page:1,page_size:20})
  const other=book('different','诡秘之主','另一作者')
  vi.spyOn(api,'search').mockResolvedValue(response(wrapped,other))
  const add=vi.spyOn(api,'addBook').mockResolvedValue(shelfEntry('合成','合成作者'))
  await mount();await vi.waitFor(()=>expect(host.querySelector('.book-card')).not.toBeNull())
  submit();await vi.waitFor(()=>expect(cards()).toHaveLength(2))
  const existing=cards().find(c=>c.querySelector('h3')?.textContent==='《诡秘之主》')!
  expect(existing.querySelector('button')?.textContent).toBe('已放入书架')
  expect(existing.querySelector('button')?.disabled).toBe(true)
  expect(cards().find(c=>c!==existing)?.querySelector('button')?.textContent).toBe('加入书架')
  existing.querySelector('button')?.click();expect(add).not.toHaveBeenCalled()
})

it('OPT streaming: manual choice survives better arrivals, authoritative result and filtering, with same-score stable order',async()=>{
  const done=deferred<Model<'SearchResponse'>>();let deliver!:(g:Model<'SearchGroup'>)=>void
  vi.spyOn(api,'search').mockImplementation((_term,_signal,cb)=>{deliver=cb!;return done.promise})
  const tie=book('tie','诡秘之主','爱潜水的乌贼')
  await mount();submit();deliver(group(sparse));deliver(group(tie));await nextTick()
  expect(picker().value).toBe(current(sparse))
  choose(picker(),current(tie));await nextTick();expect(picker().value).toBe(current(tie))
  deliver(group(rich));await nextTick()
  expect(picker().value).toBe(current(tie))
  expect(cards()[0]?.querySelector('.intro')).toBeNull()
  const select=find<HTMLSelectElement>('select[aria-label="按来源筛选已返回结果"]')
  choose(select,'b');await nextTick()
  expect(cards()[0]?.querySelector('small')?.textContent).toBe('源 b')
  choose(select,'');await nextTick();expect(picker().value).toBe(current(tie))
  done.resolve(response(rich,tie,sparse));await vi.waitFor(()=>expect(find<HTMLButtonElement>('.history-term').disabled).toBe(false))
  expect(picker().value).toBe(current(tie))
})
it('OPT streaming: new complete source becomes default only while user has not selected; session change clears old choice and late deliveries',async()=>{
  const held=deferred<Model<'SearchResponse'>>();let deliver!:(g:Model<'SearchGroup'>)=>void
  const request=vi.spyOn(api,'search').mockImplementationOnce((_term,_signal,cb)=>{deliver=cb!;return held.promise})
    .mockResolvedValueOnce(response(sparse,rich))
  await mount();submit();deliver(group(sparse));await nextTick()
  deliver(group(rich));await nextTick();expect(picker().value).toBe(current(rich))
  choose(picker(),current(sparse));await nextTick();expect(picker().value).toBe(current(sparse))
  const signal=request.mock.calls[0]?.[1]
  login('beta');await nextTick();expect(signal?.aborted).toBe(true);expect(cards()).toHaveLength(0)
  deliver(group(wrapped));held.resolve(response(wrapped));await nextTick();await nextTick();expect(cards()).toHaveLength(0)
  submit();await vi.waitFor(()=>expect(cards()).toHaveLength(1));expect(picker().value).toBe(current(rich))
})

it('OPT normalization boundaries preserve literal-only labels, malformed/adjacent books, empty name and original fields',async()=>{
  const {normalizedBookTitle,normalizedBookAuthor,bookGroupIdentity}=await import('./searchResults')
  expect(normalizedBookTitle('  《 《 合成书 》 》  ')).toBe('合成书')
  expect(normalizedBookTitle('《》')).toBe('《》')
  expect(normalizedBookTitle('《 》')).toBe('《 》')
  expect(normalizedBookTitle('《单侧')).toBe('《单侧')
  expect(normalizedBookTitle('单侧》')).toBe('单侧》')
  expect(normalizedBookTitle('《甲》《乙》')).toBe('《甲》《乙》')
  expect(normalizedBookTitle('  ')).toBe('')
  expect(normalizedBookAuthor(' 作者：甲 著 ')).toBe('甲')
  expect(normalizedBookAuthor(' 著：甲 ')).toBe('甲')
  expect(normalizedBookAuthor('作者')).toBe('作者')
  expect(normalizedBookAuthor('著')).toBe('著')
  expect(normalizedBookAuthor(null)).toBe('')
  expect(bookGroupIdentity('《合成书》','作者：甲')).toBe(bookGroupIdentity('合成书','甲 著'))
  expect(bookGroupIdentity('合成书','作者')).not.toBe(bookGroupIdentity('合成书',''))
  expect(bookGroupIdentity('合成书','著')).not.toBe(bookGroupIdentity('合成书',''))
  expect(bookGroupIdentity('《》','甲')).not.toBe(bookGroupIdentity('','甲'))
  expect(bookGroupIdentity('《甲','甲')).not.toBe(bookGroupIdentity('甲','甲'))
})

it('OPT metadata score rejects whitespace/nonpositive/nonfinite numbers, ties preserve arrival and no mutation',async()=>{
  const {pickPreferredVariant}=await import('./searchResults')
  const noScore=book('no','合成书','甲',{latest_chapter:'  ',cover_url:' ',intro:'\n',word_count:Number.NaN})
  const invalid=book('invalid','合成书','甲',{word_count:Number.POSITIVE_INFINITY})
  const zero=book('zero','合成书','甲',{word_count:0})
  const one=book('one','合成书','甲',{latest_chapter:' 合成章节 ',word_count:-2})
  const two=book('two','合成书','甲',{intro:' 合成简介 ',word_count:1})
  const equal=book('equal','合成书','甲',{cover_url:'https://fixture.invalid/cover',intro:'另一个合成简介'})
  const variants=groupSearchResults([noScore,invalid,zero,one,two,equal].map(group))[0]!.variants
  const order=variants.map(v=>v.key)
  expect(pickPreferredVariant(variants.slice(0,3))?.book).toBe(noScore)
  expect(pickPreferredVariant(variants)?.book).toBe(two)
  expect(pickPreferredVariant([variants[5]!,variants[4]!])?.book).toBe(equal)
  expect(pickPreferredVariant([])).toBeUndefined()
  expect(variants.map(v=>v.key)).toEqual(order)
  expect(one.latest_chapter).toBe(' 合成章节 ')
})

it('OPT shelf exact source/URL stays recognized even with different metadata, blank titles do not false-match',async()=>{
  const exact=book('same','改名','乙')
  const blank=book('blank','  ','甲')
  const shelf=shelfEntry('','甲',{active_source_id:exact.source_id,active_book_url:exact.book_url})
  vi.mocked(api.books).mockResolvedValue({items:[shelf],total:1,page:1,page_size:20})
  vi.spyOn(api,'search').mockResolvedValue(response(exact,blank))
  await mount();await vi.waitFor(()=>expect(host.querySelector('.book-card')).not.toBeNull())
  submit();await vi.waitFor(()=>expect(cards()).toHaveLength(2))
  expect(cards().find(c=>c.querySelector('h3')?.textContent==='改名')?.querySelector('button')?.textContent).toBe('已放入书架')
  expect(cards().find(c=>c.querySelector('h3')?.textContent?.trim()==='')?.querySelector('button')?.textContent).toBe('加入书架')
})

it('OPT shelf ownership: prior user normalized match does not leak into another account search',async()=>{
  vi.mocked(api.books).mockResolvedValueOnce({items:[shelfEntry('诡秘之主','爱潜水的乌贼')],total:1,page:1,page_size:20})
    .mockResolvedValue({items:[],total:0,page:1,page_size:20})
  vi.spyOn(api,'search').mockResolvedValue(response(wrapped))
  await mount();await vi.waitFor(()=>expect(host.querySelector('.book-card')).not.toBeNull())
  submit();await vi.waitFor(()=>expect(cards()[0]?.querySelector('button')?.textContent).toBe('已放入书架'))
  login('beta');await nextTick();expect(cards()).toHaveLength(0)
  await vi.waitFor(()=>expect(host.querySelector('.book-card')).toBeNull())
  submit();await vi.waitFor(()=>expect(cards()[0]?.querySelector('button')?.textContent).toBe('加入书架'))
  expect(cards()[0]?.querySelector('button')?.disabled).toBe(false)
})
