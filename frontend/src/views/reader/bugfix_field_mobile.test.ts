import 'fake-indexeddb/auto'
import Dexie from 'dexie'
import { createApp, h, type App } from 'vue'
import { createPinia } from 'pinia'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { afterEach, expect, it, vi } from 'vitest'
import { api } from '@/api/reader'
import { setSession, sessionSnapshot, startSessionLifecycle, type Model } from '@/api/client'
import { bookKey, chapterContext, db, putChapter } from '@/db/chapters'
import ReaderView from './ReaderView.vue'

const owner = 'field-r1-owner', id = 'field-r1-book', source = 'field-r1-source'
const account = { id: owner, username: owner, role: 'user' as const, created_at: '' }
const book: Model<'Book'> = { id, name: '合成书', author: '', book_type: 'online', active_source_id: source, status: 'unknown', total_chapters: 3, version: 1, created_at: '', updated_at: '' }
const chapter = (index: number): Model<'Chapter'> => ({ id: index + 1, chapter_index: index, sort_order: index, title: '章节' + index, normalized_title: 'n:' + index, url: 'https://fixture.invalid/' + index, word_count: 12, is_volume: false, is_overridden: false })
const body = (index: number): Model<'ChapterContent'> => ({ chapter: chapter(index), source_id: source, content: '合成正文段落长文本' + index, cached: false, word_count: 12, is_overridden: false, prev_chapter_index: index > 0 ? index - 4 : null, next_chapter_index: index < 8 ? index + 4 : null })
const progress = (index: number): Model<'Progress'> => ({ book_id: id, chapter_index: index, char_offset: 0, chapter_ratio: 0, version: 1 })
let app: App | undefined, host: HTMLDivElement | undefined
async function reset() {
  await Promise.all([db.books.clear(), db.chapters.clear(), db.positions.clear(), db.preferences.clear()])
  setSession({ user: account })
}
async function mount(index: number) {
  for (const key of ['showModal', 'close'] as const) if (!HTMLDialogElement.prototype[key]) Object.defineProperty(HTMLDialogElement.prototype, key, { configurable: true, value(this: HTMLDialogElement) { this.open = key === 'showModal' } })
  if (!Range.prototype.getBoundingClientRect) Object.defineProperty(Range.prototype, 'getBoundingClientRect', { configurable: true, writable: true, value: () => new DOMRect(0, 100, 1, 1) })
  vi.spyOn(api, 'settings').mockResolvedValue({})
  vi.spyOn(api, 'replaceRules').mockResolvedValue([])
  vi.spyOn(api, 'book').mockResolvedValue(book)
  vi.spyOn(api, 'chapters').mockResolvedValue({ book_id: id, source_id: source, total: 3, items: [chapter(0), chapter(4), chapter(8)] })
  vi.spyOn(api, 'progress').mockResolvedValue(progress(index))
  const content = vi.spyOn(api, 'content').mockImplementation(async (_id, i) => {
    if (![0, 4, 8].includes(i)) throw new Error('nonexistent synthetic chapter')
    return body(i)
  })
  const save = vi.spyOn(api, 'saveProgress').mockImplementation(async (_id, value, version) => ({ ...progress(value.chapter_index), ...value, version: version + 1 }))
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/reader/:bookId', component: ReaderView }, { path: '/bookshelf', component: { render: () => h('div') } }] })
  await router.push('/reader/' + id)
  host = document.createElement('div'); document.body.append(host)
  app = createApp({ render: () => h(RouterView) }); app.use(createPinia()).use(router); app.mount(host)
  await vi.waitFor(async () => {
    expect(host!.querySelector('.reader-viewport')?.getAttribute('aria-busy')).toBe('false')
    expect(await db.positions.get(bookKey(owner, id))).toMatchObject({ index, offset: 0, dirty: false })
  })
  return { content, save }
}
afterEach(() => { app?.unmount(); app = undefined; host?.remove(); host = undefined; setSession(null); vi.unstubAllGlobals(); vi.restoreAllMocks() })

