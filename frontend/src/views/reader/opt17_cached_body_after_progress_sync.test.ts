import 'fake-indexeddb/auto'
import { createApp, h, nextTick, type App } from 'vue'
import { createPinia } from 'pinia'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { api } from '@/api/reader'
import { ApiError, setSession, type Model } from '@/api/client'
import { bookKey, chapterContext, db, putChapter } from '@/db/chapters'
import ReaderView from './ReaderView.vue'

let app: App | undefined
let host: HTMLDivElement
const owner = 'fixture-owner', id = 'fixture-book', source = 'fixture-source'
const book: Model<'Book'> = { id, book_type: 'online', name: '样书', author: '', active_source_id: source, status: 'unknown', total_chapters: 1, version: 1, created_at: '', updated_at: '' }
const chapter: Model<'Chapter'> = { id: 1, chapter_index: 0, sort_order: 0, title: '第一章', normalized_title: 'n:1', url: 'https://chapter.fixture.invalid/book', word_count: 4, is_volume: false, is_overridden: false }
const body: Model<'ChapterContent'> = { chapter, source_id: source, cached: false, word_count: 4, is_overridden: false, content: '本机正文' }
const progress: Model<'Progress'> = { book_id: id, chapter_index: 0, char_offset: 0, chapter_ratio: 0, version: 3 }
async function open(fallback: boolean) {
  for (const key of ['showModal', 'close'] as const) if (!HTMLDialogElement.prototype[key]) Object.defineProperty(HTMLDialogElement.prototype, key, { configurable: true, value(this: HTMLDialogElement) { this.open = key === 'showModal' } })
  if (!Range.prototype.getBoundingClientRect) Object.defineProperty(Range.prototype, 'getBoundingClientRect', { configurable: true, value: () => new DOMRect(0, 100, 1, 1) })
  await Promise.all([db.books.clear(), db.chapters.clear(), db.positions.clear(), db.preferences.clear()])
  setSession({ access_token: 'fixture', refresh_token: 'fixture', token_type: 'Bearer', expires_in: 900, user: { id: owner, username: 'fixture', role: 'user', token_version: 1, created_at: '' } })
  const key = bookKey(owner, id)
  if (fallback) await putChapter(owner, id, 0, chapterContext(book, 'r1:empty'), body)
  await db.positions.put({ owner, key, base: progress, index: 0, offset: 0, dirty: true })
  vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unexpected fetch'))))
  vi.spyOn(api, 'book').mockResolvedValue(book)
  vi.spyOn(api, 'settings').mockResolvedValue({})
  vi.spyOn(api, 'replaceRules').mockResolvedValue([])
  vi.spyOn(api, 'chapters').mockResolvedValue({ book_id: id, source_id: source, total: 1, items: [chapter] })
  vi.spyOn(api, 'progress').mockResolvedValue(progress)
  const content = vi.spyOn(api, 'content')
  if (fallback) content.mockRejectedValueOnce(new ApiError(502, 'source_request_failed', null))
  content.mockResolvedValue({ ...body, content: '联网正文' })
  let accept!: (value: Model<'Progress'>) => void
  const save = vi.spyOn(api, 'saveProgress').mockImplementationOnce(() => new Promise(resolve => { accept = resolve }))
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/reader/:bookId', component: ReaderView }, { path: '/bookshelf', component: { render: () => h('div') } }] })
  await router.push('/reader/' + id)
  host = document.createElement('div')
  document.body.append(host)
  app = createApp({ render: () => h(RouterView) }); app.use(createPinia()).use(router); app.mount(host)
  await vi.waitFor(() => expect(save).toHaveBeenCalledTimes(1))
  return async () => {
    accept({ ...progress, version: 4 })
    await vi.waitFor(async () => expect(await db.positions.get(key)).toMatchObject({ base: { version: 4 }, dirty: false }))
    await nextTick()
  }
}
const kicker = () => host.querySelector('.reader-kicker')?.textContent
afterEach(() => { app?.unmount(); app = undefined; host?.remove(); setSession(null); vi.unstubAllGlobals(); vi.restoreAllMocks() })
describe('TestOPT17CachedBodyAfterProgressSync', () => {
  it('keeps_local_content_identity_after_remote_progress_write_succeeds', async () => {
    const complete = await open(true)
    expect(kicker()).toContain('离线缓存')
    await complete()
    expect(kicker(), 'OPT17_CACHED_PROVENANCE: accepted progress does not refetch current chapter').toContain('离线缓存')
    expect(host.querySelector('.chapter-body')?.textContent).toBe('本机正文')
    expect(host.querySelector('.reader-status')?.textContent).toContain('进度已同步')
  })
  it('continues_to_show_online_content_as_online', async () => {
    const complete = await open(false); await complete()
    expect(kicker()).toContain('正文')
    expect(kicker()).not.toContain('离线缓存')
    expect(host.querySelector('.chapter-body')?.textContent).toBe('联网正文')
  })
})
