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
async function open(available: boolean) {
  for (const key of ['showModal', 'close'] as const) if (!HTMLDialogElement.prototype[key]) Object.defineProperty(HTMLDialogElement.prototype, key, { configurable: true, value(this: HTMLDialogElement) { this.open = key === 'showModal' } })
  if (!Range.prototype.getBoundingClientRect) Object.defineProperty(Range.prototype, 'getBoundingClientRect', { configurable: true, value: () => new DOMRect(0, 100, 1, 1) })
  await Promise.all([db.books.clear(), db.chapters.clear(), db.positions.clear(), db.preferences.clear()])
  setSession({ access_token: 'fixture', refresh_token: 'fixture', token_type: 'Bearer', expires_in: 900, user: { id: 'owner', username: 'fixture', role: 'user', token_version: 1, created_at: '' } })
  vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unexpected fetch'))))
  vi.spyOn(api, 'book').mockResolvedValue({ id: 'book', book_type: 'online', name: '样书', author: '', active_source_id: 'fixture-source', status: 'unknown', total_chapters: 2, version: 1, created_at: '', updated_at: '' })
  vi.spyOn(api, 'settings').mockResolvedValue({})
  const directory = vi.spyOn(api, 'chapters')
  if (available) directory.mockResolvedValue({ book_id: 'book', source_id: 'fixture-source', total: 2, items: rows })
  else directory.mockRejectedValue(new TypeError('fixture TOC offline'))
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
  button('目录').click()
  await nextTick()
  return host.querySelector<HTMLDialogElement>('#reader-directory')!
}
const button = (label: string) => [...host.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent?.trim() === label)!
afterEach(() => { app?.unmount(); app = undefined; host?.remove(); setSession(null); vi.unstubAllGlobals(); vi.restoreAllMocks() })
describe('TestOPT17DirectoryAvailability', () => {
  it('does_not_claim_zero_chapters_when_only_the_directory_is_unavailable', async () => {
    const dialog = await open(false)
    expect(host.querySelector('.chapter-body')?.textContent).toContain('合成正文')
    expect(dialog.querySelector('.toc-count')?.textContent, 'OPT17_TOC_UNAVAILABLE: keep known total and distinguish unavailable list').toContain('目录暂不可用，已知共 2 章')
    expect(dialog.textContent).not.toContain('没有匹配的章节')
    expect(dialog.querySelectorAll('.virtual-list button')).toHaveLength(0)
  })
  it('continues_to_show_and_filter_a_loaded_directory', async () => {
    const dialog = await open(true)
    expect(dialog.querySelector('.toc-count')?.textContent).toContain('共 2 章')
    expect(dialog.querySelectorAll('.virtual-list button')).toHaveLength(2)
    const input = dialog.querySelector<HTMLInputElement>('input[type="search"]')!
    input.value = '不存在'
    input.dispatchEvent(new Event('input', { bubbles: true }))
    await nextTick()
    expect(dialog.textContent).toContain('没有匹配的章节')
    expect(dialog.querySelector('.toc-count')?.textContent).toContain('匹配 0 / 2 章')
  })
})
