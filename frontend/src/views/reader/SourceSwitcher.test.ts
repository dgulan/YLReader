import { createApp, h, nextTick, ref, type App } from 'vue'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { api } from '@/api/reader'
import { setSession, type Model } from '@/api/client'
import SourceSwitcher from './SourceSwitcher.vue'
import { createMutationFence } from './mutationFence'
let app: App, host: HTMLDivElement
const book = ref('first'), child = ref<InstanceType<typeof SourceSwitcher>>()
if (!HTMLDialogElement.prototype.showModal) Object.defineProperty(HTMLDialogElement.prototype, 'showModal', { configurable: true, writable: true, value() {} })
if (!HTMLDialogElement.prototype.close) Object.defineProperty(HTMLDialogElement.prototype, 'close', { configurable: true, writable: true, value() {} })
function held<T>() { let resolve!: (value: T) => void; const promise = new Promise<T>(done => { resolve = done }); return { promise, resolve } }
beforeEach(() => {
  for(const k of Object.keys(sessionStorage))if(k.startsWith("ylreader:unconfirmed-reader:"))sessionStorage.removeItem(k)
  book.value = 'first'
  setSession({ access_token: 'a', refresh_token: 'r', token_type: 'Bearer', expires_in: 900, user: { id: 'a', username: 'a', role: 'user', token_version: 1, created_at: '' } })
  vi.spyOn(HTMLDialogElement.prototype, 'showModal').mockImplementation(function (this: HTMLDialogElement) { this.open = true })
  vi.spyOn(HTMLDialogElement.prototype, 'close').mockImplementation(function (this: HTMLDialogElement) { this.open = false })
  host = document.createElement('div'); document.body.append(host)
  app = createApp({ render: () => h(SourceSwitcher, { bookId: book.value, ref: child }) }); app.mount(host)
})
afterEach(() => { app?.unmount(); host?.remove(); setSession(null); vi.restoreAllMocks() })
it('aborts on book change and ignores the old mappings response', async () => {
  const pending = held<Model<'BookSourceMapping'>[]>()
  const mappings = vi.spyOn(api, 'mappings').mockReturnValue(pending.promise)
  vi.spyOn(api, 'progress').mockResolvedValue({ version: 1 } as Model<'Progress'>)
  const open = child.value!.open(); book.value = 'second'; await nextTick()
  expect(mappings.mock.calls[0]![1]!.aborted).toBe(true)
  pending.resolve([{ source_id: 'old', source_name: 'OLD SOURCE', book_url: 'old' } as Model<'BookSourceMapping'>]); await open
  expect(host.textContent).not.toContain('OLD SOURCE'); expect(host.querySelector('dialog')!.open).toBe(false)
})
it('cannot commit a previous book after its progress read finishes late', async () => {
  vi.spyOn(api, 'mappings').mockResolvedValue([{ source_id: 'source', source_name: 'available', book_url: 'url' } as Model<'BookSourceMapping'>])
  const progress = vi.spyOn(api, 'progress').mockResolvedValue({ version: 1 } as Model<'Progress'>)
  vi.spyOn(api, 'chapters').mockResolvedValue({} as Model<'ChapterList'>)
  const switchSource = vi.spyOn(api, 'switchSource').mockResolvedValue({ source_id: 'source', chapter_index: 0, confidence: 1 } as Model<'SwitchSourceResult'>)
  await child.value!.open(); await nextTick()
  host.querySelector<HTMLElement>('[data-row="0"]')!.click()
  await nextTick()
  const button = (label: string) => [...host.querySelectorAll('button')].find(b => b.textContent?.includes(label))!
  await vi.waitFor(() => expect(button('确认切换')).toBeDefined())
  const pending = held<Model<'Progress'>>(); progress.mockReturnValueOnce(pending.promise)
  button('确认切换').click(); await nextTick(); book.value = 'second'; await nextTick()
  pending.resolve({ version: 1 } as Model<'Progress'>); await nextTick(); await nextTick()
  expect(switchSource).toHaveBeenCalledTimes(1); expect(switchSource.mock.calls[0]![1].dry_run).toBe(true)
})

