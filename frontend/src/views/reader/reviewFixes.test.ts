import 'fake-indexeddb/auto'
import { createApp, h, type App } from 'vue'
import { createPinia, disposePinia, type Pinia } from 'pinia'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { ApiError, setSession, type Model } from '@/api/client'
import { anySignal } from '@/api/deadline'
import { api } from '@/api/reader'
import { bookKey, db } from '@/db/chapters'
import ReaderView from './ReaderView.vue'

const owner = 'review-fixes', id = 'review-book', source = 'review-source', key = bookKey(owner, id)
const chapter = (n: number): Model<'Chapter'> => ({ id: n + 1, chapter_index: n, sort_order: n, title: `第${n + 1}章`, normalized_title: `n:${n + 1}`, url: `https://fixture.invalid/${n}`, word_count: 8, is_volume: false, is_overridden: false })
const base: Model<'Progress'> = { book_id: id, chapter_index: 0, char_offset: 0, chapter_ratio: 0, version: 3 }
const visible = vi.hoisted(() => ({ offset: 0 }))
vi.mock('./position', async original => ({ ...await original<typeof import('./position')>(), visibleOffset: () => visible.offset }))
let app: App | undefined, host: HTMLDivElement, pinia: Pinia | undefined

async function open() {
  visible.offset = 0
  for (const name of ['showModal', 'close'] as const) if (!HTMLDialogElement.prototype[name]) Object.defineProperty(HTMLDialogElement.prototype, name, { configurable: true, value(this: HTMLDialogElement) { this.open = name === 'showModal' } })
  if (!Range.prototype.getBoundingClientRect) Object.defineProperty(Range.prototype, 'getBoundingClientRect', { configurable: true, value: () => new DOMRect(0, 100, 1, 1) })
  await Promise.all([db.books.clear(), db.chapters.clear(), db.positions.clear(), db.preferences.clear()])
  setSession({ user: { id: owner, username: owner, role: 'user', created_at: '' } })
  vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unexpected fetch'))))
  vi.spyOn(api, 'settings').mockResolvedValue({})
  vi.spyOn(api, 'book').mockResolvedValue({ id, name: '合成书', book_type: 'online', status: 'unknown', active_source_id: source, total_chapters: 2, version: 1 } as Model<'Book'>)
  vi.spyOn(api, 'chapters').mockResolvedValue({ book_id: id, source_id: source, total: 2, items: [chapter(0), chapter(1)] })
  vi.spyOn(api, 'content').mockImplementation(async (_book, n) => ({ chapter: chapter(n), source_id: source, cached: false, is_overridden: false, word_count: 8, content: `正文${n}足够用于偏移验证`, prev_chapter_index: n ? n - 1 : null, next_chapter_index: n ? null : 1 }))
  const progress = vi.spyOn(api, 'progress').mockResolvedValue(base)
  const save = vi.spyOn(api, 'saveProgress')
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/reader/:bookId', component: ReaderView }, { path: '/bookshelf', component: { render: () => h('div') } }] })
  await router.push('/reader/' + id)
  host = document.createElement('div'); document.body.append(host); pinia = createPinia()
  app = createApp({ render: () => h(RouterView) }); app.use(pinia).use(router).mount(host)
  await vi.waitFor(async () => { expect(host.textContent).toContain('正文0'); expect(await db.positions.get(key)).toBeDefined(); expect(host.querySelector('.reader-viewport')?.getAttribute('aria-busy')).toBe('false') })
  return { save, progress }
}
const accept = async (_book: string, data: Model<'ProgressUpdate'>, version: number) => ({ ...base, ...data, version: version + 1 }) as Model<'Progress'>
const nextChapter = () => [...host.querySelectorAll('button')].find(button => button.textContent?.trim() === '下一章')!.click()

afterEach(() => { app?.unmount(); app = undefined; if (pinia) disposePinia(pinia); pinia = undefined; host?.remove(); setSession(null); vi.useRealTimers(); vi.unstubAllGlobals(); vi.restoreAllMocks() })

it('opens the next chapter while the previous position is still uploading', async () => {
  const { save } = await open()
  let finish!: () => void
  save.mockImplementationOnce((book, data, version) => new Promise(resolve => { finish = () => { void accept(book, data, version).then(resolve) } })).mockImplementation(accept)
  visible.offset = 3; nextChapter()
  await vi.waitFor(() => expect(host.textContent).toContain('正文1'), { timeout: 3000 })
  await vi.waitFor(async () => expect(await db.positions.get(key)).toMatchObject({ index: 1, dirty: true, base: { version: 3 } }))
  expect(save).toHaveBeenCalledTimes(1)
  expect(save.mock.calls[0]![1]).toMatchObject({ chapter_index: 0, char_offset: 3 })
  finish()
  await vi.waitFor(async () => expect(await db.positions.get(key)).toMatchObject({ index: 1, dirty: false, base: { version: 5 } }))
  expect(save.mock.calls[1]![1]).toMatchObject({ chapter_index: 1 })
  expect(save.mock.calls[1]![2]).toBe(4)
})

