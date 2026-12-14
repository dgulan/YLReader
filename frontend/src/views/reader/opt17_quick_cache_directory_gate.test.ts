import 'fake-indexeddb/auto'
import { createApp, h, nextTick, type App } from 'vue'
import { createPinia } from 'pinia'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { setSession, type Model } from '@/api/client'
import { api } from '@/api/reader'
import { bookKey, db } from '@/db/chapters'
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
async function open(total: number) {
  for (const key of ['showModal', 'close'] as const) if (!HTMLDialogElement.prototype[key]) Object.defineProperty(HTMLDialogElement.prototype, key, { configurable: true, value(this: HTMLDialogElement) { this.open = key === 'showModal' } })
  if (!Range.prototype.getBoundingClientRect) Object.defineProperty(Range.prototype, 'getBoundingClientRect', { configurable: true, value: () => new DOMRect(0, 100, 1, 1) })
  await Promise.all([db.books.clear(), db.chapters.clear(), db.positions.clear(), db.preferences.clear()])
  setSession({ access_token: 'fixture', refresh_token: 'fixture', token_type: 'Bearer', expires_in: 900, user: { id: 'owner', username: 'fixture', role: 'user', token_version: 1, created_at: '' } })
  vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unexpected fetch'))))
  vi.spyOn(api, 'book').mockResolvedValue({ id: 'book', book_type: 'online', name: '样书', author: '', active_source_id: 'fixture-source', status: 'unknown', total_chapters: total, version: 1, created_at: '', updated_at: '' })
  vi.spyOn(api, 'settings').mockResolvedValue({})
  vi.spyOn(api, 'chapters').mockResolvedValue({ book_id: 'book', source_id: 'fixture-source', total, items: total ? rows : [] })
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
  await vi.waitFor(() => expect(host.querySelector('.reader-viewport')?.getAttribute('aria-busy')).toBe('false'))
  await vi.waitFor(() => expect(button('设置').disabled).toBe(false))
  button('设置').click()
  await nextTick()
  return fetchChapter
}
const button = (label: string) => [...host.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent?.trim() === label)!
afterEach(() => { app?.unmount(); app = undefined; host?.remove(); setSession(null); vi.unstubAllGlobals(); vi.restoreAllMocks() })
describe('TestOPT17QuickCacheDirectoryGate', () => {
  it('does_not_offer_cache_actions_when_there_are_no_readable_chapters', async () => {
    const cache = vi.spyOn(api, 'cacheBook')
    await open(0)
    expect(host.textContent).toContain('目录中没有可读章节')
    expect(button('15 章'), 'OPT17_QUICK_CACHE_EMPTY: do not offer an invalid cache interval').toBeUndefined()
    expect(button('50 章')).toBeUndefined()
    expect(button('100 章')).toBeUndefined()
    expect(cache).not.toHaveBeenCalled()
  })
  it('keeps_valid_online_cache_controls_available', async () => {
    await open(2)
    expect(button('15 章').disabled).toBe(false)
    expect(button('50 章').disabled).toBe(false)
    expect(button('100 章').disabled).toBe(false)
  })
})