it('does not reuse the opened account after session loss', async () => {
  vi.spyOn(api, 'mappings').mockResolvedValue([])
  const progress = vi.spyOn(api, 'progress').mockResolvedValue({ version: 1 } as Model<'Progress'>)
  await child.value!.open(); setSession(null)
  await child.value!.open()
  expect(progress).toHaveBeenCalledTimes(1)
  expect(host.querySelector('dialog')!.open).toBe(false)
})

it('discovers standby sources via search refresh and binds mapping before preview', async () => {
  app.unmount()
  app = createApp({ render: () => h(SourceSwitcher, { bookId: book.value, bookName: '测试小说', ref: child }) })
  app.mount(host)

  vi.spyOn(api, 'mappings').mockResolvedValue([])
  vi.spyOn(api, 'progress').mockResolvedValue({ version: 1 } as Model<'Progress'>)
  vi.spyOn(api, 'search').mockResolvedValue({
    keyword: '测试小说',
    total: 1,
    failures: [],
    groups: [{
      source_id: 'src-new',
      source_name: '发现源A',
      elapsed_ms: 120,
      items: [{ source_id: 'src-new', book_url: 'https://a.example/1', name: '测试小说', latest_chapter: '第10章' }],
    }],
  } as Model<'SearchResponse'>)
  const addMapping = vi.spyOn(api, 'addMapping').mockResolvedValue({
    id: 'm1', source_id: 'src-new', source_name: '发现源A', book_url: 'https://a.example/1', sync_status: 'pending',
  } as Model<'BookSourceMapping'>)
  vi.spyOn(api, 'chapters').mockResolvedValue({} as Model<'ChapterList'>)
  vi.spyOn(api, 'switchSource').mockResolvedValue({ source_id: 'src-new', chapter_index: 2, confidence: 0.9 } as Model<'SwitchSourceResult'>)

  await child.value!.open(); await nextTick()
  const button = (label: string) => [...host.querySelectorAll('button')].find(b => b.textContent?.includes(label))!
  button('刷新书源').click()
  await vi.waitFor(() => expect(host.textContent).toContain('发现源A'))
  host.querySelector<HTMLElement>('[data-row="0"]')!.click()
  await nextTick()
  await vi.waitFor(() => expect(addMapping).toHaveBeenCalledWith('first', { source_id: 'src-new', book_url: 'https://a.example/1' }, expect.any(AbortSignal)))
})

it('shows the current source name and configured host without the candidate book URL', async () => {
  app.unmount()
  app = createApp({ render: () => h(SourceSwitcher, { bookId: book.value, activeSource: 'active', ref: child }) })
  app.mount(host)
  vi.spyOn(api, 'mappings').mockResolvedValue([
    { source_id: 'active', source_name: '正在使用的源', book_url: 'https://active.example/book/1', total_chapters: 10 },
    { source_id: 'backup', source_name: '备用源', source_host: 'root.example', book_url: 'https://cdn.example/private/path', latest_chapter_title: '尾声', total_chapters: 12 },
  ] as Model<'BookSourceMapping'>[])
  vi.spyOn(api, 'progress').mockResolvedValue({ version: 1 } as Model<'Progress'>)
  await child.value!.open()
  await nextTick()
  expect(host.textContent).toContain('当前源：正在使用的源')
  const rows = host.querySelectorAll('button[data-row]')
  expect(rows[0]?.querySelector('.source-primary')?.textContent).toContain('当前源✓')
  expect(rows[0]?.querySelector('.source-secondary')?.textContent).toContain('落后 2 章')
  expect(rows[1]?.querySelector('.source-name')?.textContent).toBe('备用源')
  expect(rows[1]?.querySelector('.source-host')?.textContent).toBe('root.example')
  expect(rows[1]?.querySelector('.source-badge')?.textContent).toBe('最新')
  expect(rows[1]?.querySelector('.source-secondary .source-chapter')?.textContent).toBe('尾声')
  expect(host.textContent).not.toContain('private/path')
  expect(host.textContent).not.toContain('cdn.example')
})

