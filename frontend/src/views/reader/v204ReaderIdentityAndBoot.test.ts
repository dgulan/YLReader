import 'fake-indexeddb/auto'
import { createApp, effectScope, h, nextTick, ref } from 'vue'
import { createPinia } from 'pinia'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { api } from '@/api/reader'
import { ApiError, setSession, type Model } from '@/api/client'
import { bookKey, chapterContext, db, putChapter } from '@/db/chapters'
import { useBookmarks } from './bookmarks'
import ChapterOverrideDialog from './ChapterOverrideDialog.vue'
import ReaderView from './ReaderView.vue'

const visible = vi.hoisted(() => ({ offset: 0 }))
vi.mock('./position', async actual => {
  const real = await actual<typeof import('./position')>()
  return { ...real, visibleOffset: () => visible.offset }
})

const owner = 'v204-owner'
const bookId = 'v204-book'
const sourceA = '00000000-0000-0000-0000-0000000000a1'
const sourceB = '00000000-0000-0000-0000-0000000000b2'
const key = bookKey(owner, bookId)

let app: ReturnType<typeof createApp> | undefined
let host: HTMLDivElement | undefined

afterEach(async () => {
  app?.unmount()
  app = undefined
  host?.remove()
  host = undefined
  setSession(null)
  vi.useRealTimers()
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
    name: 'v204测试书',
    book_type: 'online',
    status: 'unknown',
    active_source_id: sourceA,
    total_chapters: 3,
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
    updated_at: '2026-12-30T00:00:00Z',
  } as Model<'Progress'>
}

function mkContent(
  chapter: Model<'Chapter'>,
  text: string,
  total: number,
  extra: Partial<Model<'ChapterContent'>> = {},
): Model<'ChapterContent'> {
  const idx = chapter.chapter_index ?? 0
  return {
    chapter,
    source_id: sourceA,
    source_version: 1,
    cached: false,
    is_overridden: false,
    word_count: text.length,
    content: text,
    prev_chapter_index: idx > 0 ? idx - 1 : null,
    next_chapter_index: idx + 1 < total ? idx + 1 : null,
    ...extra,
  }
}

