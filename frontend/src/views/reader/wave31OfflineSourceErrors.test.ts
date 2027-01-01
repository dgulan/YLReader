import 'fake-indexeddb/auto'
import Dexie from 'dexie'
import { createApp, h, type App } from 'vue'
import { createPinia } from 'pinia'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { afterAll, afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError, errorText, setSession, type Model } from '@/api/client'
import { api } from '@/api/reader'
import { bookKey, chapterContext, db, putChapter } from '@/db/chapters'
import { loadChapter, type ChapterRequest } from './chapterLoading'
import { loadBookBootstrap } from './bookBootstrap'
import ReaderView from './ReaderView.vue'

const userId = '00000000-0000-4000-8000-000000000031'
const bookId = '20000000-0000-4000-8000-000000000031'
const sourceId = '10000000-0000-4000-8000-000000000031'
const oldSourceId = '10000000-0000-4000-8000-000000000030'

const sampleBook: Model<'Book'> = {
  id: bookId,
  name: '在线错误诊断测试书',
  author: '测试作者',
  book_type: 'online',
  active_source_id: sourceId,
  active_book_url: 'https://source.fixture.invalid/book',
  total_chapters: 2,
  version: 2,
} as Model<'Book'>

const sampleToc: Model<'ChapterList'> = {
  book_id: bookId,
  source_id: sourceId,
  total: 2,
  items: [
    { id: 1, chapter_index: 0, sort_order: 0, title: '第1章', normalized_title: 'n:1', url: 'https://source.fixture.invalid/1', is_volume: false, is_overridden: false, word_count: 10 },
    { id: 2, chapter_index: 1, sort_order: 1, title: '第2章', normalized_title: 'n:2', url: 'https://source.fixture.invalid/2', is_volume: false, is_overridden: false, word_count: 10 },
  ],
}

const sampleProgress: Model<'Progress'> = {
  book_id: bookId,
  chapter_index: 0,
  char_offset: 0,
  chapter_ratio: 0,
  version: 1,
} as Model<'Progress'>

const sampleContent: Model<'ChapterContent'> = {
  chapter: sampleToc.items[0]!,
  content: '缓存命中正文内容',
  cached: false,
  word_count: 8,
  source_id: sourceId,
  is_overridden: false,
  prev_chapter_index: null,
  next_chapter_index: 1,
}

const structuredDomainErrors: Array<[number, string]> = [
  [502, 'source_request_failed'],
  [502, 'response_too_large'],
  [502, 'redirect_limit'],
  [504, 'source_timeout'],
  [504, 'sandbox_timeout'],
]

let app: App | undefined
let host: HTMLDivElement | undefined

async function mountReader() {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/bookshelf', name: 'bookshelf', component: { render: () => h('div') } },
      { path: '/login', name: 'login', component: { render: () => h('div') } },
      { path: '/reader/:bookId', name: 'reader', component: ReaderView },
    ],
  })
  await router.push(`/reader/${bookId}`)
  host = document.createElement('div')
  document.body.append(host)
  app = createApp({ render: () => h(RouterView) })
  app.use(createPinia())
  app.use(router)
  app.mount(host)
  return host
}

beforeEach(async () => {
  if (!HTMLDialogElement.prototype.showModal) Object.defineProperty(HTMLDialogElement.prototype, 'showModal', { configurable: true, writable: true, value() { (this as HTMLDialogElement).open = true } })
  if (!HTMLDialogElement.prototype.close) Object.defineProperty(HTMLDialogElement.prototype, 'close', { configurable: true, writable: true, value() { (this as HTMLDialogElement).open = false } })
  await db.open()
  await Promise.all([db.chapters.clear(), db.books.clear(), db.positions.clear(), db.preferences.clear()])
  setSession({
    access_token: 'synthetic-token',
    refresh_token: 'synthetic-refresh',
    token_type: 'Bearer',
    expires_in: 900,
    user: { id: userId, username: 'reader31', role: 'user', token_version: 1, created_at: '2026-12-04T00:00:00Z' },
  })
})

afterEach(() => {
  app?.unmount()
  app = undefined
  host?.remove()
  host = undefined
  setSession(null)
  vi.restoreAllMocks()
})

afterAll(async () => {
  await db.delete()
})

