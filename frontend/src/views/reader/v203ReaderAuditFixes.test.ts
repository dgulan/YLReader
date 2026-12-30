import 'fake-indexeddb/auto'
import { createApp, h, nextTick } from 'vue'
import { createPinia } from 'pinia'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { api } from '@/api/reader'
import { setSession, type Model } from '@/api/client'
import { bookKey, chapterContext, contentRulesVersion, db, getChapter, persistCachedBook, putChapter } from '@/db/chapters'
import { matchesChapter } from './chapterLoading'
import ReaderView from './ReaderView.vue'

const visible = vi.hoisted(() => ({ offset: 0 }))
vi.mock('./position', async actual => {
  const real = await actual<typeof import('./position')>()
  return { ...real, visibleOffset: () => visible.offset }
})

const owner = 'v203-new-owner'
const bookId = 'v203-new-book'
const sourceId = 'v203-new-source'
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
    name: 'v203测试书',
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
    chapter_title: `章${chapterIndex}`,
    normalized_title: `章${chapterIndex}`,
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

describe('v2.0.3 Batch 1 audit fixes (NEW-01, NEW-02, NEW-05, NEW-06, NEW-07)', () => {
  it('NEW-01a: blocks confirmation, checkpoint, and PUT when refreshed TOC shrinks and omits target chapter', async () => {
    const ch0 = mkChapter(0, 'A0', 'https://fixture.invalid/a0')
    const ch1A = mkChapter(1, 'A1', 'https://fixture.invalid/a1')
    const ch1B = mkChapter(1, 'B1', 'https://fixture.invalid/b1')
    const tocTwo: Model<'ChapterList'> = { book_id: bookId, source_id: sourceId, source_version: 1, total: 2, items: [ch0, ch1A] }
    const tocShrunk: Model<'ChapterList'> = { book_id: bookId, source_id: sourceId, source_version: 2, total: 1, items: [ch0] }

    // Pure matchesChapter check: missing row in complete TOC or requireRow must return false.
    expect(matchesChapter(tocShrunk, 1, mkContent(ch1B, 'body-B'))).toBe(false)
    expect(matchesChapter(tocShrunk, 1, mkContent(ch1B, 'body-B'), { requireRow: true })).toBe(false)
    expect(matchesChapter({ book_id: bookId, source_id: sourceId, total: 2, items: [] }, 1, mkContent(ch1B, 'body-B'), { requireRow: true })).toBe(false)

    vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unexpected fetch'))))
    vi.spyOn(api, 'settings').mockResolvedValue({ reader_theme: 'day' } as Model<'Settings'>)
    vi.spyOn(api, 'book').mockResolvedValue(mkBook())
    vi.spyOn(api, 'chapters')
      .mockResolvedValueOnce(tocTwo)
      .mockResolvedValueOnce(tocShrunk)
    vi.spyOn(api, 'progress').mockResolvedValue(mkProgress(1, 0, 1))
    vi.spyOn(api, 'replaceRules').mockResolvedValue([])
    vi.spyOn(api, 'content').mockResolvedValue(mkContent(ch1B, 'body-B-shrunk'))
    const save = vi.spyOn(api, 'saveProgress').mockResolvedValue(mkProgress(1, 2, 2))

    const { router } = await mountApp()
    await vi.waitFor(() => expect(host!.textContent).toContain('目录已更新，请重新从目录选择本章'))
    expect(host!.textContent).toContain('目录待确认，已暂停保存进度')

    visible.offset = 3
    await router.push('/bookshelf')
    await nextTick()
    expect(save).not.toHaveBeenCalled()
    expect(await db.positions.get(key)).toBeUndefined()
  })

  it('NEW-01b: mixed offline progress + live mismatched content still blocks checkpoint when TOC recheck fails', async () => {
    const ch0 = mkChapter(0, 'A0', 'https://fixture.invalid/a0')
    const ch1A = mkChapter(1, 'A1', 'https://fixture.invalid/a1')
    const ch1B = mkChapter(1, 'B1', 'https://fixture.invalid/b1')
    const tocA: Model<'ChapterList'> = { book_id: bookId, source_id: sourceId, source_version: 1, total: 2, items: [ch0, ch1A] }
    const base = mkProgress(1, 0, 1)

    await db.books.put({ key, owner, book: mkBook(), toc: tocA, rulesVersion: 'r1:empty' })
    await db.positions.put({ key, owner, base, index: 1, offset: 0, dirty: false, writer: 'other' })

    vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unexpected fetch'))))
    vi.spyOn(api, 'settings').mockResolvedValue({ reader_theme: 'day' } as Model<'Settings'>)
    vi.spyOn(api, 'book').mockResolvedValue(mkBook())
    vi.spyOn(api, 'chapters')
      .mockResolvedValueOnce(tocA)
      .mockRejectedValueOnce(new TypeError('toc recheck offline'))
    vi.spyOn(api, 'progress').mockRejectedValue(new TypeError('progress offline'))
    vi.spyOn(api, 'replaceRules').mockResolvedValue([])
    vi.spyOn(api, 'content').mockResolvedValue(mkContent(ch1B, 'body-B-mixed'))
    const save = vi.spyOn(api, 'saveProgress').mockResolvedValue(mkProgress(1, 5, 2))

    const { router } = await mountApp()
    await vi.waitFor(() => expect(host!.textContent).toContain('目录待确认，已暂停保存进度'))

    visible.offset = 5
    await router.push('/bookshelf')
    await nextTick()
    expect(save).not.toHaveBeenCalled()
    const pos = await db.positions.get(key)
    expect(pos?.offset).toBe(0)
    expect(pos?.dirty).toBe(false)
  })

  it('NEW-02: leave() never sends a remote PUT while offline draft awaits live directory verification', async () => {
    const ch0 = mkChapter(0, '第一章', 'https://fixture.invalid/c0')
    const ch1 = mkChapter(1, '第二章', 'https://fixture.invalid/c1')
    const tocCached: Model<'ChapterList'> = { book_id: bookId, source_id: sourceId, source_version: 1, total: 2, items: [ch0, ch1] }
    const book = mkBook()
    const base = mkProgress(0, 0, 1)

    await db.books.put({ key, owner, book, toc: tocCached, rulesVersion: 'r1:empty' })
    await putChapter(owner, bookId, 1, chapterContext(book, 'r1:empty'), mkContent(ch1, '第二章缓存正文'))
    await db.positions.put({
      key,
      owner,
      base,
      index: 1,
      offset: 4,
      dirty: true,
      writer: 'prior-tab',
      chapter: { sourceId, url: ch1.url, title: ch1.title, normalizedTitle: ch1.normalized_title },
    })

    vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unexpected fetch'))))
    vi.spyOn(api, 'settings').mockResolvedValue({ reader_theme: 'day' } as Model<'Settings'>)
    vi.spyOn(api, 'book').mockResolvedValue(book)
    vi.spyOn(api, 'chapters').mockRejectedValue(new TypeError('toc offline'))
    vi.spyOn(api, 'progress').mockResolvedValue(base)
    vi.spyOn(api, 'replaceRules').mockResolvedValue([])
    vi.spyOn(api, 'content').mockRejectedValue(new TypeError('content offline'))
    const save = vi.spyOn(api, 'saveProgress').mockResolvedValue(mkProgress(1, 4, 2))

    const { router } = await mountApp()
    await vi.waitFor(() => expect(host!.textContent).toContain('第二章缓存正文'))
    expect(save).not.toHaveBeenCalled()

    // Leaving the page must NOT bypass needsLiveDirectoryVerify.
    await router.push('/bookshelf')
    await nextTick()
    await Promise.resolve()
    expect(save).not.toHaveBeenCalled()
    const retained = await db.positions.get(key)
    expect(retained?.dirty).toBe(true)
    expect(retained?.index).toBe(1)
  })

  it('NEW-05: cancellation after db.books.put inside Dexie transaction rolls back both db.books and db.chapters', async () => {
    const ch0 = mkChapter(0, '第一章', 'https://fixture.invalid/c0')
    const book = mkBook({ total_chapters: 1 })
    const tocV1: Model<'ChapterList'> = { book_id: bookId, source_id: sourceId, source_version: 1, total: 1, items: [ch0] }
    const tocV2: Model<'ChapterList'> = { book_id: bookId, source_id: sourceId, source_version: 2, total: 1, items: [ch0] }
    await db.books.put({ key, owner, book, toc: tocV1, rulesVersion: 'r1:empty' })

    let alive = true
    const origPut = db.books.put.bind(db.books)
    vi.spyOn(db.books, 'put').mockImplementation((...args) =>
      origPut(...args).then(res => {
        // Simulate request cancellation right after db.books.put resolves, before commit.
        alive = false
        return res
      }),
    )

    const ctx = chapterContext(book, 'r1:empty')
    const wrote = await persistCachedBook(
      { key, owner, book, toc: tocV2, rulesVersion: 'r1:empty' },
      {
        requireSameBookContext: true,
        isCurrent: () => alive,
        chapter: { index: 0, context: ctx, content: mkContent(ch0, 'body-v2', { source_version: 2 }) },
      },
    )
    expect(wrote).toBe(false)

    // Both db.books and db.chapters must remain untouched (v1 preserved, v2 chapter rolled back).
    const storedBook = await db.books.get(key)
    expect(storedBook?.toc.source_version).toBe(1)
    expect(await getChapter(owner, bookId, 0, ctx)).toBeUndefined()
  })

  it('NEW-06: stale bootstrap response cannot downgrade cached TOC source_version', async () => {
    const ch0 = mkChapter(0, '第一章', 'https://fixture.invalid/c0')
    const book = mkBook({ total_chapters: 1 })
    const tocV8: Model<'ChapterList'> = { book_id: bookId, source_id: sourceId, source_version: 8, total: 1, items: [ch0] }
    const tocV1: Model<'ChapterList'> = { book_id: bookId, source_id: sourceId, source_version: 1, total: 1, items: [ch0] }

    await db.books.put({ key, owner, book, toc: tocV8, rulesVersion: 'r1:empty' })

    vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unexpected fetch'))))
    vi.spyOn(api, 'settings').mockResolvedValue({ reader_theme: 'day' } as Model<'Settings'>)
    vi.spyOn(api, 'book').mockResolvedValue(book)
    vi.spyOn(api, 'chapters').mockResolvedValue(tocV1)
    vi.spyOn(api, 'progress').mockResolvedValue(mkProgress(0, 0, 1))
    vi.spyOn(api, 'replaceRules').mockResolvedValue([])
    vi.spyOn(api, 'content').mockResolvedValue(mkContent(ch0, 'body-v1', { source_version: 1 }))

    await mountApp()
    await vi.waitFor(() => expect(host!.textContent).toContain('body-v1'))

    const stored = await db.books.get(key)
    expect(stored?.toc.source_version).toBe(8)
  })

  it('NEW-07: mixed offline (offline_cached) never writes live content into old rulesVersion, and online recovery persists new rulesVersion', async () => {
    const ch0 = mkChapter(0, '第一章', 'https://fixture.invalid/c0')
    const ch1 = mkChapter(1, '第二章', 'https://fixture.invalid/c1')
    const book = mkBook({ total_chapters: 2 })
    const toc: Model<'ChapterList'> = { book_id: bookId, source_id: sourceId, source_version: 1, total: 2, items: [ch0, ch1] }
    const emptyRulesVer = contentRulesVersion([])
    const activeRule: Model<'ReplaceRule'> = {
      id: 'rule-1',
      name: '净化广告',
      pattern: '广告',
      replacement: '',
      is_regex: false,
      scope: 'content',
      is_enabled: true,
      order_index: 1,
    } as Model<'ReplaceRule'>
    const newRulesVer = contentRulesVersion([activeRule])
    expect(newRulesVer).not.toBe(emptyRulesVer)

    const base = mkProgress(0, 0, 1)
    await db.books.put({ key, owner, book, toc, rulesVersion: emptyRulesVer })
    await db.positions.put({ key, owner, base, index: 0, offset: 0, dirty: false, writer: 'other' })

    vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unexpected fetch'))))
    vi.spyOn(api, 'settings').mockResolvedValue({ reader_theme: 'day' } as Model<'Settings'>)
    vi.spyOn(api, 'book').mockResolvedValue(book)
    vi.spyOn(api, 'chapters').mockResolvedValue(toc)
    // Both progress and replaceRules time out -> rulesState = 'offline_cached', but live content succeeds.
    vi.spyOn(api, 'progress').mockRejectedValue(new TypeError('progress timeout'))
    const rulesSpy = vi.spyOn(api, 'replaceRules')
      .mockRejectedValueOnce(new TypeError('rules timeout'))
      .mockResolvedValueOnce([activeRule])
    vi.spyOn(api, 'content').mockImplementation((_id, idx) => {
      if (idx === 0) return Promise.resolve(mkContent(ch0, 'live-body-ch0-new-rule'))
      return Promise.resolve(mkContent(ch1, 'live-body-ch1-new-rule'))
    })
    vi.spyOn(api, 'saveProgress').mockResolvedValue(mkProgress(1, 0, 2))

    await mountApp()
    await vi.waitFor(() => expect(host!.textContent).toContain('live-body-ch0-new-rule'))

    // Live response under unconfirmed offline_cached rules MUST NOT pollute r1:empty cache!
    expect(await getChapter(owner, bookId, 0, chapterContext(book, emptyRulesVer))).toBeUndefined()

    // Now network recovers: dispatch online event -> rules reconfirmed AND persisted to db.books!
    window.dispatchEvent(new Event('online'))
    await vi.waitFor(async () => {
      expect(rulesSpy).toHaveBeenCalledTimes(2)
      const stored = await db.books.get(key)
      expect(stored?.rulesVersion).toBe(newRulesVer)
    })

    // Open chapter 1 after rule recovery -> cached under newRulesVer, and offline reopen finds it!
    const nextBtn = Array.from(host!.querySelectorAll('button')).find(b => b.textContent?.includes('下一章'))
    nextBtn!.click()
    await vi.waitFor(() => expect(host!.textContent).toContain('live-body-ch1-new-rule'))
    const cachedCh1 = await getChapter(owner, bookId, 1, chapterContext(book, newRulesVer))
    expect(cachedCh1?.content).toBe('live-body-ch1-new-rule')
  })
})
