import 'fake-indexeddb/auto'
import { createApp, h, nextTick, ref, type App } from 'vue'
import { createPinia } from 'pinia'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { setSession, type Model } from '@/api/client'
import { api } from '@/api/reader'
import { bookKey, chapterContext, db } from '@/db/chapters'
import VirtualList from '@/components/VirtualList.vue'
import ReaderView from './ReaderView.vue'
import SourceSwitcher from './SourceSwitcher.vue'
import { directoryEntries } from './directoryEntries'

let app: App | undefined
let host: HTMLDivElement

function login(id: string, suffix = '1') {
  setSession({
    access_token: `synthetic-a-${id}-${suffix}`,
    refresh_token: `synthetic-r-${id}-${suffix}`,
    token_type: 'Bearer',
    expires_in: 900,
    user: { id, username: id, role: 'user', token_version: 1, created_at: '' },
  })
}

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason: unknown) => void
  const promise = new Promise<T>((ok, fail) => { resolve = ok; reject = fail })
  return { promise, resolve, reject }
}

const makeJob = (id: string, status: Model<'Job'>['status'] = 'queued'): Model<'Job'> =>
  ({ id, type: 'full_cache', status, progress: 0, created_at: '' })

const makeChapter = (
  id: number,
  title: string,
  chapter_index: number | null,
  is_volume = false,
  sort_order = id,
): Model<'Chapter'> => ({
  id,
  chapter_index: chapter_index as number,
  sort_order,
  title,
  normalized_title: title.toLowerCase(),
  url: `https://chapter.fixture.invalid/${id}`,
  is_volume,
  is_overridden: false,
  word_count: is_volume ? 0 : 120,
})

const buttonByText = (text: string) =>
  [...host.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent?.trim() === text)

const statusText = () => [...host.querySelectorAll('[role="status"]')].map(el => el.textContent).join(' ')

async function settle() {
  await Promise.resolve()
  await new Promise(resolve => setTimeout(resolve, 0))
  await nextTick()
}

beforeEach(async () => {
  for (const name of ['showModal', 'close'] as const) {
    Object.defineProperty(HTMLDialogElement.prototype, name, {
      configurable: true,
      writable: true,
      value(this: HTMLDialogElement) {
        const wasOpen = this.open
        this.open = name === 'showModal'
        if (name === 'close' && wasOpen) this.dispatchEvent(new Event('close'))
      },
    })
  }
  if (!Range.prototype.getBoundingClientRect) {
    Object.defineProperty(Range.prototype, 'getBoundingClientRect', {
      configurable: true,
      value: () => new DOMRect(0, 100, 1, 1),
    })
  }
  await db.open()
  await Promise.all([db.books.clear(), db.chapters.clear(), db.jobs.clear(), db.positions.clear(), db.preferences.clear()])
  login('owner-a', 's1')
  host = document.createElement('div')
  document.body.append(host)
  vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unconfigured synthetic fetch'))))
})

