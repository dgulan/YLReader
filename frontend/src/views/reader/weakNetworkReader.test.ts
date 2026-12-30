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
async function mount(cache: boolean, bootHangs: boolean, options: {
  catalog?: Model<'ChapterList'>; cachedIndices?: number[]; abort?: 'book' | 'content';
  networkContent?: (index: number) => Promise<Model<'ChapterContent'>>; cachedBody?: Model<'ChapterContent'>;
} = {}) {
  const catalogData = options.catalog ?? toc
  const metadataData = { ...book, total_chapters: catalogData.total }
  const bodyFor = (index: number): Model<'ChapterContent'> => ({
    ...body, chapter: catalogData.items[index]!, content: '本机正文' + (index || ''),
    prev_chapter_index: index > 0 ? index - 1 : null,
    next_chapter_index: index + 1 < catalogData.total ? index + 1 : null,
  })
  for (const key of ['showModal', 'close'] as const) if (!HTMLDialogElement.prototype[key]) Object.defineProperty(HTMLDialogElement.prototype, key, { configurable: true, value(this: HTMLDialogElement) { this.open = key === 'showModal' } })
  if (!Range.prototype.getBoundingClientRect) Object.defineProperty(Range.prototype, 'getBoundingClientRect', { configurable: true, value: () => new DOMRect(0, 100, 1, 1) })
  await Promise.all([db.books.clear(), db.chapters.clear(), db.positions.clear(), db.preferences.clear()])
  setSession({ access_token: 'synthetic', user: { id: owner, username: owner, role: 'user', created_at: '' } })
  if (cache) {
    const key = bookKey(owner, id)
    await db.books.put({ key, owner, book: metadataData, toc: catalogData, rulesVersion: 'r1:empty' })
    await db.positions.put({ key, owner, base: progress, index: 0, offset: 0, dirty: false })
    for (const i of options.cachedIndices ?? [0]) await putChapter(owner, id, i, chapterContext(book, 'r1:empty'), options.cachedBody ?? bodyFor(i))
  }
  vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unexpected fetch'))))
  vi.spyOn(api, 'settings').mockImplementation(() => pending())
  vi.spyOn(api, 'replaceRules').mockImplementation(() => bootHangs ? pending() : Promise.resolve([]))
  const metadata = vi.spyOn(api, 'book').mockImplementation(() => options.abort === 'book' ? Promise.reject(new DOMException('Network interrupted', 'AbortError')) : bootHangs ? pending() : Promise.resolve(metadataData))
  const catalog = vi.spyOn(api, 'chapters').mockImplementation(() => bootHangs ? pending() : Promise.resolve(catalogData))
  const position = vi.spyOn(api, 'progress').mockImplementation(() => bootHangs ? pending() : Promise.resolve(progress))
  vi.spyOn(api, 'saveProgress').mockImplementation(async (_id, value, version) => ({
    ...progress, ...value, version: version + 1,
  }))
  const content = vi.spyOn(api, 'content').mockImplementation((_id, index) =>
    options.abort === 'content' ? Promise.reject(new DOMException('Network interrupted', 'AbortError'))
      : options.networkContent?.(index) ?? pending())
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/reader/:bookId', component: ReaderView }, { path: '/bookshelf', component: { render: () => h('div') } }] })
  await router.push('/reader/' + id)
  host = document.createElement('div'); document.body.append(host)
  app = createApp({ render: () => h(RouterView) }); app.use(createPinia()).use(router); app.mount(host)
  return { metadata, catalog, position, content }
}
afterEach(() => { app?.unmount(); app = undefined; host?.remove(); setSession(null); vi.unstubAllGlobals(); vi.restoreAllMocks() })
it('opens a cached chapter within the short budget despite hung bootstrap and cloud settings', async () => {
  const calls = await mount(true, true)
  await vi.waitFor(() => { expect(host.querySelector('.chapter-body')?.textContent).toBe('本机正文'); expect(host.querySelector('.reader-viewport')?.getAttribute('aria-busy')).toBe('false') }, { timeout: 4500, interval: 100 })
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
it('FM-1 opens current cache before hung network content', async () => {
  const calls = await mount(true, false)
  await vi.waitFor(() => {
    expect(host.querySelector('.chapter-body')?.textContent).toBe('本机正文')
    expect(host.querySelector('.reader-viewport')?.getAttribute('aria-busy')).toBe('false')
  }, { timeout: 1500 })
  expect(calls.content).not.toHaveBeenCalled()
  expect(host.querySelector('.reader-kicker')?.textContent).toContain('离线缓存')
})
it('FM-2 cached chapter flip does not refetch and relays next uncached chapter', async () => {
  const items = Array.from({ length: 4 }, (_, i) => ({ ...chapter, id: i + 1, chapter_index: i, sort_order: i, url: 'https://fixture.invalid/' + i }))
  const calls = await mount(true, false, {
    catalog: { ...toc, total: 4, items }, cachedIndices: [0, 1, 2],
    networkContent: async i => ({ ...body, chapter: items[i]!, content: '联网正文' + i }),
  })
  await vi.waitFor(() => expect(host.querySelector('.chapter-body')?.textContent).toBe('本机正文'))
  const next = Array.from(host.querySelectorAll('button')).find(b => b.textContent === '下一章')!
  await vi.waitFor(() => expect(next.disabled).toBe(false))
  next.click()
  await vi.waitFor(() => expect(host.querySelector('.chapter-body')?.textContent).toBe('本机正文1'))
  await vi.waitFor(() => expect(calls.content.mock.calls.map(c => c[1])).toEqual([3]))
  expect(host.querySelector('.reader-kicker')?.textContent).toContain('离线缓存')
})
it.each(['book', 'content'] as const)('FM-4 non-user AbortError in %s exposes retry', async abort => {
  await mount(false, false, { abort })
  await vi.waitFor(() => expect(host.querySelector('.reader-error-actions button')?.textContent).toBe('重新加载'))
  expect(host.querySelector('.reader-viewport')?.getAttribute('aria-busy')).toBe('false')
  expect(host.textContent).not.toContain('正在翻开这一页…')
})
it('uncached content remains bounded and exposes retry', async () => {
  const calls = await mount(false, false)
  await vi.waitFor(() => expect(host.querySelector('.reader-error-actions button')?.textContent).toBe('重新加载'), { timeout: 17500, interval: 100 })
  expect(calls.content.mock.calls[0]?.[2]?.aborted).toBe(true)
  expect(host.querySelector('.reader-viewport')?.getAttribute('aria-busy')).toBe('false')
}, 21000)
it('explicit reload bypasses cache and retains bounded fetch and retry', async () => {
  const calls = await mount(true, false)
  await vi.waitFor(() => expect(host.querySelector('.reader-viewport')?.getAttribute('aria-busy')).toBe('false'))
  const settings = host.querySelector<HTMLButtonElement>('.reader-settings-toggle')!
  expect(settings.disabled).toBe(false)
  settings.click()
  await vi.waitFor(() => expect(host.querySelector('.reader-settings')).not.toBeNull())
  const refresh = Array.from(host.querySelectorAll('button')).find(b => b.textContent === '刷新本章')
  expect(refresh).toBeDefined()
  expect(calls.content).not.toHaveBeenCalled()
  refresh!.click()
  await vi.waitFor(() => expect(calls.content.mock.calls[0]?.[3]).toBe(true))
  await vi.waitFor(() => expect(host.querySelector('.reader-error-actions button')?.textContent).toBe('重新加载'), { timeout: 17500, interval: 100 })
  expect(calls.content.mock.calls[0]?.[2]?.aborted).toBe(true)
  expect(host.querySelector('.reader-viewport')?.getAttribute('aria-busy')).toBe('false')
}, 21000)

it.each([
  ['URL', { ...chapter, url: 'https://fixture.invalid/reordered' }],
  ['override', { ...chapter, is_overridden: true, override_source_id: 'override-source', override_url: 'https://fixture.invalid/override' }],
] as const)('FM-1 realtime %s mismatch blocks old cache even on network error', async (_kind, row) => {
  const calls = await mount(true, false, {
    catalog: { ...toc, items: [row] }, cachedBody: body,
    networkContent: async () => { throw new TypeError('offline') },
  })
  await vi.waitFor(() => expect(host.querySelector('.reader-error-actions button')?.textContent).toBe('重新加载'))
  expect(calls.content).toHaveBeenCalledTimes(1)
  expect(host.querySelector('.chapter-body')?.textContent).not.toBe('本机正文')
})

it('R2-FE05 rejects cached overrides lacking the current URL', async () => {
  const overridden = { ...body, is_overridden:true }
  const result = await mount(true, false, {
    catalog:{...toc,items:[{...chapter,is_overridden:true,override_source_id:source,override_url:'https://fixture.invalid/new'}]},
    cachedBody:overridden,
    networkContent:async () => ({...overridden,content:'新覆盖正文'}),
  })
  await vi.waitFor(() => expect(host.querySelector('.chapter-body')?.textContent).toBe('新覆盖正文'))
  expect(result.content).toHaveBeenCalledOnce()
})
