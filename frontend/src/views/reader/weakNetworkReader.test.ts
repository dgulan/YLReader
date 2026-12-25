import 'fake-indexeddb/auto'
import { createApp, h, type App } from 'vue'
import { createPinia } from 'pinia'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { afterEach, expect, it, vi } from 'vitest'
import { api } from '@/api/reader'
import { setSession, type Model } from '@/api/client'
import { bookKey, chapterContext, db, putChapter } from '@/db/chapters'
import ReaderView from './ReaderView.vue'
const owner = 'weak-fixture-owner', id = 'weak-fixture-book', source = 'weak-fixture-source'
const book: Model<'Book'> = { id, book_type: 'online', name: '合成书', author: '', active_source_id: source, status: 'unknown', total_chapters: 1, version: 1, created_at: '', updated_at: '' }
const chapter: Model<'Chapter'> = { id: 1, chapter_index: 0, sort_order: 0, title: '第一章', normalized_title: 'n:1', url: 'https://fixture.invalid/1', word_count: 4, is_volume: false, is_overridden: false }
const body: Model<'ChapterContent'> = { chapter, source_id: source, cached: false, word_count: 4, is_overridden: false, content: '本机正文' }
const toc: Model<'ChapterList'> = { book_id: id, source_id: source, total: 1, items: [chapter] }
const progress: Model<'Progress'> = { book_id: id, chapter_index: 0, char_offset: 0, chapter_ratio: 0, version: 3 }
let app: App | undefined, host: HTMLDivElement
const pending = <T>() => new Promise<T>(() => {})
async function mount(cache: boolean, bootHangs: boolean) {
  for (const key of ['showModal', 'close'] as const) if (!HTMLDialogElement.prototype[key]) Object.defineProperty(HTMLDialogElement.prototype, key, { configurable: true, value(this: HTMLDialogElement) { this.open = key === 'showModal' } })
  if (!Range.prototype.getBoundingClientRect) Object.defineProperty(Range.prototype, 'getBoundingClientRect', { configurable: true, value: () => new DOMRect(0, 100, 1, 1) })
  await Promise.all([db.books.clear(), db.chapters.clear(), db.positions.clear(), db.preferences.clear()])
  setSession({ access_token: 'synthetic', user: { id: owner, username: owner, role: 'user', created_at: '' } })
  if (cache) {
    const key = bookKey(owner, id)
    await db.books.put({ key, owner, book, toc })
    await db.positions.put({ key, owner, base: progress, index: 0, offset: 0, dirty: false })
    await putChapter(owner, id, 0, chapterContext(book), body)
  }
  vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unexpected fetch'))))
  vi.spyOn(api, 'settings').mockImplementation(() => pending())
  const metadata = vi.spyOn(api, 'book').mockImplementation(() => bootHangs ? pending() : Promise.resolve(book))
  const catalog = vi.spyOn(api, 'chapters').mockImplementation(() => bootHangs ? pending() : Promise.resolve(toc))
  const position = vi.spyOn(api, 'progress').mockImplementation(() => bootHangs ? pending() : Promise.resolve(progress))
  const content = vi.spyOn(api, 'content').mockImplementation(() => pending())
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/reader/:bookId', component: ReaderView }, { path: '/bookshelf', component: { render: () => h('div') } }] })
  await router.push('/reader/' + id)
  host = document.createElement('div'); document.body.append(host)
  app = createApp({ render: () => h(RouterView) }); app.use(createPinia()).use(router); app.mount(host)
  return { metadata, catalog, position, content }
}
afterEach(() => { app?.unmount(); app = undefined; host?.remove(); setSession(null); vi.unstubAllGlobals(); vi.restoreAllMocks() })
it('opens a cached chapter within the short budget despite hung bootstrap and cloud settings', async () => {
  const calls = await mount(true, true)
  await vi.waitFor(() => { expect(host.querySelector('.chapter-body')?.textContent).toBe('本机正文'); expect(host.querySelector('.reader-viewport')?.getAttribute('aria-busy')).toBe('false') }, { timeout: 8500, interval: 100 })
  expect(host.querySelector('.reader-kicker')?.textContent).toContain('离线缓存')
  expect(host.textContent).not.toContain('正在翻开这一页…')
  expect(host.querySelector('.reader-viewport')?.getAttribute('aria-busy')).toBe('false')
  expect(calls.content).not.toHaveBeenCalled()
  expect(calls.metadata.mock.calls[0]?.[1]?.aborted).toBe(true)
  expect(calls.catalog.mock.calls[0]?.[3]?.aborted).toBe(true)
  expect(calls.position.mock.calls[0]?.[1]?.aborted).toBe(true)
}, 12000)
it('ends a hung uncached bootstrap with a real retry button, without waiting for cloud settings', async () => {
  const calls = await mount(false, true)
  await vi.waitFor(() => expect(host.querySelector('.reader-error-actions button')?.textContent).toBe('重新加载'), { timeout: 17500, interval: 100 })
  expect(host.textContent).not.toContain('正在翻开这一页…')
  expect(host.querySelector('.reader-viewport')?.getAttribute('aria-busy')).toBe('false')
  expect(calls.content).not.toHaveBeenCalled()
}, 21000)
it('bounds a hung content request and falls back to the matching cache', async () => {
  const calls = await mount(true, false)
  await vi.waitFor(() => { expect(host.querySelector('.chapter-body')?.textContent).toBe('本机正文'); expect(host.querySelector('.reader-viewport')?.getAttribute('aria-busy')).toBe('false') }, { timeout: 8500, interval: 100 })
  expect(host.querySelector('.reader-viewport')?.getAttribute('aria-busy')).toBe('false')
  expect(calls.content.mock.calls[0]?.[2]?.aborted).toBe(true)
}, 12000)