afterEach(() => {
  app?.unmount()
  app = undefined
  host.remove()
  setSession(null)
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

async function mountReader(options: {
  bookId?: string
  bookType?: 'online' | 'local'
  chapters?: Model<'Chapter'>[]
  offline?: boolean
  blockLeave?: () => boolean
} = {}) {
  const initialId = options.bookId ?? 'online'
  const chapters = options.chapters ?? [makeChapter(1, '第一章 起点', 0, false, 0)]
  vi.spyOn(api, 'settings').mockResolvedValue({})
  const bookObj = (id: string): Model<'Book'> => ({
    id,
    name: id === 'local' ? '本地书' : `测试书-${id}`,
    author: '作者甲',
    book_type: options.bookType ?? (id === 'local' ? 'local' : 'online'),
    status: 'serializing',
    needs_source: false,
    override_count: 0,
    total_chapters: Math.max(150, chapters.length),
    active_source_id: (options.bookType ?? (id === 'local' ? 'local' : 'online')) === 'online' ? `src-${id}` : null,
    active_book_url: (options.bookType ?? (id === 'local' ? 'local' : 'online')) === 'online' ? `https://book.fixture.invalid/${id}` : null,
    version: 1,
    created_at: '',
    updated_at: '',
  })
  if (options.offline) {
    const b = bookObj(initialId)
    await db.books.put({
      key: bookKey('owner-a', initialId),
      owner: 'owner-a',
      book: b,
      toc: { book_id: initialId, source_id: `src-${initialId}`, total: chapters.length, items: chapters },
    })
    await db.positions.put({
      key: bookKey('owner-a', initialId),
      owner: 'owner-a',
      base: { book_id: initialId, chapter_index: 0, char_offset: 0, chapter_ratio: 0, version: 1 },
      index: 0,
      offset: 0,
      dirty: false,
    })
    await db.chapters.put({
      key: `owner-a:${initialId}:0`,
      owner: 'owner-a',
      bookId: initialId,
      index: 0,
      context: chapterContext(b),
      content: {
        chapter: chapters.find(c => !c.is_volume) ?? chapters[0]!,
        content: `offline-body-${initialId}`,
        cached: true,
        word_count: 20,
        source_id: `src-${initialId}`,
        is_overridden: false,
        prev_chapter_index: null,
        next_chapter_index: null,
      },
    })
    vi.spyOn(api, 'book').mockRejectedValue(new TypeError('offline'))
    vi.spyOn(api, 'chapters').mockRejectedValue(new TypeError('offline'))
    vi.spyOn(api, 'progress').mockRejectedValue(new TypeError('offline'))
    vi.spyOn(api, 'content').mockRejectedValue(new TypeError('offline'))
  } else {
    vi.spyOn(api, 'book').mockImplementation(async id => bookObj(id))
    vi.spyOn(api, 'chapters').mockImplementation(async id => ({
      book_id: id,
      source_id: `src-${id}`,
      total: chapters.filter(c => !c.is_volume).length,
      items: chapters,
    }))
    vi.spyOn(api, 'progress').mockImplementation(async id => ({
      book_id: id,
      chapter_index: 0,
      char_offset: 0,
      chapter_ratio: 0,
      version: 1,
    }))
    vi.spyOn(api, 'saveProgress').mockImplementation(async (id, data, version) => ({ ...data, book_id: id, version: version + 1 }))
    vi.spyOn(api, 'content').mockImplementation(async (id, idx) => {
      const ch = chapters.find(c => !c.is_volume && c.chapter_index === idx) ?? chapters[0]!
      return {
        chapter: ch,
        content: `body-${id}-idx-${idx}`,
        cached: false,
        word_count: 10,
        source_id: `src-${id}`,
        is_overridden: false,
        prev_chapter_index: idx > 0 ? idx - 1 : null,
        next_chapter_index: idx + 1 < chapters.filter(c => !c.is_volume).length ? idx + 1 : null,
      }
    })
  }

  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/reader/:bookId', name: 'reader', component: ReaderView },
      { path: '/bookshelf', name: 'bookshelf', component: { render: () => h('div', 'bookshelf-page') } },
    ],
  })
  if (options.blockLeave) {
    router.beforeEach(to => {
      if (to.path !== `/reader/${initialId}` && options.blockLeave!()) return false
    })
  }
  await router.push(`/reader/${initialId}`)
  app = createApp({ render: () => h(RouterView) })
  app.use(createPinia())
  app.use(router)
  app.mount(host)
  await vi.waitFor(() => expect(host.textContent).toContain(options.offline ? `offline-body-${initialId}` : `body-${initialId}-idx-0`))
  await vi.waitFor(() => expect(buttonByText('设置')?.disabled).toBe(false))
  return { router }
}