it('renders partial groups, sorts by latency and latest chapter, and cancels on stop or source selection', async () => {
  app.unmount()
  app = createApp({ render: () => h(SourceSwitcher, { bookId: book.value, bookName: '测试小说', ref: child }) })
  app.mount(host)
  vi.spyOn(api, 'mappings').mockResolvedValue([])
  vi.spyOn(api, 'progress').mockResolvedValue({ version: 1 } as Model<'Progress'>)
  const searches = [held<Model<'SearchResponse'>>(), held<Model<'SearchResponse'>>()]
  const search = vi.spyOn(api, 'search').mockReturnValueOnce(searches[0]!.promise).mockReturnValueOnce(searches[1]!.promise)
  const addMapping = vi.spyOn(api, 'addMapping').mockResolvedValue({ source_id: 'fast' } as Model<'BookSourceMapping'>)
  vi.spyOn(api, 'chapters').mockResolvedValue({} as Model<'ChapterList'>)
  vi.spyOn(api, 'switchSource').mockResolvedValue({ source_id: 'fast', chapter_index: 0, confidence: 1 } as Model<'SwitchSourceResult'>)

  const slow = { source_id: 'slow', source_name: '慢源', source_host: 'slow.example', elapsed_ms: 4200,
    items: [{ source_id: 'slow', name: '测试小说', book_url: 'https://slow.example/book', latest_chapter: '第150章 新进展' }] }
  const fast = { source_id: 'fast', source_name: '快源', source_host: 'fast.example', elapsed_ms: 659,
    items: [{ source_id: 'fast', name: '测试小说', book_url: 'https://fast.example/book', toc_url: 'https://fast.example/toc', latest_chapter: '第120章 很长的章节标题' }] }
  const button = (label: string) => [...host.querySelectorAll('button')].find(node => node.textContent?.trim() === label)!
  const results = () => [...host.querySelectorAll('.source-name')].map(node => node.textContent)
  await child.value!.open()
  button('刷新书源').click()
  const [, firstSignal, firstGroup, probe] = search.mock.calls[0]!
  firstGroup!(slow)
  probe!(2)
  await nextTick()
  expect(results()).toEqual(['慢源'])
  expect(host.querySelector('.probe-count')?.textContent).toBe('已探 2 源')
  expect(host.querySelector('.scan-footer')).not.toBeNull()
  firstGroup!(fast)
  await nextTick()
  expect(host.querySelector('.source-latency.fast')?.textContent).toBe('659ms')
  expect(host.querySelector('.source-latency.slow')?.textContent).toBe('4200ms')
  expect(host.querySelector('.source-counts')?.textContent).toBe('快 1 · 慢 1 · 共 2 源')
  button('最快').click()
  await nextTick()
  expect(results()).toEqual(['快源', '慢源'])
  button('最新').click()
  await nextTick()
  expect(results()).toEqual(['慢源', '快源'])
  button('停止').click()
  await nextTick()
  expect(firstSignal?.aborted).toBe(true)
  expect(host.querySelector('.scan-footer')).toBeNull()
  expect(results()).toEqual(['慢源', '快源'])

  button('刷新书源').click()
  const [, secondSignal, secondGroup] = search.mock.calls[1]!
  firstGroup!(slow)
  secondGroup!(fast)
  await nextTick()
  expect(results()).toEqual(['快源'])
  host.querySelector<HTMLButtonElement>('button[data-row]')!.click()
  expect(secondSignal?.aborted).toBe(true)
  await vi.waitFor(() => expect(button('确认切换并清除单章覆盖')).toBeDefined())
  expect(addMapping).toHaveBeenCalledWith('first', { source_id: 'fast', book_url: 'https://fast.example/book', toc_url: 'https://fast.example/toc' }, expect.any(AbortSignal))
  for (const pending of searches) pending.resolve({ keyword: '测试小说', total: 0, groups: [], failures: [] })
})

