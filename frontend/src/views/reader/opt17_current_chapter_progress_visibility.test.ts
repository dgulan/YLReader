import 'fake-indexeddb/auto'
import { createApp, h, nextTick, type App } from 'vue'
import { createPinia } from 'pinia'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { setSession, type Model } from '@/api/client'
import { api } from '@/api/reader'
import { bookKey, db, deleteChapter } from '@/db/chapters'
import ReaderView from './ReaderView.vue'

let app: App | undefined
let host: HTMLDivElement
const rows: Model<'Chapter'>[] = Array.from({ length: 2 }, (_, i) => ({
  id: i + 1, chapter_index: i, sort_order: i, title: '第' + (i + 1) + '章', normalized_title: 'n:' + (i + 1),
  url: 'https://chapters.fixture.invalid/' + i, word_count: 4, is_volume: false, is_overridden: false,
}))
function body(i: number): Model<'ChapterContent'> {
  return { chapter: rows[i]!, source_id: 'fixture-source', content: '合成正文', cached: false, word_count: 4, is_overridden: false,
    prev_chapter_index: i > 0 ? i - 1 : undefined, next_chapter_index: i < 1 ? i + 1 : undefined }
}
async function open() {
  for (const key of ['showModal', 'close'] as const) if (!HTMLDialogElement.prototype[key]) Object.defineProperty(HTMLDialogElement.prototype, key, { configurable: true, value(this: HTMLDialogElement) { this.open = key === 'showModal' } })
  if (!Range.prototype.getBoundingClientRect) Object.defineProperty(Range.prototype, 'getBoundingClientRect', { configurable: true, value: () => new DOMRect(0, 100, 1, 1) })
  await Promise.all([db.books.clear(), db.chapters.clear(), db.positions.clear(), db.preferences.clear()])
  setSession({ access_token: 'fixture', refresh_token: 'fixture', token_type: 'Bearer', expires_in: 900, user: { id: 'owner', username: 'fixture', role: 'user', token_version: 1, created_at: '' } })
  vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unexpected fetch'))))
  vi.spyOn(api, 'book').mockResolvedValue({ id: 'book', book_type: 'online', name: '样书', author: '', active_source_id: 'fixture-source', status: 'unknown', total_chapters: 2, version: 1, created_at: '', updated_at: '' })
  vi.spyOn(api, 'settings').mockResolvedValue({})
  vi.spyOn(api, 'replaceRules').mockResolvedValue([])
  vi.spyOn(api, 'chapters').mockResolvedValue({ book_id: 'book', source_id: 'fixture-source', total: 2, items: rows })
  vi.spyOn(api, 'progress').mockResolvedValue({ book_id: 'book', chapter_index: 0, char_offset: 0, chapter_ratio: 0, version: 1 })
  vi.spyOn(api, 'saveProgress').mockImplementation(async (book, value, version) => ({ book_id: book, chapter_index: value.chapter_index, char_offset: value.char_offset, chapter_ratio: value.chapter_ratio ?? 0, version: version + 1 }))
  const fetchChapter = vi.spyOn(api, 'content').mockImplementation(async (_book, i) => body(i))
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { path: '/reader/:bookId', component: ReaderView },
    { path: '/bookshelf', component: { render: () => h('div') } },
  ] })
  await router.push('/reader/book')
  host = document.createElement('div')
  document.body.append(host)
  app = createApp({ render: () => h(RouterView) }); app.use(createPinia()).use(router); app.mount(host)
  await vi.waitFor(() => {
    expect(host.querySelector('.reader-viewport')?.getAttribute('aria-busy')).toBe('false')
    expect(host.querySelector('[role="progressbar"]')?.getAttribute('aria-valuenow')).toBe('100')
    expect(fetchChapter.mock.calls.some(call => call[1] === 1)).toBe(true)
  })
  await vi.waitFor(async () => expect(await db.positions.get(bookKey('owner', 'book'))).toBeDefined())
  return fetchChapter
}
const button = (label: string) => [...host.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent?.trim() === label)!
afterEach(() => { app?.unmount(); app = undefined; host?.remove(); setSession(null); vi.unstubAllGlobals(); vi.restoreAllMocks() })
describe('TestOPT17CurrentChapterProgressVisibility', () => {
  it('hides_the_previous_percentage_while_the_next_chapter_loads', async () => {
    const read = await open()
    // Exercise actual network loading/error with a genuine cache miss.
    await vi.waitFor(async () => expect(await db.chapters.get(bookKey('owner', 'book') + ':1')).toBeDefined())
    await deleteChapter('owner', 'book', 1)
    let finish!: (value: Model<'ChapterContent'>) => void
    read.mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    button('下一章').click()
    await vi.waitFor(() => expect(finish).toBeTypeOf('function'))
    await nextTick()
    const trackWhileWaiting = host.querySelector('.reader-chapter-track')
    const percentWhileWaiting = host.querySelector('.reader-progress')?.textContent
    finish(body(1))
    await vi.waitFor(() => expect(host.querySelector('.reader-article h1')?.textContent).toBe('第2章'))
    await vi.waitFor(() => expect(host.querySelector('.reader-chapter-track')).not.toBeNull())
    expect(trackWhileWaiting, 'OPT17_CHAPTER_PROGRESS: last chapter percent must not be shown under a new loading screen').toBeNull()
    expect(percentWhileWaiting).not.toContain('%')
  })
  it('keeps_an_error_from_looking_like_a_completed_chapter', async () => {
    const read = await open()
    // Exercise actual network loading/error with a genuine cache miss.
    await vi.waitFor(async () => expect(await db.chapters.get(bookKey('owner', 'book') + ':1')).toBeDefined())
    await deleteChapter('owner', 'book', 1)
    read.mockRejectedValueOnce(new Error('fixture chapter unavailable'))
    button('下一章').click()
    await vi.waitFor(() => expect(host.querySelector('.reader-state')?.textContent ?? '').toContain('fixture chapter unavailable'))
    expect(host.querySelector('.reader-chapter-track'), 'OPT17_CHAPTER_PROGRESS: stale track under an error').toBeNull()
    expect(host.querySelector('.reader-progress')?.textContent).not.toContain('%')
    expect(button('重新加载').disabled).toBe(false)
  })
  it('keeps_the_accessible_chapter_track_when_the_body_is_ready', async () => {
    await open(); await nextTick()
    expect(host.querySelector('.reader-chapter-track')?.getAttribute('aria-label')).toBe('本章阅读进度')
    expect(host.querySelector('.reader-progress')?.textContent).toBe('阅读进度 100%')
  })
})