describe('AUD-W27-01 quick-cache lifecycle on canceled navigation', () => {
  it('keeps dedupe and accepted job registration when leave is canceled by persistLocal failure', async () => {
    const firstJob = deferred<Model<'Job'>>()
    const submit = vi.spyOn(api, 'cacheBook').mockReturnValueOnce(firstJob.promise)
    const { router } = await mountReader({
      bookId: 'online',
      chapters: [makeChapter(1, '第一章', 0), makeChapter(2, '第二章', 1)],
    })

    // Flip to chapter 2 with saveProgress failing -> dirty=true & uncertain=true
    vi.spyOn(api, 'saveProgress').mockRejectedValueOnce(new TypeError('offline'))
    buttonByText('下一章')!.click()
    await vi.waitFor(() => expect(host.textContent).toContain('body-online-idx-1'))
    await vi.waitFor(() => expect(host.textContent).toContain('保存结果待确认'))

    // Start quick-cache in flight
    buttonByText('设置')!.click()
    await nextTick()
    buttonByText('15 章')!.click()
    await vi.waitFor(()=>expect(submit).toHaveBeenCalledTimes(1))
    expect(buttonByText('15 章')?.disabled).toBe(true)

    // Fail persistLocal during leave() -> leave() returns false and cancels navigation
    vi.spyOn(db.positions, 'put').mockRejectedValueOnce(new Error('idb-write-blocked'))
    await router.push('/bookshelf')
    expect(router.currentRoute.value.path).toBe('/reader/online')

    // Dedupe MUST still hold on same book after canceled navigation
    expect(buttonByText('15 章')?.disabled).toBe(true)
    buttonByText('15 章')!.click()
    expect(submit).toHaveBeenCalledTimes(1)

    // Resolve accepted job -> MUST still register to db.jobs and show notice
    firstJob.resolve(makeJob('job-after-persist-cancel'))
    await vi.waitFor(() => expect(statusText()).toContain('已提交缓存任务'))
    const saved = await db.jobs.get(bookKey('owner-a', 'online'))
    expect(saved).toMatchObject({ owner: 'owner-a', bookId: 'online', job: { id: 'job-after-persist-cancel' } })
  })

  it('keeps dedupe and receipt when canceled by a later router guard, and still discards on actual leave or local book', async () => {
    let blocked = true
    const job1 = deferred<Model<'Job'>>()
    const job2 = deferred<Model<'Job'>>()
    const submit = vi.spyOn(api, 'cacheBook').mockReturnValueOnce(job1.promise).mockReturnValueOnce(job2.promise)
    const { router } = await mountReader({ bookId: 'online', blockLeave: () => blocked })

    buttonByText('设置')!.click()
    await nextTick()
    buttonByText('15 章')!.click()
    await vi.waitFor(()=>expect(submit).toHaveBeenCalledTimes(1))

    // Canceled by subsequent router.beforeEach guard
    await router.push('/bookshelf')
    expect(router.currentRoute.value.path).toBe('/reader/online')
    expect(buttonByText('15 章')?.disabled).toBe(true)
    buttonByText('15 章')!.click()
    expect(submit).toHaveBeenCalledTimes(1)

    job1.resolve(makeJob('job-after-guard-cancel'))
    await vi.waitFor(() => expect(statusText()).toContain('已提交缓存任务'))
    expect(await db.jobs.get(bookKey('owner-a', 'online'))).toMatchObject({ job: { id: 'job-after-guard-cancel' } })

    // S5-P2-05: leaving to /bookshelf still registers an already-accepted server
    // cache job for the same owner/session so CacheTaskView can track/cancel it.
    await db.jobs.clear()
    buttonByText('设置')!.click()
    await nextTick()
    buttonByText('50 章')!.click()
    await vi.waitFor(()=>expect(submit).toHaveBeenCalledTimes(2))
    blocked = false
    await router.push('/bookshelf')
    expect(router.currentRoute.value.path).toBe('/bookshelf')
    job2.resolve(makeJob('job-after-real-leave'))
    await settle()
    expect(await db.jobs.get(bookKey('owner-a', 'online'))).toMatchObject({ job: { id: 'job-after-real-leave' } })
  })

  it('hides online source switcher and quick-cache for local books', async () => {
    await mountReader({ bookId: 'local', bookType: 'local' })
    expect(buttonByText('换源')).toBeUndefined()
    buttonByText('设置')!.click()
    await nextTick()
    expect(buttonByText('15 章')).toBeUndefined()
  })
})