it('P2-9 closes and aborts stalled read-only source loading',async()=>{
 const pending=held<Model<'BookSourceMapping'>[]>()
 const mappings=vi.spyOn(api,'mappings').mockReturnValue(pending.promise)
 vi.spyOn(api,'progress').mockResolvedValue({version:1} as Model<'Progress'>)
 const opened=child.value!.open()
 try {await nextTick();const closeBtn=[...host.querySelectorAll('button')].find(b=>b.textContent?.trim()==='关闭')!
 expect(closeBtn.disabled).toBe(false);closeBtn.click();expect(mappings.mock.calls[0]![1]!.aborted).toBe(true);expect(host.querySelector('dialog')!.open).toBe(false)}
 finally{pending.resolve([]);await opened}
})

it('R2-FE06 releases preview on stalled directory fetch', async () => {
  vi.spyOn(api,'mappings').mockResolvedValue([{source_id:'source',source_name:'available',book_url:'url'} as Model<'BookSourceMapping'>])
  vi.spyOn(api,'progress').mockResolvedValue({version:1} as Model<'Progress'>)
  const request = vi.spyOn(api,'chapters').mockReturnValue(new Promise(() => {}))
  await child.value!.open()
  await nextTick()
  vi.useFakeTimers()
  try {
    host.querySelector<HTMLElement>('[data-row="0"]')!.click()
    await vi.advanceTimersByTimeAsync(15001)
    expect(request.mock.calls[0]![3]?.aborted).toBe(true)
    expect(host.querySelector<HTMLButtonElement>('button[autofocus]')!.disabled).toBe(false)
    expect(host.textContent).toContain('超时')
  } finally { vi.useRealTimers() }
})

it('R1-FE FE06 uncertain mapping addition is not repeated before recheck',async()=>{
 app.unmount();app=createApp({render:()=>h(SourceSwitcher,{bookId:book.value,bookName:'测试小说',ref:child})});app.mount(host)
 vi.spyOn(api,'mappings').mockResolvedValue([]);vi.spyOn(api,'progress').mockResolvedValue({version:1} as Model<'Progress'>)
 vi.spyOn(api,'search').mockResolvedValue({keyword:'测试小说',total:1,failures:[],groups:[{source_id:'src-new',source_name:'发现源A',items:[{source_id:'src-new',book_url:'https://fixture.invalid/1',name:'测试小说'}]}]})
 const post=vi.spyOn(api,'addMapping').mockReturnValue(new Promise(()=>{}))
 await child.value!.open();await nextTick();[...host.querySelectorAll('button')].find(b=>b.textContent?.includes('刷新书源'))!.click();await vi.waitFor(()=>expect(host.textContent).toContain('发现源A'))
 vi.useFakeTimers()
 try{const row=()=>host.querySelector<HTMLElement>('[data-row="0"]')!;row().click();await vi.advanceTimersByTimeAsync(15001);expect(host.textContent).toContain('未确认');row().click();await nextTick();console.log({postCalls:post.mock.calls.length});expect(post).toHaveBeenCalledTimes(1)
  host.querySelector<HTMLButtonElement>('button[autofocus]')!.click();await child.value!.open();await nextTick()
  expect(host.textContent).toContain('未确认');expect(post).toHaveBeenCalledTimes(1)
  host.querySelector<HTMLButtonElement>('button[autofocus]')!.click()
  vi.mocked(api.mappings).mockResolvedValue([{source_id:'src-new',source_name:'发现源A',book_url:'https://fixture.invalid/1'} as Model<'BookSourceMapping'>])
  await child.value!.open();await nextTick();expect(host.textContent).not.toContain('未确认');expect(post).toHaveBeenCalledTimes(1)}
 finally{vi.useRealTimers()}
})
it('R1-FE FE06 uncertain switch may not be repeated by previewing again',async()=>{
 vi.spyOn(api,'mappings').mockResolvedValue([{source_id:'source',source_name:'available',book_url:'https://fixture.invalid/1'} as Model<'BookSourceMapping'>]);vi.spyOn(api,'progress').mockResolvedValue({version:1} as Model<'Progress'>);vi.spyOn(api,'chapters').mockResolvedValue({} as Model<'ChapterList'>)
 const sw=vi.spyOn(api,'switchSource').mockImplementation(async(_id,data)=>data.dry_run?({source_id:'source',chapter_index:0,confidence:1} as Model<'SwitchSourceResult'>):new Promise(()=>{}))
 await child.value!.open();await nextTick();const row=()=>host.querySelector<HTMLElement>('[data-row="0"]')!;const btn=()=>[...host.querySelectorAll('button')].find(b=>b.textContent?.includes('确认切换'))
 row().click();await vi.waitFor(()=>expect(btn()).toBeDefined());vi.useFakeTimers()
 try{btn()!.click();await vi.advanceTimersByTimeAsync(15001);expect(host.textContent).toContain('未确认');row().click();await vi.advanceTimersByTimeAsync(0);await nextTick();btn()?.click();await vi.advanceTimersByTimeAsync(0);console.log({commits:sw.mock.calls.filter(c=>!c[1].dry_run).length});expect(sw.mock.calls.filter(c=>!c[1].dry_run)).toHaveLength(1)
  host.querySelector<HTMLButtonElement>('button[autofocus]')!.click()
  const actual=vi.spyOn(api,'book').mockResolvedValue({active_source_id:'old',active_book_url:'https://fixture.invalid/old'} as Model<'Book'>)
  await child.value!.open();await nextTick();expect(host.textContent).toContain('未确认');expect(row().getAttribute('disabled')).not.toBeNull()
  host.querySelector<HTMLButtonElement>('button[autofocus]')!.click();actual.mockResolvedValue({active_source_id:'source',active_book_url:'https://fixture.invalid/1'} as Model<'Book'>)
  await child.value!.open();await nextTick();expect(host.querySelector('dialog')!.open).toBe(false);expect(sw.mock.calls.filter(c=>!c[1].dry_run)).toHaveLength(1)}
 finally{vi.useRealTimers()}
})

