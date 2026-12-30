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

const later: Model<'Chapter'> = { ...row, id: 11, chapter_index: 10, sort_order: 2, title: '高编号可读章', url: 'https://chapter-position.fixture.invalid/eleven' }
const volume: Model<'Chapter'> = { ...row, id: 12, chapter_index: undefined, is_volume: true, sort_order: 1, title: '中间卷名' }
async function openAt(initial: Model<'Progress'>, wanted: number, adjusted: Model<'Progress'> = initial) {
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
  vi.spyOn(api, 'replaceRules').mockResolvedValue([])
  vi.spyOn(api, 'book').mockResolvedValue({
    id: bookId, name: '目录变化样书', book_type: 'online', status: 'unknown', active_source_id: sourceId,
    total_chapters: 2, version: 1,
  } as Model<'Book'>)
  vi.spyOn(api, 'chapters').mockResolvedValue({ book_id: bookId, source_id: sourceId, total: 2, items: [row, volume, later] })
  vi.spyOn(api, 'progress').mockResolvedValueOnce(initial).mockResolvedValue(adjusted)
  const content = vi.spyOn(api, 'content').mockImplementation(async (_book, requested) => {
    const chapter = requested === 10 ? later : (requested === 0 ? row : undefined)
    if (!chapter) throw new Error('本用例的目录里没有这个章节编号')
    return {
      chapter, source_id: sourceId, content: '实际目录可读章节正文。这里保留足够字符校验偏移。', cached: false, word_count: 24, is_overridden: false,
    }
  })
  const save = vi.spyOn(api, 'saveProgress').mockImplementation(async (_book, data, version) =>
    position(data.chapter_index, data.char_offset ?? 0, version + 1, data.chapter_ratio ?? 0))
  vi.spyOn(api, 'bookmarks').mockResolvedValue([{ id: 'bookmark-r1', book_id: bookId, chapter_index: 10, char_offset: 4, chapter_title: later.title, created_at: '' }])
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
  await vi.waitFor(() => expect(content).toHaveBeenCalled())
  expect(content.mock.calls[0]?.[1], 'R1_SPARSE_BOOT: choose an actual readable index').toBe(wanted)
  await vi.waitFor(async () => expect((await db.positions.get(key))?.index).toBe(wanted))
  expect(save).not.toHaveBeenCalled()
  return { local: (await db.positions.get(key))!, key, content, save }

}
afterEach(() => {
  app?.unmount(); host?.remove(); app = undefined; host = undefined
  setSession(null); vi.unstubAllGlobals(); vi.restoreAllMocks()
})


describe('TestR1SparseReaderComposition', () => {
  it('reopens_a_known_high_index_with_its_original_offset', async () => {
    const { local } = await openAt(position(10, 5, 4), 10)
    expect(local).toMatchObject({ index: 10, offset: 5, dirty: false, base: { chapter_index: 10, char_offset: 5, version: 4 } })
  })
  it('ends_at_a_real_last_chapter_for_a_definitely_removed_later_index', async () => {
    const { local } = await openAt(position(99, 5, 4), 10)
    expect(local).toMatchObject({ index: 10, offset: 0, dirty: false, base: { chapter_index: 99, char_offset: 5, version: 4 } })
  })
  it('opens_the_high_bookmark_in_the_real_reader', async () => {
    const { key, content, save } = await openAt(position(0, 2, 4), 0)
    const byLabel = (label: string) => [...host!.querySelectorAll<HTMLButtonElement>('button')].find(button => button.textContent?.trim() === label)
    await vi.waitFor(() => expect(byLabel('设置')?.disabled).toBe(false))
    byLabel('设置')!.click()
    await vi.waitFor(() => expect(byLabel('书签')?.disabled).toBe(false))
    byLabel('书签')!.click()
    await vi.waitFor(() => expect(host?.querySelector('dialog.bookmarks-dialog .virtual-list button')).not.toBeNull())
    host!.querySelector<HTMLButtonElement>('dialog.bookmarks-dialog .virtual-list button')!.click()
    await vi.waitFor(() => expect(byLabel('跳到书签位置')?.disabled).toBe(false))
    // Exercise the real bookmark network path with a cache miss, now that
    // sparse directory neighbors have already been prefetched.
    await vi.waitFor(async () => expect(await db.chapters.get(key + ':10')).toBeDefined())
    await db.chapters.delete(key + ':10')
    const before = content.mock.calls.length
    byLabel('跳到书签位置')!.click()
    await vi.waitFor(() => expect(content.mock.calls.slice(before).some(call => call[1] === 10)).toBe(true))
    await vi.waitFor(async () => expect((await db.positions.get(key))?.index).toBe(10))
    await vi.waitFor(() => expect(save.mock.calls.some(call => call[1].chapter_index === 10)).toBe(true))
  })
})