describe('UX-REQ03-03 reader directory chapter search', () => {
  it('filters by chapter title with match count, clear button, exact sparse/duplicate chapter_index jump, volume semantics, and resets on close/book switch', async () => {
    const tocItems = [
      makeChapter(101, '第一卷 卷标', null, true, 0),
      makeChapter(102, '第一卷 正文卷', 0, false, 1), // CF-0066 readable non-empty volume
      makeChapter(103, '番外', 2, false, 2),
      makeChapter(104, '第10章 Alpha测试', 5, false, 3),
      makeChapter(105, '番外', 10, false, 4),
    ]
    const { router } = await mountReader({ bookId: 'online', chapters: tocItems })
    const chaptersSpy = vi.mocked(api.chapters)
    const contentSpy = vi.mocked(api.content)
    const saveSpy = vi.mocked(api.saveProgress)
    const chaptersCallsBefore = chaptersSpy.mock.calls.length
    const saveCallsBefore = saveSpy.mock.calls.length

    buttonByText('目录')!.click()
    await nextTick()
    const dialog = host.querySelector<HTMLDialogElement>('#reader-directory')!
    expect(dialog.open).toBe(true)
    expect(dialog.querySelector('.toc-count')?.textContent).toContain('共 4 章')

    // Volume heading is disabled, CF-0066 readable volume is clickable
    const initialButtons = [...dialog.querySelectorAll<HTMLButtonElement>('button[data-row]')]
    expect(initialButtons[0]?.textContent).toBe('第一卷 卷标')
    expect(initialButtons[0]?.disabled).toBe(true)
    expect(initialButtons[1]?.textContent).toBe('第一卷 正文卷')
    expect(initialButtons[1]?.disabled).toBe(false)

    // Search duplicate title '番外' -> preserves both distinct sparse chapter_index (2 and 10)
    const input = dialog.querySelector<HTMLInputElement>('input.toc-search')!
    input.value = '番外'
    input.dispatchEvent(new Event('input', { bubbles: true }))
    await nextTick()
    expect(dialog.querySelector('.toc-count')?.textContent).toContain('匹配 2 / 4 章')
    expect(buttonByText('清空')).toBeDefined()
    // Searching MUST NOT trigger network TOC refresh or progress write
    expect(chaptersSpy).toHaveBeenCalledTimes(chaptersCallsBefore)
    expect(saveSpy).toHaveBeenCalledTimes(saveCallsBefore)

    // Click second '番外' -> MUST jump to real chapter_index 10, NOT filtered index 1
    const filteredButtons = [...dialog.querySelectorAll<HTMLButtonElement>('button[data-row]')]
    expect(filteredButtons).toHaveLength(2)
    filteredButtons[1]!.click()
    await vi.waitFor(() => expect(contentSpy).toHaveBeenCalledWith('online', 10, expect.any(AbortSignal), undefined))
    expect(dialog.open).toBe(false)

    // Re-open directory: query was cleared on close; test case-insensitive Latin search & no-match & Clear button
    buttonByText('目录')!.click()
    await nextTick()
    expect(input.value).toBe('')
    input.value = ' alpha '
    input.dispatchEvent(new Event('input', { bubbles: true }))
    await nextTick()
    expect(dialog.querySelector('.toc-count')?.textContent).toContain('匹配 1 / 4 章')

    input.value = '完全不存在的章节'
    input.dispatchEvent(new Event('input', { bubbles: true }))
    await nextTick()
    expect(dialog.querySelector('.toc-count')?.textContent).toContain('匹配 0 / 4 章')
    expect(dialog.textContent).toContain('没有匹配的章节')

    // Click 清空 -> restores full list
    buttonByText('清空')!.click()
    await nextTick()
    expect(input.value).toBe('')
    expect(dialog.querySelectorAll('button[data-row]').length).toBeGreaterThanOrEqual(5)

    // Typing query and switching book clears query
    input.value = '番外'
    input.dispatchEvent(new Event('input', { bubbles: true }))
    await nextTick()
    await router.push('/reader/second')
    await vi.waitFor(() => expect(host.textContent).toContain('body-second-idx-0'))
    expect(input.value).toBe('')
  })

  it('shows explicit offline scope in directory search and keeps 10000-row virtualized search bounded with exact chapter_index', async () => {
    await mountReader({
      bookId: 'offline-book',
      offline: true,
      chapters: [
        makeChapter(1, '第一章 离线起始', 0),
        makeChapter(2, '第二章 离线后续', 1),
      ],
    })
    buttonByText('目录')!.click()
    await nextTick()
    const dialog = host.querySelector<HTMLDialogElement>('#reader-directory')!
    expect(dialog.querySelector('.toc-count')?.textContent).toContain('离线')

    // Bounded 10,000-row in-memory virtualization & exact index jump check
    app!.unmount()
    app = undefined
    const bigChapters: Model<'Chapter'>[] = Array.from({ length: 10000 }, (_, i) =>
      makeChapter(i + 1, i === 9876 ? '第9877章 隐藏终章' : `第${i + 1}章 章节内容`, i),
    )
    const filtered = directoryEntries(bigChapters, '隐藏终章', false)
    expect(filtered).toEqual([{ id: 9876, label: '第9877章 隐藏终章', disabled: false }])

    const full = directoryEntries(bigChapters, '', false)
    const picked = vi.fn()
    app = createApp({
      render: () => h(VirtualList, { items: full, selected: 0, label: '大目录测试', onSelect: picked }),
    })
    app.mount(host)
    await nextTick()
    expect(host.querySelectorAll('button[data-row]').length).toBeLessThan(30)

    app.unmount()
    app = createApp({
      render: () => h(VirtualList, { items: filtered, selected: 0, label: '筛选目录测试', onSelect: picked }),
    })
    app.mount(host)
    await nextTick()
    host.querySelector<HTMLButtonElement>('button[data-row="0"]')!.click()
    expect(picked).toHaveBeenCalledExactlyOnceWith(9876)
  })
})