it('R2-R1-02 trial-specific error does not release unknown mapping mutation',async()=>{
 const {ApiError}=await import('@/api/client')
 app.unmount();app=createApp({render:()=>h(SourceSwitcher,{bookId:book.value,bookName:'测试小说',ref:child})});app.mount(host)
 vi.spyOn(api,'mappings').mockResolvedValue([]);vi.spyOn(api,'progress').mockResolvedValue({version:1} as Model<'Progress'>)
 vi.spyOn(api,'search').mockResolvedValue({keyword:'测试小说',total:1,failures:[],groups:[{source_id:'src-new',source_name:'发现源A',items:[{source_id:'src-new',book_url:'https://fixture.invalid/1',name:'测试小说'}]}]})
 const post=vi.spyOn(api,'addMapping').mockRejectedValue(new ApiError(502,'source_request_failed',{error:{code:'source_request_failed'}}))
 await child.value!.open();await nextTick();[...host.querySelectorAll('button')].find(b=>b.textContent?.includes('刷新书源'))!.click();await vi.waitFor(()=>expect(host.textContent).toContain('发现源A'))
 const row=()=>host.querySelector<HTMLElement>('[data-row="0"]')!;row().click();await vi.waitFor(()=>expect(host.textContent).toContain('未确认'));row().click()
 expect(post).toHaveBeenCalledTimes(1)
})
it('R2-R1-02 trial-specific error does not release unknown formal source switch',async()=>{
 const {ApiError}=await import('@/api/client')
 vi.spyOn(api,'mappings').mockResolvedValue([{source_id:'source',source_name:'available',book_url:'https://fixture.invalid/1'} as Model<'BookSourceMapping'>]);vi.spyOn(api,'progress').mockResolvedValue({version:1} as Model<'Progress'>);vi.spyOn(api,'chapters').mockResolvedValue({} as Model<'ChapterList'>)
 const sw=vi.spyOn(api,'switchSource').mockImplementation(async(_id,data)=>data.dry_run?({source_id:'source',chapter_index:0,confidence:1} as Model<'SwitchSourceResult'>):Promise.reject(new ApiError(504,'source_timeout',{error:{code:'source_timeout'}})))
 await child.value!.open();await nextTick();const row=()=>host.querySelector<HTMLElement>('[data-row="0"]')!;const btn=()=>[...host.querySelectorAll('button')].find(b=>b.textContent?.includes('确认切换'))
 row().click();await vi.waitFor(()=>expect(btn()).toBeDefined());btn()!.click();await vi.waitFor(()=>expect(host.textContent).toContain('未确认'));row().click();await nextTick();btn()?.click()
 expect(sw.mock.calls.filter(c=>!c[1].dry_run)).toHaveLength(1)
})