it('A09 retains and refreshes sparsely numbered real neighbors by directory position', async () => {
  await reset()
  await putChapter(owner, id, 0, chapterContext(book, 'r1:empty'), { ...body(0), chapter: { ...chapter(0), url: 'https://fixture.invalid/old0' } })
  const { content } = await mount(4)
  await vi.waitFor(async () => {
    const rows = await db.chapters.where('[owner+bookId]').equals([owner, id]).toArray()
    expect(rows.map(row => row.index).sort((a,b) => a-b)).toEqual([0,4,8])
    expect(rows.find(row => row.index === 0)?.content.chapter.url).toBe(chapter(0).url)
  })
  expect(content.mock.calls.map(c => c[1]).sort((a,b) => a-b)).toEqual([0,4,8])
})
it('A09 retains a valid sparse cache hit with zero redundant fetches', async () => {
  await reset()
  await putChapter(owner, id, 0, chapterContext(book, 'r1:empty'), body(0))
  const { content } = await mount(4)
  await vi.waitFor(async () => expect((await db.chapters.where('[owner+bookId]').equals([owner, id]).toArray()).map(row => row.index).sort((a,b) => a-b)).toEqual([0,4,8]))
  expect(content.mock.calls.map(c => c[1]).sort((a,b) => a-b)).toEqual([4,8])
})
it('A05 main.ts pagehide ordering checkpoints undebounced position before same-tick invalidation and fences later owner', async () => {
  await reset()
  // Real main.ts ordering: register lifecycle before ReaderView mounts.
  vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify(account), { status: 200 })))
  await startSessionLifecycle()
  expect(sessionSnapshot().state).toBe('signed-in')
  const { save } = await mount(4)
  const key = bookKey(owner, id), peerKey = bookKey('field-peer', id)
  await db.positions.put({ key: peerKey, owner: 'field-peer', base: progress(0), index: 0, offset: 2, dirty: true })
  const put = vi.spyOn(db.positions, 'put'), transaction=vi.spyOn(db,'transaction')
  vi.spyOn(Range.prototype, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, -100, 1, 1))
  const viewport = host!.querySelector<HTMLElement>('.reader-viewport')!
  viewport.dispatchEvent(new Event('scroll'))
  // No wait for 600ms debounce and no visibilitychange event.
  window.dispatchEvent(new Event('pagehide'))
  expect(sessionSnapshot().state).toBe('unknown')
  expect(transaction).toHaveBeenCalledWith('rw',db.positions,expect.any(Function))
  // CAS reads current row inside the already-started transaction.
  // It must persist exactly once before the next account is installed.
  await vi.waitFor(async () => {
    const row = await db.positions.get(key)
    expect(row?.dirty).toBe(true)
    expect(row?.offset).toBeGreaterThan(0)
  })
  const saved = await db.positions.get(key)
  expect(put.mock.calls.filter(([row]) => row.key === key)).toHaveLength(1)
  expect(save).not.toHaveBeenCalled()
  setSession({ user: { ...account, id: 'field-peer' } })
  window.dispatchEvent(new Event('pagehide'))
  expect(sessionSnapshot().state).toBe('unknown')
  await new Promise(resolve => setTimeout(resolve, 20))
  expect(await db.positions.get(key)).toEqual(saved)
  expect(await db.positions.get(peerKey)).toMatchObject({ offset: 2, dirty: true })
  expect(put).toHaveBeenCalledTimes(1)
  expect(save).not.toHaveBeenCalled()
})

it('R2-FE03 finishes the captured pagehide write across synchronous reader teardown', async () => {
  await reset()
  vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify(account), { status:200 })))
  await startSessionLifecycle()
  await mount(4)
  vi.spyOn(Range.prototype, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, -100, 1, 1))
  host!.querySelector('.reader-viewport')!.dispatchEvent(new Event('scroll'))
  window.dispatchEvent(new Event('pagehide'))
  expect(sessionSnapshot().state).toBe('unknown')
  app!.unmount()
  app = undefined
  await vi.waitFor(async () => {
    const saved = await db.positions.get(bookKey(owner,id))
    expect(saved?.dirty).toBe(true)
    expect(saved?.offset).toBeGreaterThan(0)
  })
})

it('R2-FE03 completes the in-flight debounce write if the extra pagehide transaction fails', async () => {
  await reset()
  vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify(account), { status:200 })))
  await startSessionLifecycle()
  const { save } = await mount(4)
  const key = bookKey(owner,id)
  const get = db.positions.get.bind(db.positions)
  const read = vi.spyOn(db.positions,'get')
  read.mockImplementationOnce(() => {
    const pending = get(key)
    Dexie.ignoreTransaction(() => window.dispatchEvent(new Event('pagehide')))
    return pending
  }).mockRejectedValueOnce(new Error('second transaction unavailable'))
  vi.spyOn(Range.prototype, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, -100, 1, 1))
  host!.querySelector('.reader-viewport')!.dispatchEvent(new Event('scroll'))
  await vi.waitFor(async () => {
    expect(read).toHaveBeenCalledTimes(2)
    expect((await get(key))?.dirty).toBe(true)
  }, { timeout: 2000 })
  expect(save).not.toHaveBeenCalled()
})