describe('UX-REQ03-04 & UX-REQ03-05 SourceSwitcher progressive NDJSON streaming and UI', () => {
  function mountSwitcher(props: Record<string, unknown> = {}) {
    const child = ref<InstanceType<typeof SourceSwitcher>>()
    const switched = vi.fn()
    app = createApp({
      render: () => h(SourceSwitcher, {
        bookId: 'book-s',
        activeSource: 'src-active',
        activeBookUrl: 'https://active.fixture.invalid/book/1',
        bookName: '星海漫游',
        bookAuthor: '作者甲',
        onSwitched: switched,
        ref: child,
        ...props,
      }),
    })
    app.mount(host)
    return { child, switched }
  }

  it('displays first matching NDJSON group before done via real ReadableStream, handles UTF-8 split, probes, multi-URL same source, and done reconciliation with failures', async () => {
    let streamController!: ReadableStreamDefaultController<Uint8Array>
    const body = new ReadableStream<Uint8Array>({ start(c) { streamController = c } })
    const encoder = new TextEncoder()
    const eventsOrder: string[] = []

    const fetchStub = vi.fn(async (url: string, init?: RequestInit) => {
      if (url.startsWith('/api/v1/search')) {
        eventsOrder.push(`fetch:${url}:${new Headers(init?.headers).get('Accept')}`)
        return new Response(body, { status: 200, headers: { 'Content-Type': 'application/x-ndjson' } })
      }
      throw new Error(`unexpected fetch ${url}`)
    })
    vi.stubGlobal('fetch', fetchStub)
    vi.spyOn(api, 'mappings').mockResolvedValue([
      {
        id: 'map-active',
        book_id: 'book-s',
        source_id: 'src-active',
        source_name: '当前主源',
        source_host: 'active.fixture.invalid',
        book_url: 'https://active.fixture.invalid/book/1',
        latest_chapter_title: '第50章',
        total_chapters: 50,
        sync_status: 'active',
      } as Model<'BookSourceMapping'>,
      {
        id: 'map-bound',
        book_id: 'book-s',
        source_id: 'src-bound',
        source_name: '已绑定备源',
        source_host: 'bound.fixture.invalid',
        book_url: 'https://bound.fixture.invalid/book/1',
        latest_chapter_title: '第52章',
        total_chapters: 52,
        sync_status: 'pending',
      } as Model<'BookSourceMapping'>,
    ])
    vi.spyOn(api, 'progress').mockResolvedValue({ version: 4 } as Model<'Progress'>)

    const { child } = mountSwitcher()
    await child.value!.open()
    await nextTick()

    // Bound backup source vs current source clearly marked
    expect(host.textContent).toContain('当前源：当前主源')
    expect(host.textContent).toContain('已绑定')

    // Start streaming refresh -> REAL api.search -> requestSearchStream
    buttonByText('刷新书源')!.click()
    await vi.waitFor(() => expect(fetchStub).toHaveBeenCalledTimes(1))
    expect(eventsOrder[0]).toContain('&scan=true')
    expect(eventsOrder[0]).toContain('application/x-ndjson')

    // 1. Enqueue Group A split across partial line & multi-byte UTF-8 boundary, while blocking Group B & done
    const groupA = {
      source_id: 'src-a',
      source_name: '极速中文源甲',
      source_host: 'fast-a.fixture.invalid',
      elapsed_ms: 210,
      items: [{ source_id: 'src-a', book_url: 'https://fast-a.fixture.invalid/book/1', name: '星海漫游', author: '作者甲', latest_chapter: '第60章 先到结果' }],
    }
    const lineA = encoder.encode(JSON.stringify({ type: 'group', group: groupA }) + '\n')
    const utf8Mid = lineA.findIndex(byte => byte > 127) + 1
    streamController.enqueue(lineA.slice(0, utf8Mid))
    await settle()
    expect(host.textContent).not.toContain('极速中文源甲') // partial line not yet flushed

    streamController.enqueue(lineA.slice(utf8Mid))
    await vi.waitFor(() => expect(host.textContent).toContain('极速中文源甲'))
    eventsOrder.push('group-a-visible-before-done')
    // Must STILL be scanning (first result visible BEFORE done!)
    expect(host.querySelector('.scan-footer')).not.toBeNull()
    expect(host.textContent).toContain('搜索候选')

    // 2. Non-matching group MUST NOT be displayed as a candidate; probe updates real searched count
    const nonMatch = {
      source_id: 'src-wrong',
      source_name: '无关书源',
      elapsed_ms: 100,
      items: [{ source_id: 'src-wrong', book_url: 'https://wrong.fixture.invalid/1', name: '另一本书', author: '作者乙' }],
    }
    streamController.enqueue(encoder.encode(JSON.stringify({ type: 'group', group: nonMatch }) + '\n'))
    streamController.enqueue(encoder.encode(JSON.stringify({ type: 'probe', searched: 3 }) + '\n'))
    await vi.waitFor(() => expect(host.querySelector('.probe-count')?.textContent).toContain('已探 3 源'))
    expect(host.textContent).not.toContain('无关书源')

    // 3. Same source_id with TWO distinct book_url matches + duplicate of Group A
    const groupB = {
      source_id: 'src-b',
      source_name: '多址书源乙',
      source_host: 'multi-b.fixture.invalid',
      elapsed_ms: 850,
      items: [
        { source_id: 'src-b', book_url: 'https://multi-b.fixture.invalid/book/edition-1', name: '星海漫游', author: '作者甲', latest_chapter: '第62章 精校' },
        { source_id: 'src-b', book_url: 'https://multi-b.fixture.invalid/book/edition-2', name: '星海漫游', author: '作者甲', latest_chapter: '第65章 最新' },
      ],
    }
    streamController.enqueue(encoder.encode(JSON.stringify({ type: 'group', group: groupA }) + '\n'))
    streamController.enqueue(encoder.encode(JSON.stringify({ type: 'group', group: groupB }) + '\n'))
    await vi.waitFor(() => {
      const names = [...host.querySelectorAll('.source-name')].map(n => n.textContent)
      expect(names.filter(n => n === '多址书源乙')).toHaveLength(2)
      expect(names.filter(n => n === '极速中文源甲')).toHaveLength(1)
    })

    // 4. Authoritative done removes Group A and reports 1 source failure
    const finalResult: Model<'SearchResponse'> = {
      keyword: '星海漫游',
      total: 2,
      groups: [groupB],
      failures: [{ source_id: 'src-fail', code: 'source_request_failed', message: '上游超时' }],
    }
    streamController.enqueue(encoder.encode(JSON.stringify({ type: 'done', result: finalResult }) + '\n'))
    streamController.close()
    eventsOrder.push('done-enqueued')

    await vi.waitFor(() => expect(host.querySelector('.scan-footer')).toBeNull())
    expect(eventsOrder.indexOf('group-a-visible-before-done')).toBeLessThan(eventsOrder.indexOf('done-enqueued'))
    // Authoritative reconciliation removed Group A and surfaced partial failure summary
    expect(host.textContent).not.toContain('极速中文源甲')
    expect(host.textContent).toContain('多址书源乙')
    expect(host.querySelector('.scan-failures')?.textContent).toContain('1 个书源搜索失败')
  })

  it('preserves partial results on truncated stream with explicit retry, isolates late done after same-account re-login, and keeps single switch commit identity', async () => {
    let ctrl1!: ReadableStreamDefaultController<Uint8Array>
    let ctrl2!: ReadableStreamDefaultController<Uint8Array>
    const encoder = new TextEncoder()
    const stream1 = new ReadableStream<Uint8Array>({ start(c) { ctrl1 = c } })
    const stream2 = new ReadableStream<Uint8Array>({ start(c) { ctrl2 = c } })
    const fetchStub = vi.fn()
      .mockResolvedValueOnce(new Response(stream1, { status: 200, headers: { 'Content-Type': 'application/x-ndjson' } }))
      .mockResolvedValueOnce(new Response(stream2, { status: 200, headers: { 'Content-Type': 'application/x-ndjson' } }))
    vi.stubGlobal('fetch', fetchStub)
    vi.spyOn(api, 'mappings').mockResolvedValue([
      {
        id: 'map-active',
        book_id: 'book-s',
        source_id: 'src-active',
        source_name: '当前主源',
        book_url: 'https://active.fixture.invalid/book/1',
        sync_status: 'active',
      } as Model<'BookSourceMapping'>,
    ])
    vi.spyOn(api, 'progress').mockResolvedValue({ version: 2 } as Model<'Progress'>)
    const addMapping = vi.spyOn(api, 'addMapping').mockResolvedValue({
      id: 'map-c',
      book_id: 'book-s',
      source_id: 'src-c',
      source_name: '重试源丙',
      book_url: 'https://c.fixture.invalid/1',
      sync_status: 'pending',
    } as Model<'BookSourceMapping'>)
    vi.spyOn(api, 'chapters').mockResolvedValue({} as Model<'ChapterList'>)
    const switchSpy = vi.spyOn(api, 'switchSource').mockResolvedValue({
      source_id: 'src-c',
      chapter_index: 5,
      confidence: 0.95,
      strategy: 'exact',
    } as Model<'SwitchSourceResult'>)

    const { child, switched } = mountSwitcher()
    await child.value!.open()
    await nextTick()

    // First scan: enqueue 1 group then truncate stream before done
    buttonByText('刷新书源')!.click()
    await vi.waitFor(() => expect(fetchStub).toHaveBeenCalledTimes(1))
    ctrl1.enqueue(encoder.encode(JSON.stringify({
      type: 'group',
      group: {
        source_id: 'src-partial',
        source_name: '断流保留源',
        elapsed_ms: 300,
        items: [{ source_id: 'src-partial', book_url: 'https://partial.fixture.invalid/1', name: '星海漫游', author: '作者甲' }],
      },
    }) + '\n'))
    await vi.waitFor(() => expect(host.textContent).toContain('断流保留源'))
    ctrl1.close() // Truncate before done!
    await vi.waitFor(() => expect(host.querySelector('[role="alert"]')?.textContent ?? '').toContain('未搜索完成'))
    expect(host.textContent).toContain('断流保留源') // Partial candidate retained!

    // Retry scan: must clear old partial candidate and not mix runs
    buttonByText('刷新书源')!.click()
    await vi.waitFor(() => expect(fetchStub).toHaveBeenCalledTimes(2))
    expect(host.textContent).not.toContain('断流保留源')
    const groupC = {
      source_id: 'src-c',
      source_name: '重试源丙',
      elapsed_ms: 400,
      items: [{ source_id: 'src-c', book_url: 'https://c.fixture.invalid/1', name: '星海漫游', author: '作者甲', latest_chapter: '第80章' }],
    }
    ctrl2.enqueue(encoder.encode(JSON.stringify({ type: 'group', group: groupC }) + '\n'))
    ctrl2.enqueue(encoder.encode(JSON.stringify({ type: 'done', result: { keyword: '星海漫游', total: 1, groups: [groupC], failures: [] } }) + '\n'))
    ctrl2.close()
    await vi.waitFor(() => expect(host.textContent).toContain('重试源丙'))
    // Refresh itself MUST NOT auto-bind search candidates
    expect(addMapping).not.toHaveBeenCalled()

    // Select candidate -> dry_run preview -> commit switch once
    const rowC = [...host.querySelectorAll<HTMLButtonElement>('button[data-row]')].find(r => r.textContent?.includes('重试源丙'))!
    rowC.click()
    await vi.waitFor(() => expect(buttonByText('确认切换并清除单章覆盖')).toBeDefined())
    expect(addMapping).toHaveBeenCalledExactlyOnceWith('book-s', { source_id: 'src-c', book_url: 'https://c.fixture.invalid/1' }, expect.any(AbortSignal))
    expect(switchSpy).toHaveBeenCalledTimes(1)
    expect(switchSpy.mock.calls[0]![1]).toEqual({ source_id: 'src-c', book_url: 'https://c.fixture.invalid/1', dry_run: true })

    buttonByText('确认切换并清除单章覆盖')!.click()
    await vi.waitFor(() => expect(switched).toHaveBeenCalledTimes(1))
    expect(switchSpy).toHaveBeenCalledTimes(2)
    expect(switchSpy.mock.calls[1]![1]).toEqual({ source_id: 'src-c', book_url: 'https://c.fixture.invalid/1', dry_run: false, expected_progress_version: 2 })

    // Re-open and test same-account re-login closes and ignores late events
    let ctrl3!: ReadableStreamDefaultController<Uint8Array>
    const stream3 = new ReadableStream<Uint8Array>({ start(c) { ctrl3 = c } })
    fetchStub.mockResolvedValueOnce(new Response(stream3, { status: 200, headers: { 'Content-Type': 'application/x-ndjson' } }))
    await child.value!.open()
    await nextTick()
    buttonByText('刷新书源')!.click()
    await vi.waitFor(() => expect(fetchStub).toHaveBeenCalledTimes(3))
    login('owner-a', 'relogin-new-session')
    await nextTick()
    expect(host.querySelector('dialog')!.open).toBe(false)
    try {
      ctrl3.enqueue(encoder.encode(JSON.stringify({
        type: 'group',
        group: {
          source_id: 'src-late',
          source_name: '迟到旧会话源',
          items: [{ source_id: 'src-late', book_url: 'https://late.fixture.invalid/1', name: '星海漫游', author: '作者甲' }],
        },
      }) + '\n'))
    } catch { /* stream already canceled on close */ }
    await settle()
    expect(host.textContent).not.toContain('迟到旧会话源')
  })
})