it('matches re-imported sources when author prefix/suffix or title brackets differ while rejecting distinct authors', async () => {
  app.unmount()
  app = createApp({
    render: () => h(SourceSwitcher, {
      bookId: book.value,
      activeSource: null,
      activeBookUrl: null,
      bookName: '从金刚功开始肉身成圣',
      bookAuthor: '作者：不偷半日闲',
      ref: child,
    }),
  })
  app.mount(host)

  vi.spyOn(api, 'mappings').mockResolvedValue([])
  vi.spyOn(api, 'progress').mockResolvedValue({ version: 502 } as Model<'Progress'>)
  vi.spyOn(api, 'search').mockResolvedValue({
    keyword: '从金刚功开始肉身成圣',
    total: 3,
    failures: [],
    groups: [
      {
        source_id: 'src-sudugu',
        source_name: '速读谷',
        source_host: 'www.sudugu520.com',
        elapsed_ms: 215,
        items: [{
          source_id: 'src-sudugu',
          book_url: 'https://www.sudugu520.com/426/',
          toc_url: 'https://www.sudugu520.com/426/',
          name: '从金刚功开始肉身成圣',
          author: '不偷半日闲',
          latest_chapter: '第651章 现身',
        }],
      },
      {
        source_id: 'src-alt',
        source_name: '备选源',
        source_host: 'alt.fixture.invalid',
        elapsed_ms: 300,
        items: [{
          source_id: 'src-alt',
          book_url: 'https://alt.fixture.invalid/book/1',
          name: '《从金刚功开始肉身成圣》',
          author: '不偷半日闲（著）',
        }],
      },
      {
        source_id: 'src-wrong-author',
        source_name: '同名异作者源',
        source_host: 'wrong.fixture.invalid',
        elapsed_ms: 100,
        items: [{
          source_id: 'src-wrong-author',
          book_url: 'https://wrong.fixture.invalid/book/1',
          name: '从金刚功开始肉身成圣',
          author: '另一作者',
        }],
      },
    ],
  } as Model<'SearchResponse'>)

  await child.value!.open()
  await nextTick()
  ;[...host.querySelectorAll('button')].find(b => b.textContent?.includes('刷新书源'))!.click()
  await vi.waitFor(() => expect(host.textContent).toContain('速读谷'))
  expect(host.textContent).toContain('备选源')
  expect(host.textContent).not.toContain('同名异作者源')
  expect(host.querySelector('.source-counts')?.textContent).toContain('共 2 源')
})

