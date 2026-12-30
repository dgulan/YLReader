import 'fake-indexeddb/auto'
import { createApp, h, nextTick } from 'vue'
import { createPinia } from 'pinia'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { api } from '@/api/reader'
import { setSession, type Model } from '@/api/client'
import { bookKey, chapterContext, contentRulesVersion, db, getChapter, putChapter } from '@/db/chapters'
import { loadBookBootstrap } from './bookBootstrap'
import ReaderView from './ReaderView.vue'

const visible = vi.hoisted(() => ({ offset: 0 }))
vi.mock('./position', async actual => {
  const real = await actual<typeof import('./position')>()
  return { ...real, visibleOffset: () => visible.offset }
})

const owner = 'v202-aud-owner'
const bookId = 'v202-aud-book'
const sourceId = 'v202-aud-source'
const key = bookKey(owner, bookId)

let app: ReturnType<typeof createApp> | undefined
let host: HTMLDivElement | undefined

afterEach(async () => {
  app?.unmount()
  app = undefined
  host?.remove()
  host = undefined
  setSession(null)
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  await Promise.all([db.books.clear(), db.chapters.clear(), db.positions.clear(), db.preferences.clear(), db.preferenceProtections.clear()])
})

function prepareDOM() {
  Object.defineProperty(window, 'matchMedia', {
    configurable: true,
    value: () => ({ matches: false, addEventListener: vi.fn(), removeEventListener: vi.fn() }),
  })
  document.createRange = () => ({
    setStart: () => {},
    collapse: () => {},
    getBoundingClientRect: () => ({ top: 0 }),
  }) as unknown as Range
  HTMLDialogElement.prototype.showModal ??= function (this: HTMLDialogElement) { this.open = true }
  HTMLDialogElement.prototype.close ??= function (this: HTMLDialogElement) { this.open = false }
  window.requestAnimationFrame = (cb: FrameRequestCallback) => { cb(0); return 1 }
}

function mkChapter(index: number, title: string, url: string): Model<'Chapter'> {
  return {
    id: index + 1,
    sort_order: index,
    chapter_index: index,
    title,
    normalized_title: title.toLowerCase(),
    url,
    is_volume: false,
    is_overridden: false,
    word_count: 100,
  }
}

function mkBook(overrides: Partial<Model<'Book'>> = {}): Model<'Book'> {
  return {
    id: bookId,
    name: 'AUD测试书',
    book_type: 'online',
    status: 'unknown',
    active_source_id: sourceId,
    total_chapters: 2,
    version: 1,
    ...overrides,
  } as Model<'Book'>
}

function mkProgress(chapterIndex = 0, offset = 0, version = 1): Model<'Progress'> {
  return {
    book_id: bookId,
    chapter_index: chapterIndex,
    char_offset: offset,
    chapter_title: '章0',
    normalized_title: '章0',
    chapter_ratio: 0,
    progress_percent: 0,
    version,
    updated_at: '2026-12-29T00:00:00Z',
  } as Model<'Progress'>
}

function mkContent(
  chapter: Model<'Chapter'>,
  text: string,
  extra: Partial<Model<'ChapterContent'>> = {},
): Model<'ChapterContent'> {
  const idx = chapter.chapter_index ?? 0
  return {
    chapter,
    source_id: sourceId,
    source_version: 1,
    cached: false,
    is_overridden: false,
    word_count: text.length,
    content: text,
    prev_chapter_index: idx > 0 ? idx - 1 : null,
    next_chapter_index: idx + 1 < 2 ? idx + 1 : null,
    ...extra,
  }
}

async function mountApp() {
  prepareDOM()
  visible.offset = 0
  setSession({ user: { id: owner, username: owner, role: 'user', created_at: '' } })
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/bookshelf', component: { render: () => h('div', 'bookshelf') } },
      { path: '/reader/:bookId', component: ReaderView },
    ],
  })
  await router.push('/reader/' + bookId)
  host = document.createElement('div')
  document.body.append(host)
  const pinia = createPinia()
  app = createApp({ render: () => h(RouterView) })
  app.use(pinia).use(router).mount(host)
  return { router }
}