async function mountReader() {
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

describe('v2.0.4 Batch 4 fixes (#6 chapter identity & #7 boot failure recovery)', () => {
  it('#6a: offline scroll preserves draft chapter identity, relocates on reconnect, and refreshes next/prev links', async () => {
    const chA = mkChapter(0, '第一章A', 'https://fixture.invalid/c/a')
    const chB = mkChapter(1, '第二章B', 'https://fixture.invalid/c/b')
    const chC = mkChapter(2, '第三章C', 'https://fixture.invalid/c/c')
    const tocCached: Model<'ChapterList'> = { book_id: bookId, source_id: sourceA, source_version: 1, total: 3, items: [chA, chB, chC] }

    const chNotice = mkChapter(1, '公告', 'https://fixture.invalid/c/notice')
    const chBShifted = mkChapter(2, '第二章B', 'https://fixture.invalid/c/b')
    const chCShifted = mkChapter(3, '第三章C', 'https://fixture.invalid/c/c')
    const tocLive: Model<'ChapterList'> = { book_id: bookId, source_id: sourceA, source_version: 2, total: 4, items: [chA, chNotice, chBShifted, chCShifted] }

    const book = mkBook()
    const base = mkProgress(0, 0, 1)
    const bodyB = '第二章B缓存正文内容很长足够定位偏移量用于滚动测试验证'

    await db.books.put({ key, owner, book, toc: tocCached, rulesVersion: 'r1:empty' })
    await putChapter(owner, bookId, 1, chapterContext(book, 'r1:empty'), mkContent(chB, bodyB, 3))
    await db.positions.put({
      key,
      owner,
      base,
      index: 1,
      offset: 5,
      dirty: true,
      writer: 'prior-tab',
      chapter: { sourceId: sourceA, url: chB.url, title: chB.title, normalizedTitle: chB.normalized_title },
    })

    vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unexpected fetch'))))
    vi.spyOn(api, 'settings').mockResolvedValue({ reader_theme: 'day' } as Model<'Settings'>)
    vi.spyOn(api, 'book').mockResolvedValue(book)
    const chaptersSpy = vi.spyOn(api, 'chapters')
      .mockRejectedValueOnce(new TypeError('offline toc'))
      .mockResolvedValueOnce(tocLive)
    vi.spyOn(api, 'progress').mockResolvedValue(base)
    vi.spyOn(api, 'replaceRules').mockResolvedValue([])
    const contentSpy = vi.spyOn(api, 'content')
      .mockRejectedValueOnce(new TypeError('offline content'))
      .mockResolvedValue(mkContent(chCShifted, '第三章C正文内容', 4))
    const saveSpy = vi.spyOn(api, 'saveProgress').mockImplementation(async (_id, payload, version) =>
      mkProgress(payload.chapter_index, payload.char_offset, version + 1),
    )

    await mountReader()
    await vi.waitFor(() => expect(host!.textContent).toContain(bodyB))
    expect(saveSpy).not.toHaveBeenCalled()

    // Scroll while offline (needsLiveDirectoryVerify is true): preservedDraftChapter must NOT be cleared.
    visible.offset = 12
    const viewport = host!.querySelector<HTMLElement>('.reader-viewport')!
    viewport.dispatchEvent(new Event('scroll'))
    await new Promise(resolve => setTimeout(resolve, 650))
    expect(saveSpy).not.toHaveBeenCalled()

    // Reconnect: live TOC has an inserted notice chapter, shifting chB from index 1 -> 2.
    window.dispatchEvent(new Event('online'))
    await vi.waitFor(() => expect(saveSpy).toHaveBeenCalledTimes(1))
    expect(chaptersSpy).toHaveBeenCalledTimes(2)
    expect(saveSpy).toHaveBeenCalledWith(
      bookId,
      expect.objectContaining({
        chapter_index: 2,
        char_offset: 12,
        source_id: sourceA,
        chapter_url: chB.url,
      }),
      1,
      expect.any(AbortSignal),
    )

    // After relocation, clicking "下一章" must open chapter 3 (C), NOT chapter 2 (B again).
    const nextBtn = Array.from(host!.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent?.includes('下一章'))!
    expect(nextBtn.disabled).toBe(false)
    nextBtn.click()
    await vi.waitFor(() => expect(host!.textContent).toContain('第三章C正文内容'))
    expect(contentSpy).toHaveBeenCalledWith(bookId, 3, expect.any(AbortSignal), undefined)
  })

  it('#6b: keepMine receiving 409 chapter_identity_mismatch pauses sync instead of overwriting new source', async () => {
    const ch0 = mkChapter(0, '第一章', 'https://fixture.invalid/s1/0')
    const ch1 = mkChapter(1, '第二章', 'https://fixture.invalid/s1/1')
    const toc: Model<'ChapterList'> = { book_id: bookId, source_id: sourceA, source_version: 1, total: 2, items: [ch0, ch1] }
    const book = mkBook({ total_chapters: 2 })
    const body0 = '第一章正文内容足够长用于测试进度冲突与换源拒绝保护逻辑'

    vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unexpected fetch'))))
    vi.spyOn(api, 'settings').mockResolvedValue({ reader_theme: 'day' } as Model<'Settings'>)
    vi.spyOn(api, 'book').mockResolvedValue(book)
    vi.spyOn(api, 'chapters').mockResolvedValue(toc)
    vi.spyOn(api, 'progress').mockResolvedValue(mkProgress(0, 0, 1))
    vi.spyOn(api, 'replaceRules').mockResolvedValue([])
    vi.spyOn(api, 'content').mockResolvedValue(mkContent(ch0, body0, 2))

    const remoteConflict = mkProgress(1, 0, 2)
    const saveSpy = vi.spyOn(api, 'saveProgress')
      .mockRejectedValueOnce(new ApiError(409, 'progress_conflict', { error: { code: 'progress_conflict', details: { current: remoteConflict } } }))
      .mockRejectedValueOnce(new ApiError(409, 'chapter_identity_mismatch', { error: { code: 'chapter_identity_mismatch' } }))

    await mountReader()
    await vi.waitFor(() => expect(host!.textContent).toContain(body0))

    visible.offset = 10
    host!.querySelector<HTMLElement>('.reader-viewport')!.dispatchEvent(new Event('scroll'))
    await new Promise(resolve => setTimeout(resolve, 650))
    await vi.waitFor(() => expect(host!.textContent).toContain('保留本机位置'))

    const keepBtn = Array.from(host!.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent?.includes('保留本机位置'))!
    keepBtn.click()

    await vi.waitFor(() => expect(host!.textContent).toContain('章节目录或书源已变动，请刷新目录后重试'))
    expect(saveSpy).toHaveBeenCalledTimes(2)
    expect(saveSpy).toHaveBeenLastCalledWith(
      bookId,
      expect.objectContaining({
        chapter_index: 0,
        source_id: sourceA,
        chapter_url: ch0.url,
      }),
      2,
      expect.any(AbortSignal),
    )
    expect(host!.textContent).toContain('目录待确认，已暂停保存进度')
    // Must not show ambiguous "保存结果待确认" banner for definite 409 identity mismatch.
    expect(host!.textContent).not.toContain('保存结果待确认')
  })

  it('#6c: bookmark and chapter override writes forward chapter identity and surface 409 chapter_identity_mismatch', async () => {
    prepareDOM()
    setSession({ user: { id: owner, username: owner, role: 'user', created_at: '' } })

    // 1. useBookmarks distinguishes 409 chapter_identity_mismatch from duplicate bookmark 409.
    const createBmSpy = vi.spyOn(api, 'createBookmark')
      .mockRejectedValueOnce(new ApiError(409, 'chapter_identity_mismatch', { error: { code: 'chapter_identity_mismatch' } }))
      .mockRejectedValueOnce(new ApiError(409, 'conflict', { error: { code: 'conflict' } }))

    const scope = effectScope()
    const bm = scope.run(() => useBookmarks(ref(bookId)))!
    expect(await bm.create({ chapter_index: 1, char_offset: 3, chapter_title: '第二章', source_id: sourceA, chapter_url: 'https://fixture.invalid/c/1' })).toBe(false)
    expect(bm.error.value).toBe('章节目录或书源已变动，请刷新目录后重试')
    expect(createBmSpy).toHaveBeenCalledWith(bookId, expect.objectContaining({
      source_id: sourceA,
      chapter_url: 'https://fixture.invalid/c/1',
    }))
    expect(await bm.create({ chapter_index: 1, char_offset: 3, chapter_title: '第二章' })).toBe(false)
    expect(bm.error.value).toBe('此位置已有书签，备注未覆盖，请查看已有书签')
    scope.stop()

    // 2. ChapterOverrideDialog forwards active_source_id + active_chapter_url and clears fence on 409 mismatch.
    vi.spyOn(api, 'sources').mockResolvedValue({
      items: [{
        id: sourceB,
        book_source_url: 'https://b.invalid',
        book_source_name: '备源B',
        book_source_group: '',
        book_source_type: 0,
        enabled: true,
        weight: 0,
        failure_count: 0,
        rules: {},
        version: 1,
        created_at: '2026-12-30T00:00:00Z',
        updated_at: '2026-12-30T00:00:00Z',
      }],
      total: 1,
      page: 1,
      page_size: 20,
    })
    const overrideSpy = vi.spyOn(api, 'setChapterOverride')
      .mockRejectedValueOnce(new ApiError(409, 'chapter_identity_mismatch', { error: { code: 'chapter_identity_mismatch' } }))

    host = document.createElement('div')
    document.body.append(host)
    let dialogRef: InstanceType<typeof ChapterOverrideDialog> | null = null
    app = createApp({
      render: () => h(ChapterOverrideDialog, {
        ref: (el: unknown) => { dialogRef = el as InstanceType<typeof ChapterOverrideDialog> | null },
        bookId,
        chapterIndex: 1,
        chapterTitle: '第二章',
        isOverridden: false,
        activeSourceId: sourceA,
        activeChapterUrl: 'https://fixture.invalid/c/1',
      }),
    })
    app.mount(host)
    await dialogRef!.open()
    await nextTick()

    const urlInput = host.querySelector<HTMLInputElement>('input[type="url"], input[type="text"], input')!
    urlInput.value = 'https://b.invalid/ch/1'
    urlInput.dispatchEvent(new Event('input'))
    await nextTick()

    const form = host.querySelector<HTMLFormElement>('form')!
    form.dispatchEvent(new Event('submit', { cancelable: true }))

    await vi.waitFor(() => expect(overrideSpy).toHaveBeenCalledTimes(1))
    expect(overrideSpy).toHaveBeenCalledWith(
      bookId,
      1,
      expect.objectContaining({
        chapter_url: 'https://b.invalid/ch/1',
        active_source_id: sourceA,
        active_chapter_url: 'https://fixture.invalid/c/1',
      }),
      expect.any(AbortSignal),
    )
    await vi.waitFor(() => expect(host!.textContent).toContain('章节目录或书源已变动，请刷新目录后重试'))
    expect(host!.textContent).not.toContain('操作结果未确认')
  })

  it('#7: when initial chapter fails to load in boot(), selecting another chapter from TOC drawer still opens it', async () => {
    const ch0 = mkChapter(0, '损坏的第一章', 'https://fixture.invalid/c/0')
    const ch1 = mkChapter(1, '正常的第二章', 'https://fixture.invalid/c/1')
    const toc: Model<'ChapterList'> = { book_id: bookId, source_id: sourceA, source_version: 1, total: 2, items: [ch0, ch1] }
    const book = mkBook({ total_chapters: 2 })

    vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unexpected fetch'))))
    vi.spyOn(api, 'settings').mockResolvedValue({ reader_theme: 'day' } as Model<'Settings'>)
    vi.spyOn(api, 'book').mockResolvedValue(book)
    vi.spyOn(api, 'chapters').mockResolvedValue(toc)
    vi.spyOn(api, 'progress').mockResolvedValue(mkProgress(0, 0, 1))
    vi.spyOn(api, 'replaceRules').mockResolvedValue([])
    const contentSpy = vi.spyOn(api, 'content')
      .mockRejectedValueOnce(new ApiError(502, 'source_request_failed', 'upstream 502'))
      .mockResolvedValueOnce(mkContent(ch1, '第二章正常加载的正文内容', 2))
    const saveSpy = vi.spyOn(api, 'saveProgress').mockResolvedValue(mkProgress(1, 0, 2))

    await mountReader()
    await vi.waitFor(() => expect(host!.textContent).toContain('书源请求失败，请稍后重试'))
    expect(contentSpy).toHaveBeenCalledTimes(1)
    expect(contentSpy).toHaveBeenCalledWith(bookId, 0, expect.any(AbortSignal), false)

    // Open TOC drawer and click chapter 1.
    const tocBtn = host!.querySelector<HTMLButtonElement>('button[aria-controls="reader-directory"]')!
    expect(tocBtn.disabled).toBe(false)
    tocBtn.click()
    await nextTick()

    const ch1Btn = Array.from(host!.querySelectorAll<HTMLButtonElement>('#reader-directory button[data-row]'))
      .find(b => b.textContent?.includes('正常的第二章'))!
    expect(ch1Btn).toBeTruthy()
    ch1Btn.click()

    await vi.waitFor(() => expect(host!.textContent).toContain('第二章正常加载的正文内容'))
    expect(contentSpy).toHaveBeenCalledWith(bookId, 1, expect.any(AbortSignal), undefined)
    await vi.waitFor(() => expect(saveSpy).toHaveBeenCalledWith(
      bookId,
      expect.objectContaining({
        chapter_index: 1,
        char_offset: 0,
        source_id: sourceA,
        chapter_url: ch1.url,
      }),
      1,
      expect.any(AbortSignal),
    ))
  })
})

it('keeps the adjusted version when the second boot load fails and the reader chooses another chapter', async () => {
  const items = Array.from({ length: 5 }, (_, i) => mkChapter(i, '目录章节' + i, 'https://fixture.invalid/c/' + i))
  const toc = { book_id: bookId, source_id: sourceA, source_version: 1, total: 5, items }
  vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unexpected fetch'))))
  vi.spyOn(api, 'settings').mockResolvedValue({ reader_theme: 'day' } as Model<'Settings'>)
  vi.spyOn(api, 'book').mockResolvedValue(mkBook({ total_chapters: 5 }))
  vi.spyOn(api, 'chapters').mockResolvedValue(toc)
  vi.spyOn(api, 'progress').mockResolvedValueOnce({ ...mkProgress(0, 0, 1), chapter_ratio: 0.5 })
    .mockResolvedValue(mkProgress(1, 20, 2))
  vi.spyOn(api, 'replaceRules').mockResolvedValue([])
  vi.spyOn(api, 'content').mockImplementation(async (_, i) => {
    if (i === 1) throw new ApiError(502, 'source_request_failed', 'upstream 502')
    return mkContent(items[i]!, '章节正文' + i, 5)
  })
  const save = vi.spyOn(api, 'saveProgress').mockResolvedValue(mkProgress(4, 0, 3))
  await mountReader()
  await vi.waitFor(() => expect(host!.textContent).toContain('书源请求失败，请稍后重试'))
  expect(save).not.toHaveBeenCalled()
  host!.querySelector<HTMLButtonElement>('button[aria-controls="reader-directory"]')!.click()
  await nextTick()
  const target = Array.from(host!.querySelectorAll<HTMLButtonElement>('#reader-directory button[data-row]'))
    .find(b => b.textContent?.includes('目录章节4'))!
  target.click()
  await vi.waitFor(() => expect(host!.textContent).toContain('章节正文4'))
  await vi.waitFor(() => expect(save).toHaveBeenCalledWith(
    bookId, expect.objectContaining({ chapter_index: 4, char_offset: 0 }), 2, expect.any(AbortSignal),
  ))
  expect(save).toHaveBeenCalledOnce()
})