it('prefers exact match over normalized variant from the same source so exact candidate stays selectable', async () => {
  app.unmount()
  app = createApp({
    render: () => h(SourceSwitcher, {
      bookId: book.value,
      activeSource: null,
      activeBookUrl: null,
      bookName: '从金刚功开始肉身成圣',
      bookAuthor: '不偷半日闲',
      ref: child,
    }),
  })
  app.mount(host)

  vi.spyOn(api, 'mappings').mockResolvedValue([])
  vi.spyOn(api, 'progress').mockResolvedValue({ version: 502 } as Model<'Progress'>)
  vi.spyOn(api, 'search').mockResolvedValue({
    keyword: '从金刚功开始肉身成圣',
    total: 2,
    failures: [],
    groups: [{
      source_id: 'src-sudugu',
      source_name: '速读谷',
      source_host: 'www.sudugu520.com',
      elapsed_ms: 180,
      items: [
        {
          source_id: 'src-sudugu',
          book_url: 'https://www.sudugu520.com/426/',
          name: '从金刚功开始肉身成圣',
          author: '不偷半日闲',
          latest_chapter: '第651章 现身',
        },
        {
          source_id: 'src-sudugu',
          book_url: 'https://www.sudugu520.com/426-mirror/',
          name: '《从金刚功开始肉身成圣》',
          author: '不偷半日闲（著）',
          latest_chapter: '第650章',
        },
      ],
    }],
  } as Model<'SearchResponse'>)

  await child.value!.open()
  await nextTick()
  ;[...host.querySelectorAll('button')].find(b => b.textContent?.includes('刷新书源'))!.click()
  await vi.waitFor(() => expect(host.textContent).toContain('速读谷'))

  const rows = [...host.querySelectorAll<HTMLButtonElement>('button[data-row]')]
  expect(rows).toHaveLength(1)
  expect(rows[0]!.disabled).toBe(false)
  expect(host.textContent).not.toContain('同源多址受限')
})