describe('automatic check after an unknown save result', () => {
  async function unknownSave() {
    const reader = await open()
    reader.save.mockRejectedValueOnce(new TypeError('offline')).mockImplementation(accept)
    reader.progress.mockClear()
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    visible.offset = 3; window.dispatchEvent(new Event('pagehide'))
    await vi.waitFor(() => expect(host.textContent).toContain('保存结果待确认'))
    expect(reader.progress).not.toHaveBeenCalled()
    return { ...reader, sent: reader.save.mock.calls[0]![1] }
  }
  it('retries on the original version when the server has not changed', async () => {
    const { save, progress } = await unknownSave()
    await vi.advanceTimersByTimeAsync(5_000)
    await vi.waitFor(async () => expect(await db.positions.get(key)).toMatchObject({ dirty: false, offset: 3, base: { version: 4 } }))
    expect(progress).toHaveBeenCalledTimes(1)
    expect(save).toHaveBeenCalledTimes(2); expect(save.mock.calls[1]![2]).toBe(3)
    expect(host.textContent).not.toContain('保存结果待确认')
  })
  it('continues from its own committed save without a conflict', async () => {
    const { save, progress, sent } = await unknownSave()
    progress.mockResolvedValue({ ...base, ...sent, version: 4 } as Model<'Progress'>)
    await vi.advanceTimersByTimeAsync(5_000)
    await vi.waitFor(async () => expect(await db.positions.get(key)).toMatchObject({ dirty: false, base: { version: 4 } }))
    expect(save).toHaveBeenCalledTimes(1)
    expect(host.querySelector('.reader-conflict')).toBeNull()
  })
  it('recognizes its own late commit when the retry is rejected', async () => {
    const { save, sent } = await unknownSave()
    save.mockRejectedValueOnce(new ApiError(409, 'progress_conflict', { error: { details: { current: { ...base, ...sent, version: 4 } } } }))
    visible.offset = 5
    await vi.advanceTimersByTimeAsync(5_000)
    await vi.waitFor(async () => expect(await db.positions.get(key)).toMatchObject({ dirty: false, offset: 5, base: { version: 5 } }))
    expect(save.mock.calls.map(call => call[2])).toEqual([3, 3, 4])
    expect(host.querySelector('.reader-conflict')).toBeNull()
  })
  it('asks the reader when another device saved the same position', async () => {
    const { save, progress, sent } = await unknownSave()
    progress.mockResolvedValue({ ...base, ...sent, client_updated_at: '2020-01-01T00:00:00Z', version: 4 } as Model<'Progress'>)
    await vi.advanceTimersByTimeAsync(5_000)
    await vi.waitFor(() => expect(host.querySelector('.reader-conflict')).not.toBeNull())
    await vi.advanceTimersByTimeAsync(120_000)
    expect(save).toHaveBeenCalledTimes(1); expect(progress).toHaveBeenCalledTimes(1)
  })
  it('backs off while the server stays unreachable and stops after leaving', async () => {
    const { save, progress } = await unknownSave()
    progress.mockRejectedValue(new TypeError('offline'))
    await vi.advanceTimersByTimeAsync(5_000)
    await vi.waitFor(() => expect(progress).toHaveBeenCalledTimes(1))
    await vi.waitFor(() => expect(host.textContent).toContain('核对服务器进度'))
    await vi.advanceTimersByTimeAsync(10_000)
    expect(progress).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(5_000)
    await vi.waitFor(() => expect(progress).toHaveBeenCalledTimes(2))
    app!.unmount(); app = undefined
    await vi.advanceTimersByTimeAsync(300_000)
    expect(progress).toHaveBeenCalledTimes(2); expect(save).toHaveBeenCalledTimes(1)
  })
})

describe('without AbortSignal.any', () => {
  const native = Object.getOwnPropertyDescriptor(AbortSignal, 'any')
  const remove = () => { Object.defineProperty(AbortSignal, 'any', { configurable: true, value: undefined }) }
  afterEach(() => { if (native) Object.defineProperty(AbortSignal, 'any', native); else Reflect.deleteProperty(AbortSignal, 'any') })
  it('still opens a chapter', async () => { remove(); await open(); expect(host.textContent).toContain('正文0') })
  it('follows the first aborted signal and keeps its reason', () => {
    remove()
    const a = new AbortController(), b = new AbortController(), combined = anySignal([a.signal, b.signal])
    expect(combined.aborted).toBe(false)
    b.abort('second'); a.abort('first')
    expect(combined.reason).toBe('second')
    expect(anySignal([new AbortController().signal, a.signal]).reason).toBe('first')
  })
})
