import 'fake-indexeddb/auto'
import { createApp, h, type App } from 'vue'
import { createPinia } from 'pinia'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { setSession, type Model } from '@/api/client'
import { api } from '@/api/reader'
import { bookKey, db } from '@/db/chapters'
import ReaderView from './ReaderView.vue'

let app: App | undefined
let host: HTMLDivElement | undefined
const owner = 'fixture-reader'
const bookId = 'fixture-book'
const sourceId = 'fixture-source'
const row: Model<'Chapter'> = {
  id: 1, chapter_index: 0, is_volume: false, is_overridden: false, normalized_title: 'n:1', sort_order: 0,
  title: '当前可读章', url: 'https://chapter-position.fixture.invalid/one', word_count: 12,
}
const position = (index: number, offset: number, version: number, ratio = 0): Model<'Progress'> =>
  ({ book_id: bookId, chapter_index: index, char_offset: offset, chapter_ratio: ratio, version })

async function openAt(initial: Model<'Progress'>, adjusted: Model<'Progress'> = initial) {
  for (const name of ['showModal', 'close'] as const) {
    if (!HTMLDialogElement.prototype[name]) Object.defineProperty(HTMLDialogElement.prototype, name, {
      configurable: true, value(this: HTMLDialogElement) { this.open = name === 'showModal' },
    })
  }
  if (!Range.prototype.getBoundingClientRect) Object.defineProperty(Range.prototype, 'getBoundingClientRect', {
    configurable: true, value: () => new DOMRect(0, 100, 1, 1),
  })
  await db.open()
  await Promise.all([db.books.clear(), db.chapters.clear(), db.positions.clear(), db.preferences.clear()])
  setSession({ access_token: 'fixture-a', refresh_token: 'fixture-r', token_type: 'Bearer', expires_in: 600,
    user: { id: owner, username: 'reader', role: 'user', token_version: 1, created_at: '' } })
  vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unexpected fetch'))))
  vi.spyOn(api, 'settings').mockResolvedValue({})
  vi.spyOn(api, 'book').mockResolvedValue({
    id: bookId, name: '目录变化样书', book_type: 'online', status: 'unknown', active_source_id: sourceId,
    total_chapters: 1, version: 1,
  } as Model<'Book'>)
  vi.spyOn(api, 'chapters').mockResolvedValue({ book_id: bookId, source_id: sourceId, total: 1, items: [row] })
  vi.spyOn(api, 'progress').mockResolvedValueOnce(initial).mockResolvedValue(adjusted)
  const content = vi.spyOn(api, 'content').mockResolvedValue({
    chapter: row, source_id: sourceId, content: '真正存在的这一章的正文。', cached: false, word_count: 12, is_overridden: false,
  })
  const save = vi.spyOn(api, 'saveProgress')
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { path: '/bookshelf', name: 'bookshelf', component: { render: () => h('div') } },
    { path: '/reader/:bookId', name: 'reader', component: ReaderView },
  ] })
  await router.push('/reader/' + bookId)
  host = document.createElement('div')
  document.body.append(host)
  app = createApp({ render: () => h(RouterView) })
  app.use(createPinia()).use(router).mount(host)
  const key = bookKey(owner, bookId)
  await vi.waitFor(async () => expect(await db.positions.get(key)).toBeDefined())
  expect(content.mock.calls.every(call => call[1] === 0)).toBe(true)
  expect(save).not.toHaveBeenCalled()
  return (await db.positions.get(key))!
}
afterEach(() => {
  app?.unmount(); host?.remove(); app = undefined; host = undefined
  setSession(null); vi.unstubAllGlobals(); vi.restoreAllMocks()
})

describe('TestOPT16FallbackChapterOffset', () => {
  it('opens_fallback_at_first_character_for_old_clean_progress', async () => {
    const local = await openAt(position(6, 5, 4))
    expect(local.offset, 'OPT16_FALLBACK_CHAPTER_OFFSET: applied unavailable chapter offset').toBe(0)
    expect(local).toMatchObject({ index: 0, dirty: false, base: { chapter_index: 6, char_offset: 5, version: 4 } })
  })
  it('uses_start_for_deferred_readback_that_no_longer_matches_catalogue', async () => {
    const local = await openAt(position(0, 0, 4, .5), position(8, 7, 5))
    expect(local.offset, 'OPT16_FALLBACK_CHAPTER_OFFSET: applied deferred position from different chapter').toBe(0)
    expect(local).toMatchObject({ index: 0, dirty: false, base: { chapter_index: 8, char_offset: 7, version: 5 } })
  })
  it('keeps_saved_offset_for_same_chapter_control', async () => {
    const local = await openAt(position(0, 3, 4))
    expect(local).toMatchObject({ index: 0, offset: 3, dirty: false, base: { chapter_index: 0, char_offset: 3, version: 4 } })
  })
})