it('cleans enclosing brackets and zero-width characters from outgoing search keyword and matches spaced authors', async () => {
  app.unmount()
  app = createApp({
    render: () => h(SourceSwitcher, {
      bookId: book.value,
      activeSource: null,
      activeBookUrl: null,
      bookName: '《从金刚功\u200b开始\u2060肉身成圣》',
      bookAuthor: '作者：不偷 半日闲',
      ref: child,
    }),
  })
  app.mount(host)

  vi.spyOn(api, 'mappings').mockResolvedValue([])
  vi.spyOn(api, 'progress').mockResolvedValue({ version: 502 } as Model<'Progress'>)
  const searchSpy = vi.spyOn(api, 'search').mockResolvedValue({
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

  await child.value!.open()
  await nextTick()
  ;[...host.querySelectorAll('button')].find(b => b.textContent?.includes('刷新书源'))!.click()
  await vi.waitFor(() => expect(host.textContent).toContain('速读谷'))
  expect(searchSpy.mock.calls[0]?.[0]).toBe('从金刚功开始肉身成圣')
  expect(host.querySelector<HTMLButtonElement>('button[data-row]')?.disabled).toBe(false)
})

it('auto-previews a preselected source on open while still requiring explicit user confirmation to commit', async () => {
  app.unmount()
  app = createApp({
    render: () => h(SourceSwitcher, {
      bookId: book.value,
      activeSource: null,
      activeBookUrl: null,
      bookName: '从金刚功开始肉身成圣',
      bookAuthor: '作者：不偷半日闲',
      ref: child,
    }),
  })
  app.mount(host)

  vi.spyOn(api, 'mappings').mockResolvedValue([{
    id: 'm-sudugu',
    book_id: book.value,
    source_id: 'src-sudugu',
    source_name: '速读谷',
    book_url: 'https://www.sudugu520.com/426/',
    sync_status: 'pending',
  } as Model<'BookSourceMapping'>])
  vi.spyOn(api, 'progress').mockResolvedValue({ version: 502 } as Model<'Progress'>)
  const chaptersSpy = vi.spyOn(api, 'chapters').mockResolvedValue({ book_id: book.value, source_id: 'src-sudugu', total: 651, items: [] } as Model<'ChapterList'>)
  const switchSpy = vi.spyOn(api, 'switchSource').mockResolvedValue({
    book_id: book.value,
    source_id: 'src-sudugu',
    chapter_index: 537,
    confidence: 1,
    strategy: 'exact',
    dry_run: true,
  } as Model<'SwitchSourceResult'>)

  await child.value!.open({ sourceId: 'src-sudugu', bookUrl: 'https://www.sudugu520.com/426/' })
  await vi.waitFor(() => expect(host.textContent).toContain('预计第 538 章'))
  expect(chaptersSpy).toHaveBeenCalledWith(book.value, false, 'src-sudugu', expect.any(AbortSignal))
  expect(switchSpy).toHaveBeenCalledTimes(1)
  expect(switchSpy.mock.calls[0]?.[1]).toEqual({
    source_id: 'src-sudugu',
    book_url: 'https://www.sudugu520.com/426/',
    dry_run: true,
  })
  expect(host.textContent).toContain('确认切换并清除单章覆盖')
})

it('NEW-21 reconciles 409 from addMapping by reloading authoritative mappings and continuing preview when uniquely bound', async () => {
  const { ApiError } = await import('@/api/client')
  app.unmount()
  app = createApp({
    render: () => h(SourceSwitcher, {
      bookId: book.value,
      activeSource: null,
      activeBookUrl: null,
      bookName: '从金刚功开始肉身成圣',
      bookAuthor: '作者：不偷半日闲',
      ref: child,
    }),
  })
  app.mount(host)

  const mappingsSpy = vi.spyOn(api, 'mappings')
    .mockResolvedValueOnce([])
    .mockResolvedValueOnce([{
      id: 'm-sudugu',
      book_id: book.value,
      source_id: 'src-sudugu',
      source_name: '速读谷',
      book_url: 'https://www.sudugu520.com/426/',
      sync_status: 'pending',
    } as Model<'BookSourceMapping'>])
  vi.spyOn(api, 'progress').mockResolvedValue({ version: 502 } as Model<'Progress'>)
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
  const addMappingSpy = vi.spyOn(api, 'addMapping')
    .mockRejectedValueOnce(new ApiError(409, 'conflict', { error: { code: 'conflict' } }))
  const chaptersSpy = vi.spyOn(api, 'chapters').mockResolvedValue({ book_id: book.value, source_id: 'src-sudugu', total: 651, items: [] } as Model<'ChapterList'>)
  const switchSpy = vi.spyOn(api, 'switchSource').mockResolvedValue({
    book_id: book.value,
    source_id: 'src-sudugu',
    chapter_index: 537,
    confidence: 1,
    strategy: 'exact',
    dry_run: true,
  } as Model<'SwitchSourceResult'>)

  await child.value!.open()
  await nextTick()
  ;[...host.querySelectorAll('button')].find(b => b.textContent?.includes('刷新书源'))!.click()
  await vi.waitFor(() => expect(host.textContent).toContain('速读谷'))

  host.querySelector<HTMLButtonElement>('button[data-row]')!.click()
  await vi.waitFor(() => expect(host.textContent).toContain('预计第 538 章'))
  expect(addMappingSpy).toHaveBeenCalledTimes(1)
  expect(mappingsSpy).toHaveBeenCalledTimes(2)
  expect(chaptersSpy).toHaveBeenCalledTimes(1)
  expect(switchSpy).toHaveBeenCalledTimes(1)
})

it.each(['mapping', 'switch'] as const)('NEW-26 unlocks a missing %s only after a successful recheck and user action', async kind => {
  const fence = createMutationFence()
  const key = fence.key('a', book.value, 'source')
  const pending = fence.begin(key, { kind, source: 'want', url: 'https://fixture.invalid/1' })
  vi.spyOn(api, 'mappings').mockRejectedValueOnce(new Error('offline')).mockResolvedValue([])
  vi.spyOn(api, 'progress').mockResolvedValue({ version: 1 } as Model<'Progress'>)
  vi.spyOn(api, 'book').mockResolvedValue({ active_source_id: 'old' } as Model<'Book'>)
  const add = vi.spyOn(api, 'addMapping')
  const change = vi.spyOn(api, 'switchSource')
  const unlock = () => host.querySelector<HTMLButtonElement>('.switch-unlock button')
  await child.value!.open()
  await nextTick()
  expect(unlock()).toBeNull()
  await child.value!.open()
  await nextTick()
  expect(fence.get(key)).toEqual(pending)
  unlock()!.click()
  await nextTick()
  expect(unlock()).toBeNull()
  expect(fence.get(key)).toBeUndefined()
  expect(add).not.toHaveBeenCalled()
  expect(change).not.toHaveBeenCalled()
})