describe('CF-0305 real online 502/504 domain errors vs offline cache fallback', () => {
  it('rethrows structured 502/504 domain ApiError on loadChapter cache miss while keeping cache-hit fallback and true offline/storage controls', async () => {
    for (const [status, code] of structuredDomainErrors) {
      const controller = new AbortController()
      const request: ChapterRequest = { owner: userId, bookId, context: `${sourceId}:2`, index: 0, signal: controller.signal }
      const domainError = new ApiError(status, code, { error: { code, message: 'https://private.fixture.invalid/secret' } })

      // Cache miss must preserve original ApiError instead of reporting offline
      const missIo = {
        fetch: vi.fn(async () => { throw domainError }),
        read: vi.fn(async () => undefined),
        write: vi.fn(async () => {}),
        cacheError: vi.fn(),
      }
      const caught = await loadChapter(request, missIo).catch(e => e)
      expect(caught).toBe(domainError)
      const text = errorText(caught)
      expect(text).not.toContain('请联网')
      expect(text).not.toContain('未缓存')
      expect(text).not.toContain('private.fixture.invalid')

      // Cache hit still falls back cleanly to preserve reading continuity
      const hitIo = {
        fetch: vi.fn(async () => { throw domainError }),
        read: vi.fn(async () => sampleContent),
        write: vi.fn(async () => {}),
        cacheError: vi.fn(),
      }
      expect(await loadChapter(request, hitIo)).toEqual({ result: sampleContent, cached: true })

      // Explicit refresh bypasses cache completely
      const refreshIo = {
        fetch: vi.fn(async () => { throw domainError }),
        read: vi.fn(async () => sampleContent),
        write: vi.fn(async () => {}),
        cacheError: vi.fn(),
      }
      await expect(loadChapter({ ...request, refresh: true }, refreshIo)).rejects.toBe(domainError)
      expect(refreshIo.read).not.toHaveBeenCalled()
    }

    // True network outage & unstructured gateway 502/503/504 on cache miss still report offline uncached
    for (const offlineErr of [
      new TypeError('Failed to fetch'),
      new ApiError(502, 'http_502', null),
      new ApiError(503, 'http_503', null),
      new ApiError(504, 'http_504', null),
    ]) {
      const controller = new AbortController()
      await expect(loadChapter(
        { owner: userId, bookId, context: `${sourceId}:2`, index: 0, signal: controller.signal },
        { fetch: vi.fn(async () => { throw offlineErr }), read: vi.fn(async () => undefined), write: vi.fn(async () => {}), cacheError: vi.fn() },
      )).rejects.toThrow('当前章节未缓存，请联网后重试')
    }

    // 401/403 never touch cache; IndexedDB read error keeps CF-0284 storage error
    for (const authErr of [new ApiError(401, 'unauthorized', null), new ApiError(403, 'blocked_private_address', null)]) {
      const controller = new AbortController()
      const read = vi.fn(async () => sampleContent)
      await expect(loadChapter(
        { owner: userId, bookId, context: `${sourceId}:2`, index: 0, signal: controller.signal },
        { fetch: vi.fn(async () => { throw authErr }), read, write: vi.fn(async () => {}), cacheError: vi.fn() },
      )).rejects.toBe(authErr)
      expect(read).not.toHaveBeenCalled()
    }

    const storageController = new AbortController()
    await expect(loadChapter(
      { owner: userId, bookId, context: `${sourceId}:2`, index: 0, signal: storageController.signal },
      {
        fetch: vi.fn(async () => { throw new ApiError(502, 'source_request_failed', null) }),
        read: vi.fn(async () => { throw new Dexie.DatabaseClosedError() }),
        write: vi.fn(async () => {}),
        cacheError: vi.fn(),
      },
    )).rejects.toThrow('本机章节缓存不可用，请联网后重试')
  })

  it('rethrows structured 502/504 domain errors on loadBookBootstrap cache miss while preserving offline and cache-hit fallback', async () => {
    const baseIo = () => ({
      fetchBook: vi.fn(async () => ({ ...sampleBook, total_chapters: 0 })),
      fetchChapters: vi.fn(async () => sampleToc),
      fetchProgress: vi.fn(async () => sampleProgress),
      readCachedBook: vi.fn(async () => undefined as { key: string; owner: string; book: Model<'Book'>; toc: Model<'ChapterList'> } | undefined),
      writeCachedBook: vi.fn(async () => undefined),
      chapterContext,
      bookKey,
    })

    // 1. Book fetch fails with 502 source_request_failed on cache miss -> rethrows original ApiError
    const bookErr = new ApiError(502, 'source_request_failed', null)
    const io1 = baseIo()
    io1.fetchBook.mockRejectedValue(bookErr)
    await expect(loadBookBootstrap({ owner: userId, bookId, local: undefined, signal: new AbortController().signal }, io1)).rejects.toBe(bookErr)

    // 2. TOC fetch fails with 504 sandbox_timeout on uncached book (total_chapters=0, no local) -> rethrows original ApiError
    const tocErr = new ApiError(504, 'sandbox_timeout', null)
    const io2 = baseIo()
    io2.fetchChapters.mockRejectedValue(tocErr)
    await expect(loadBookBootstrap({ owner: userId, bookId, local: undefined, signal: new AbortController().signal }, io2)).rejects.toBe(tocErr)

    // 3. TOC fetch fails with 504 source_timeout when cached book belongs to an older source context -> rethrows original ApiError
    const ctxErr = new ApiError(504, 'source_timeout', null)
    const io3 = baseIo()
    io3.fetchChapters.mockRejectedValue(ctxErr)
    io3.readCachedBook.mockResolvedValue({
      key: bookKey(userId, bookId),
      owner: userId,
      book: { ...sampleBook, active_source_id: oldSourceId, version: 1 } as Model<'Book'>,
      toc: { ...sampleToc, source_id: oldSourceId },
    })
    await expect(loadBookBootstrap({ owner: userId, bookId, local: undefined, signal: new AbortController().signal }, io3)).rejects.toBe(ctxErr)

    // Controls: true offline TypeError / timeout / 503 on empty cache include safe failure category + offline guidance
    const io4 = baseIo()
    io4.fetchChapters.mockRejectedValue(new TypeError('Load failed https://secret.internal'))
    await expect(loadBookBootstrap({ owner: userId, bookId, local: undefined, signal: new AbortController().signal }, io4))
      .rejects.toThrow('网络连接中断；尚无离线记录，请联网打开这本书')

    const { RequestDeadlineError } = await import('@/api/deadline')
    const ioTimeout = baseIo()
    ioTimeout.fetchBook.mockRejectedValue(new RequestDeadlineError())
    await expect(loadBookBootstrap({ owner: userId, bookId, local: undefined, signal: new AbortController().signal }, ioTimeout))
      .rejects.toThrow('网络连接超时；尚无离线记录，请联网打开这本书')

    const io503 = baseIo()
    io503.fetchProgress.mockRejectedValue(new ApiError(503, 'service_unavailable', null))
    await expect(loadBookBootstrap({ owner: userId, bookId, local: undefined, signal: new AbortController().signal }, io503))
      .rejects.toThrow('服务暂不可用（503）；尚无离线记录，请联网打开这本书')

    // Controls: cache hit on 502 still falls back to cached TOC
    const io5 = baseIo()
    io5.fetchBook.mockResolvedValue({ ...sampleBook })
    io5.fetchChapters.mockRejectedValue(new ApiError(502, 'source_request_failed', null))
    io5.readCachedBook.mockResolvedValue({ key: bookKey(userId, bookId), owner: userId, book: sampleBook, toc: sampleToc })
    const res = await loadBookBootstrap({ owner: userId, bookId, local: undefined, signal: new AbortController().signal }, io5)
    expect(res.offline).toBe(false)
    expect(res.toc.total).toBe(2)
  })

  it('shows safe upstream source/sandbox error in ReaderView on cache miss while rendering cached chapter on cache hit', async () => {
    vi.spyOn(api, 'settings').mockResolvedValue({})
    vi.spyOn(api, 'replaceRules').mockResolvedValue([])
    vi.spyOn(api, 'book').mockResolvedValue({ ...sampleBook })
    vi.spyOn(api, 'chapters').mockResolvedValue(sampleToc)
    vi.spyOn(api, 'progress').mockResolvedValue(sampleProgress)
    vi.spyOn(api, 'content').mockRejectedValue(
      new ApiError(504, 'source_timeout', { error: { code: 'source_timeout', message: 'https://secret-upstream.fixture.invalid/ch1' } }),
    )

    const reader1 = await mountReader()
    await vi.waitFor(() => expect(reader1.querySelector('.reader-state[role="alert"]')).not.toBeNull())
    const alertText = reader1.querySelector('.reader-state[role="alert"]')?.textContent ?? ''
    expect(alertText).not.toContain('当前章节未缓存')
    expect(alertText).not.toContain('请联网后重试')
    expect(alertText).not.toContain('secret-upstream.fixture.invalid')
    expect(alertText).toMatch(/书源请求超时|source_timeout/)

    // Unmount and verify cache-hit fallback remains intact on 502
    app?.unmount()
    app = undefined
    host?.remove()
    host = undefined

    const ctx = chapterContext(sampleBook, 'r1:empty')
    await putChapter(userId, bookId, 0, ctx, sampleContent)
    vi.spyOn(api, 'content').mockRejectedValue(new ApiError(502, 'source_request_failed', null))

    const reader2 = await mountReader()
    await vi.waitFor(() => expect(reader2.querySelector('.chapter-body')?.textContent).toBe('缓存命中正文内容'))
    expect(reader2.querySelector('.reader-state[role="alert"]')).toBeNull()
    expect(reader2.querySelector('.reader-kicker')?.textContent).toContain('离线缓存')
  })
})