describe('v2.0.2 AUD-01..AUD-04 reader consistency', () => {
  it('AUD-01: blocks progress save and local checkpoint when TOC recheck fails after chapter mismatch', async () => {
    const ch0 = mkChapter(0, 'A0', 'https://fixture.invalid/a0')
    const ch1A = mkChapter(1, 'A1', 'https://fixture.invalid/a1')
    const ch1B = mkChapter(1, 'B1', 'https://fixture.invalid/b1')
    const tocA: Model<'ChapterList'> = { book_id: bookId, source_id: sourceId, source_version: 1, total: 2, items: [ch0, ch1A] }

    vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unexpected fetch'))))
    vi.spyOn(api, 'settings').mockResolvedValue({ reader_theme: 'day' } as Model<'Settings'>)
    vi.spyOn(api, 'book').mockResolvedValue(mkBook())
    vi.spyOn(api, 'chapters')
      .mockResolvedValueOnce(tocA)
      .mockRejectedValueOnce(new TypeError('network down'))
    vi.spyOn(api, 'progress').mockResolvedValue(mkProgress(1, 0, 1))
    vi.spyOn(api, 'replaceRules').mockResolvedValue([])
    vi.spyOn(api, 'content').mockResolvedValue(mkContent(ch1B, 'body-B content'))
    const save = vi.spyOn(api, 'saveProgress').mockResolvedValue(mkProgress(1, 2, 2))

    const { router } = await mountApp()
    await vi.waitFor(() => expect(host!.textContent).toContain('body-B content'))
    expect(host!.textContent).toContain('目录已变化，正文未写入本机缓存')
    expect(host!.textContent).toContain('目录待确认，已暂停保存进度')

    // Simulate scroll & leaving the page: neither remote PUT nor local dirty checkpoint may record chapter A1.
    visible.offset = 2
    const viewport = host!.querySelector('.reader-viewport')
    viewport?.dispatchEvent(new Event('scroll'))
    await router.push('/bookshelf')
    await nextTick()

    expect(save).not.toHaveBeenCalled()
    expect(await db.positions.get(key)).toBeUndefined()
  })

  it('AUD-01: blocks progress save when refreshed TOC still mismatches returned body (A -> B -> C)', async () => {
    const ch0 = mkChapter(0, 'A0', 'https://fixture.invalid/a0')
    const ch1A = mkChapter(1, 'A1', 'https://fixture.invalid/a1')
    const ch1B = mkChapter(1, 'B1', 'https://fixture.invalid/b1')
    const ch1C = mkChapter(1, 'C1', 'https://fixture.invalid/c1')

    vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unexpected fetch'))))
    vi.spyOn(api, 'settings').mockResolvedValue({ reader_theme: 'day' } as Model<'Settings'>)
    vi.spyOn(api, 'book').mockResolvedValue(mkBook())
    vi.spyOn(api, 'chapters')
      .mockResolvedValueOnce({ book_id: bookId, source_id: sourceId, source_version: 1, total: 2, items: [ch0, ch1A] })
      .mockResolvedValueOnce({ book_id: bookId, source_id: sourceId, source_version: 2, total: 2, items: [ch0, ch1C] })
    vi.spyOn(api, 'progress').mockResolvedValue(mkProgress(1, 0, 1))
    vi.spyOn(api, 'replaceRules').mockResolvedValue([])
    vi.spyOn(api, 'content').mockResolvedValue(mkContent(ch1B, 'body-B content', { source_version: 1 }))
    const save = vi.spyOn(api, 'saveProgress').mockResolvedValue(mkProgress(1, 2, 2))

    const { router } = await mountApp()
    await vi.waitFor(() => expect(host!.textContent).toContain('目录已更新，请重新从目录选择本章'))
    expect(host!.textContent).toContain('目录待确认，已暂停保存进度')

    visible.offset = 2
    await router.push('/bookshelf')
    await nextTick()
    expect(save).not.toHaveBeenCalled()
    expect(await db.positions.get(key)).toBeUndefined()
  })

  it('AUD-02: aborted chapter request cannot overwrite content or loading state after TOC refresh cancellation', async () => {
    const ch0 = mkChapter(0, 'A0', 'https://fixture.invalid/a0')
    const ch1A = mkChapter(1, 'A1', 'https://fixture.invalid/a1')
    const ch1B = mkChapter(1, 'B1', 'https://fixture.invalid/b1')
    const ch2 = mkChapter(2, 'A2', 'https://fixture.invalid/a2')
    const ch3 = mkChapter(3, 'A3', 'https://fixture.invalid/a3')
    const tocA: Model<'ChapterList'> = { book_id: bookId, source_id: sourceId, source_version: 1, total: 4, items: [ch0, ch1A, ch2, ch3] }

    let tocRecheckSignal: AbortSignal | undefined
    let rejectTocRecheck!: (err: unknown) => void
    let resolveCh3!: (value: Model<'ChapterContent'>) => void
    let tocCalls = 0
    let ch3Calls = 0

    vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unexpected fetch'))))
    vi.spyOn(api, 'settings').mockResolvedValue({ reader_theme: 'day' } as Model<'Settings'>)
    vi.spyOn(api, 'book').mockResolvedValue(mkBook({ total_chapters: 4 }))
    vi.spyOn(api, 'chapters').mockImplementation((_id, _refresh, _after, sig) => {
      tocCalls++
      if (tocCalls === 1) return Promise.resolve(tocA)
      tocRecheckSignal = sig
      return new Promise((_, reject) => {
        rejectTocRecheck = reject
      })
    })
    vi.spyOn(api, 'progress').mockResolvedValue(mkProgress(0, 0, 1))
    vi.spyOn(api, 'replaceRules').mockResolvedValue([])
    vi.spyOn(api, 'content').mockImplementation((_id, idx) => {
      if (idx === 0) return Promise.resolve(mkContent(ch0, 'body-A0 initial', { next_chapter_index: 1 }))
      if (idx === 2) return Promise.resolve(mkContent(ch2, 'body-A2 preload', { prev_chapter_index: 1, next_chapter_index: 3 }))
      if (idx === 3) {
        ch3Calls++
        return new Promise(resolve => { resolveCh3 = resolve })
      }
      return Promise.resolve(mkContent(ch1B, 'body-B1 stale-cancelled', { next_chapter_index: 2 }))
    })
    vi.spyOn(api, 'saveProgress').mockResolvedValue(mkProgress(0, 0, 2))

    await mountApp()
    await vi.waitFor(() => expect(host!.textContent).toContain('body-A0 initial'))

    // Trigger opening chapter 1 (which mismatches and suspends waiting for TOC refresh).
    const nextBtn = Array.from(host!.querySelectorAll('button')).find(b => b.textContent?.includes('下一章'))
    expect(nextBtn).toBeTruthy()
    nextBtn!.click()
    await vi.waitFor(() => expect(tocCalls).toBe(2))

    // Immediately switch to uncached chapter 3 via directory (aborts chapter 1 while chapter 3 is still pending).
    const dirBtn = Array.from(host!.querySelectorAll('button')).find(b => b.textContent?.includes('目录'))
    dirBtn!.click()
    await nextTick()
    const ch3Item = Array.from(host!.querySelectorAll<HTMLButtonElement>('#reader-directory button')).find(b => b.textContent?.includes('A3'))
    expect(ch3Item).toBeTruthy()
    ch3Item!.click()
    await vi.waitFor(() => expect(ch3Calls).toBe(1))
    expect(tocRecheckSignal?.aborted).toBe(true)

    // Even after the cancelled chapter 1 TOC refresh rejects, body-B1 must NEVER flash or clear loading.
    rejectTocRecheck(new DOMException('Aborted', 'AbortError'))
    await nextTick()
    await Promise.resolve()
    expect(host!.textContent).not.toContain('body-B1 stale-cancelled')
    expect(host!.querySelector('.reader-viewport')?.getAttribute('aria-busy')).toBe('true')

    // Now resolve the active chapter 3 request.
    resolveCh3(mkContent(ch3, 'body-A3 active', { prev_chapter_index: 2, next_chapter_index: null }))
    await vi.waitFor(() => expect(host!.textContent).toContain('body-A3 active'))
    expect(host!.textContent).not.toContain('body-B1 stale-cancelled')
  })

  it('AUD-03: persists refreshed TOC atomically with newly cached chapter so offline reopen succeeds after source_version bump', async () => {
    const ch0 = mkChapter(0, '第一章', 'https://fixture.invalid/c0')
    const ch1 = mkChapter(1, '第二章', 'https://fixture.invalid/c1')
    const tocV1: Model<'ChapterList'> = { book_id: bookId, source_id: sourceId, source_version: 1, total: 2, items: [ch0, ch1] }
    const tocV2: Model<'ChapterList'> = { book_id: bookId, source_id: sourceId, source_version: 2, total: 2, items: [ch0, ch1] }

    vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unexpected fetch'))))
    vi.spyOn(api, 'settings').mockResolvedValue({ reader_theme: 'day' } as Model<'Settings'>)
    vi.spyOn(api, 'book').mockResolvedValue(mkBook())
    vi.spyOn(api, 'chapters')
      .mockResolvedValueOnce(tocV1)
      .mockResolvedValueOnce(tocV2)
    vi.spyOn(api, 'progress').mockResolvedValue(mkProgress(0, 0, 1))
    vi.spyOn(api, 'replaceRules').mockResolvedValue([])
    vi.spyOn(api, 'content').mockImplementation((_id, idx) => {
      if (idx === 0) return Promise.resolve(mkContent(ch0, '正文V1-第0章', { source_version: 1 }))
      return Promise.resolve(mkContent(ch1, '正文V2-第1章', { source_version: 2 }))
    })
    vi.spyOn(api, 'saveProgress').mockResolvedValue(mkProgress(1, 0, 2))

    await mountApp()
    await vi.waitFor(() => expect(host!.textContent).toContain('正文V1-第0章'))

    // Navigate to chapter 1, whose source_version bumped from 1 -> 2.
    const nextBtn = Array.from(host!.querySelectorAll('button')).find(b => b.textContent?.includes('下一章'))
    nextBtn!.click()
    await vi.waitFor(() => expect(host!.textContent).toContain('正文V2-第1章'))

    // Verify IndexedDB db.books now holds source_version = 2 alongside db.chapters.
    await vi.waitFor(async () => {
      const storedBook = await db.books.get(key)
      expect(storedBook?.toc.source_version).toBe(2)
    })

    // Unmount and reopen completely offline: chapter 1 must load cleanly from IndexedDB!
    app!.unmount(); app = undefined; host!.remove(); host = undefined
    vi.restoreAllMocks()
    vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new TypeError('offline'))))
    vi.spyOn(api, 'settings').mockRejectedValue(new TypeError('offline'))
    vi.spyOn(api, 'book').mockRejectedValue(new TypeError('offline'))
    vi.spyOn(api, 'chapters').mockRejectedValue(new TypeError('offline'))
    vi.spyOn(api, 'progress').mockRejectedValue(new TypeError('offline'))
    vi.spyOn(api, 'replaceRules').mockRejectedValue(new TypeError('offline'))
    vi.spyOn(api, 'content').mockRejectedValue(new TypeError('offline'))

    await mountApp()
    await vi.waitFor(() => expect(host!.textContent).toContain('正文V2-第1章'))
    expect(host!.textContent).not.toContain('当前章节未缓存')
  })

  it('AUD-04: online bootstrap marks rulesState unknown when replaceRules fails and never reads stale cache or pollutes old rulesVersion', async () => {
    const book = mkBook()
    const ch0 = mkChapter(0, '第一章', 'https://fixture.invalid/c0')
    const toc: Model<'ChapterList'> = { book_id: bookId, source_id: sourceId, source_version: 1, total: 1, items: [ch0] }
    const emptyRulesVer = contentRulesVersion([])
    expect(emptyRulesVer).toBe('r1:empty')

    // Pre-populate IndexedDB with old rulesVersion r1:empty -> body-A.
    await db.books.put({ key, owner, book: mkBook({ total_chapters: 1 }), toc, rulesVersion: emptyRulesVer })
    await putChapter(owner, bookId, 0, chapterContext(book, emptyRulesVer), mkContent(ch0, 'body-A-old-rule'))

    // Unit check on loadBookBootstrap: online + replaceRules failure -> rulesState: 'unknown', rulesVersion: undefined.
    setSession({ user: { id: owner, username: owner, role: 'user', created_at: '' } })
    const bootRes = await loadBookBootstrap(
      { owner, bookId, local: undefined, signal: new AbortController().signal },
      {
        fetchBook: async () => mkBook({ total_chapters: 1 }),
        fetchChapters: async () => toc,
        fetchProgress: async () => mkProgress(0, 0, 1),
        fetchReplaceRules: async () => { throw new TypeError('timeout') },
        readCachedBook: (u, id) => db.books.get(bookKey(u, id)),
        writeCachedBook: entry => db.books.put(entry),
        chapterContext,
        bookKey,
      },
    )
    expect(bootRes.offline).toBe(false)
    expect(bootRes.rulesState).toBe('unknown')
    expect(bootRes.rulesVersion).toBeUndefined()

    // Full ReaderView check: online with replaceRules failing must fetch live body-B (not serve body-A)
    // and must NOT pollute r1:empty cache with body-B.
    vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unexpected fetch'))))
    vi.spyOn(api, 'settings').mockResolvedValue({ reader_theme: 'day' } as Model<'Settings'>)
    vi.spyOn(api, 'book').mockResolvedValue(mkBook({ total_chapters: 1 }))
    vi.spyOn(api, 'chapters').mockResolvedValue(toc)
    vi.spyOn(api, 'progress').mockResolvedValue(mkProgress(0, 0, 1))
    vi.spyOn(api, 'replaceRules').mockRejectedValue(new TypeError('rules timeout'))
    const contentSpy = vi.spyOn(api, 'content').mockResolvedValue(mkContent(ch0, 'body-B-new-rule'))

    await mountApp()
    await vi.waitFor(() => expect(host!.textContent).toContain('body-B-new-rule'))
    expect(contentSpy).toHaveBeenCalledTimes(1)

    // r1:empty cache must STILL contain untouched body-A-old-rule (unpolluted!).
    const stillOld = await getChapter(owner, bookId, 0, chapterContext(book, emptyRulesVer))
    expect(stillOld?.content).toBe('body-A-old-rule')
    // And no entry was written under bare empty-rules context either.
    const bare = await getChapter(owner, bookId, 0, chapterContext(book, ''))
    expect(bare).toBeUndefined()
  })

  it('AUD-04: local book also skips stale cache and avoids cache pollution when replaceRules fails online', async () => {
    const localBook = mkBook({ book_type: 'local', active_source_id: null, total_chapters: 1 })
    const ch0 = mkChapter(0, '本地第一章', '')
    const toc: Model<'ChapterList'> = { book_id: bookId, source_id: '', total: 1, items: [ch0] }
    const emptyRulesVer = contentRulesVersion([])

    await db.books.put({ key, owner, book: localBook, toc, rulesVersion: emptyRulesVer })
    await putChapter(owner, bookId, 0, chapterContext(localBook, emptyRulesVer), mkContent(ch0, 'local-body-A', { source_id: '', source_version: undefined }))

    vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unexpected fetch'))))
    vi.spyOn(api, 'settings').mockResolvedValue({ reader_theme: 'day' } as Model<'Settings'>)
    vi.spyOn(api, 'book').mockResolvedValue(localBook)
    vi.spyOn(api, 'chapters').mockResolvedValue(toc)
    vi.spyOn(api, 'progress').mockResolvedValue(mkProgress(0, 0, 1))
    vi.spyOn(api, 'replaceRules').mockRejectedValue(new TypeError('rules timeout'))
    const contentSpy = vi.spyOn(api, 'content').mockResolvedValue(mkContent(ch0, 'local-body-B', { source_id: '', source_version: undefined }))

    await mountApp()
    await vi.waitFor(() => expect(host!.textContent).toContain('local-body-B'))
    expect(contentSpy).toHaveBeenCalledTimes(1)

    const stillOld = await getChapter(owner, bookId, 0, chapterContext(localBook, emptyRulesVer))
    expect(stillOld?.content).toBe('local-body-A')
  })
})
