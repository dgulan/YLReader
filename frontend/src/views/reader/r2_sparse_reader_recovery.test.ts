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
const owner = 'r2-fixture-reader', bookId = 'r2-fixture-book', source = 'fixture-source'
const key = bookKey(owner, bookId)
const pos = (index: number, offset: number, version: number, ratio = 0): Model<'Progress'> =>
  ({ book_id: bookId, chapter_index: index, char_offset: offset, chapter_ratio: ratio, version })
const row = (index: number, order = index): Model<'Chapter'> => ({
  id: index + 1, chapter_index: index, is_volume: false, is_overridden: false, normalized_title: 'chapter',
  sort_order: order, title: '可读目录条目 ' + index, url: 'https://r2.fixture.invalid/' + index, word_count: 40,
})
const byLabel = (label: string) => [...host!.querySelectorAll<HTMLButtonElement>('button')].find(button => button.textContent?.trim() === label)
const visibleTitle = () => host!.querySelector('article[style]:not([style*="display: none"]) h1,article:not([style]) h1')?.textContent
async function setup(opts: {
  initial: Model<'Progress'>; indices?: number[]; reportedTotal?: number; adjusted?: Model<'Progress'>;
  draft?: { index: number; offset: number; base: Model<'Progress'> }; bookmark?: number;
  extras?: Model<'Chapter'>[]; tocOffline?: boolean; failIndex?: number; hold?: Promise<void>;
}) {
  for (const name of ['showModal', 'close'] as const) if (!HTMLDialogElement.prototype[name]) Object.defineProperty(HTMLDialogElement.prototype, name, {
    configurable: true, value(this: HTMLDialogElement) { this.open = name === 'showModal' },
  })
  if (!Range.prototype.getBoundingClientRect) Object.defineProperty(Range.prototype, 'getBoundingClientRect', {
    configurable: true, value: () => new DOMRect(0, 100, 1, 1),
  })
  await db.open()
  await Promise.all([db.books.clear(), db.chapters.clear(), db.positions.clear(), db.preferences.clear()])
  setSession({ access_token: 'fixture-a', refresh_token: 'fixture-r', token_type: 'Bearer', expires_in: 600,
    user: { id: owner, username: 'reader', role: 'user', token_version: 1, created_at: '' } })
  const draft = opts.draft ? { ...opts.draft, key, owner, dirty: true } : undefined
  if (draft) await db.positions.put(draft)
  const localPut = vi.spyOn(db.positions, 'put')
  const rows = (opts.indices ?? [0, 10]).map(i => row(i))
  const total = opts.reportedTotal ?? rows.length
  vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unexpected fetch'))))
  vi.spyOn(api, 'settings').mockResolvedValue({})
  vi.spyOn(api, 'book').mockImplementation(async id => ({ id, name: 'R2 样书', book_type: 'online',
    status: 'unknown', active_source_id: source, total_chapters: total, version: 1 } as Model<'Book'>))
  const chapterApi = vi.spyOn(api, 'chapters')
  if (opts.tocOffline) chapterApi.mockRejectedValue(new TypeError('synthetic TOC unavailable'))
  else chapterApi.mockImplementation(async id => ({ book_id: id, source_id: source, total, items: [...rows, ...(opts.extras ?? [])] }))
  const progress = vi.spyOn(api, 'progress').mockResolvedValueOnce(opts.initial).mockResolvedValue(opts.adjusted ?? opts.initial)
  const content = vi.spyOn(api, 'content').mockImplementation(async (requestedBook, requested) => {
    if (opts.hold && requestedBook === bookId && requested === 10) await opts.hold
    if (opts.failIndex === requested || !rows.some(c => c.chapter_index === requested)) throw new Error('夹具：没有正文')
    return { chapter: row(requested), source_id: source, content: '当前是有足够码点校验偏移的合成正文第 ' + requested + ' 章。', cached: false, word_count: 40, is_overridden: false }
  })
  const save = vi.spyOn(api, 'saveProgress').mockImplementation(async (_book, data, version) =>
    pos(data.chapter_index, data.char_offset ?? 0, version + 1, data.chapter_ratio ?? 0))
  vi.spyOn(api, 'bookmarks').mockResolvedValue([{ id: 'bookmark-r2', book_id: bookId, chapter_index: opts.bookmark ?? 10,
    char_offset: 4, chapter_title: '夹具书签', created_at: '' }])
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { path: '/bookshelf', name: 'bookshelf', component: { render: () => h('div', '夹具书架') } },
    { path: '/reader/:bookId', name: 'reader', component: ReaderView },
  ] })
  await router.push('/reader/' + bookId)
  host = document.createElement('div')
  document.body.append(host)
  app = createApp({ render: () => h(RouterView) })
  app.use(createPinia()).use(router).mount(host)
  return { localPut, content, progress, save, draft, router }
}
async function selectDirectory(index: number) {
  await vi.waitFor(() => expect(byLabel('目录')?.disabled).toBe(false))
  byLabel('目录')!.click()
  const target = () => [...host!.querySelectorAll<HTMLButtonElement>('dialog.toc-dialog .virtual-list button')]
    .find(b => b.textContent?.includes('可读目录条目 ' + index))
  await vi.waitFor(() => expect(target()?.disabled).toBe(false))
  target()!.click()
  await vi.waitFor(() => expect(visibleTitle()).toBe('可读目录条目 ' + index))
}
async function openBookmark() {
  await vi.waitFor(() => expect(byLabel('设置')?.disabled).toBe(false))
  byLabel('设置')!.click()
  await vi.waitFor(() => expect(byLabel('书签')?.disabled).toBe(false))
  byLabel('书签')!.click()
  await vi.waitFor(() => expect(host!.querySelector('dialog.bookmarks-dialog .virtual-list button')).not.toBeNull())
  host!.querySelector<HTMLButtonElement>('dialog.bookmarks-dialog .virtual-list button')!.click()
  await vi.waitFor(() => expect(byLabel('跳到书签位置')).toBeDefined())
}
function checkpoint() {
  window.dispatchEvent(new Event('pagehide')); window.dispatchEvent(new Event('online'))
}
async function expectRecovery() {
  await vi.waitFor(() => expect(host!.textContent, 'R2_MISSING_RECOVERY: a missing chapter must lead to explicit directory recovery')
    .toContain('请从目录选择可读章节'))
}
afterEach(() => {
  app?.unmount(); host?.remove(); app = undefined; host = undefined
  setSession(null); vi.unstubAllGlobals(); vi.restoreAllMocks()
})
describe('TestR2SparseReaderRecovery', () => {
  it.each([5, 1])('asks for directory choice instead of starting a nonexistent chapter (%i)', async missing => {
    const { content, localPut, save } = await setup({ initial: pos(missing, 6, 4), extras: [{ ...row(8), is_volume: true, chapter_index: undefined }] })
    await expectRecovery()
    expect(content).not.toHaveBeenCalled(); expect(localPut).not.toHaveBeenCalled(); expect(save).not.toHaveBeenCalled()
    await selectDirectory(10)
    await vi.waitFor(() => expect(save.mock.calls.some(call => call[1].chapter_index === 10 && call[1].char_offset === 0 && call[2] === 4)).toBe(true))
    await vi.waitFor(async () => expect(await db.positions.get(key)).toMatchObject({ index: 10, offset: 0, dirty: false }))
    expect(content.mock.calls[0]?.[1]).toBe(10)
  })
  it('applies the same missing-member gate to initial and delayed offset restoration', async () => {
    for (const delayed of [false, true]) {
      const initial = delayed ? pos(0, 0, 4, 0.2) : pos(11, 7, 5)
      const { content, progress, localPut, save } = await setup({ initial, indices: [0, 10, 12], adjusted: pos(11, 7, 5) })
      await expectRecovery()
      expect(content.mock.calls[0]?.[1]).toBe(delayed ? 0 : undefined)
      expect(content.mock.calls.filter(c => c[1] === 2).length).toBeLessThanOrEqual(delayed ? 1 : 0) // adjacent prefetch of 0 is not the selected chapter
      expect(progress.mock.calls.length).toBe(delayed ? 2 : 1)
      expect(localPut).not.toHaveBeenCalled(); expect(save).not.toHaveBeenCalled()
      await selectDirectory(12)
      await vi.waitFor(() => expect(save.mock.calls.some(call => call[1].chapter_index === 12 && call[1].char_offset === 0 && call[2] === 5)).toBe(true))
      app?.unmount(); host?.remove(); app = undefined; host = undefined; vi.restoreAllMocks()
    }
  })
  it.each([{ index: 10, chosen: 10, offset: 5 }, { index: 99, chosen: 10, offset: 0 }])('preserves high-index and synchronized tail controls ($index)', async t => {
    const { content, save } = await setup({ initial: pos(t.index, 5, 4) })
    await vi.waitFor(async () => expect(await db.positions.get(key)).toMatchObject({ index: t.chosen, offset: t.offset, dirty: false }))
    expect(content.mock.calls[0]?.[1]).toBe(t.chosen); expect(save).not.toHaveBeenCalled()
  })
  it.each([{ bookmark: 1, valid: false }, { bookmark: 10, valid: true }])('does not relocate an explicit bookmark ($bookmark)', async ({ bookmark, valid }) => {
    const { content, localPut, save } = await setup({ initial: pos(0, 0, 4), bookmark })
    await vi.waitFor(async () => expect((await db.positions.get(key))?.index).toBe(0))
    await openBookmark()
    expect(byLabel('跳到书签位置')?.disabled, 'R2_MISSING_BOOKMARK: enable only directory members when complete').toBe(!valid)
    const counts = [content.mock.calls.length, localPut.mock.calls.length]
    byLabel('跳到书签位置')!.click()
    if (valid) await vi.waitFor(() => expect(save.mock.calls.some(call => call[1].chapter_index === 10 && call[1].char_offset === 4)).toBe(true))
    else { expect([content.mock.calls.length, localPut.mock.calls.length]).toEqual(counts); expect(save).not.toHaveBeenCalled() }
  })
  it.each([{ missing: 1, advanced: false }, { missing: 1, advanced: true }, { missing: 99, advanced: false }, { missing: 99, advanced: true }])(
    'never silently replaces an unsynced draft ($missing, advanced=$advanced)', async ({ missing, advanced }) => {
      const { content, save, localPut, draft, router } = await setup({ initial: pos(0, 0, advanced ? 8 : 7), draft: { index: missing, offset: 6, base: pos(0, 3, 7) } })
      await expectRecovery()
      expect(content).not.toHaveBeenCalled()
      if (advanced) {
        expect(host!.textContent).toContain('进度有冲突')
        expect(byLabel('保留本机位置')?.disabled).toBe(true)
      } else await selectDirectory(10)
      checkpoint()
      await router.push('/bookshelf')
      expect(await db.positions.get(key)).toEqual(draft)
      expect(save).not.toHaveBeenCalled(); expect(localPut).not.toHaveBeenCalled()
      await router.push('/reader/' + bookId)
      await expectRecovery()
      expect(await db.positions.get(key)).toEqual(draft)
      expect(save).not.toHaveBeenCalled()
    },
  )
  it.each([false, true])('restores an existing high draft without replacing its version basis, advanced=%s', async advanced => {
    const { content, save } = await setup({ initial: pos(0, 0, advanced ? 8 : 7), draft: { index: 10, offset: 6, base: pos(0, 3, 7) } })
    if (!advanced) await vi.waitFor(() => expect(save.mock.calls[0]?.[2]).toBe(7))
    await vi.waitFor(async () => expect(await db.positions.get(key)).toMatchObject({ index: 10, offset: 6, dirty: advanced, base: { version: advanced ? 7 : 8 } }))
    await vi.waitFor(() => expect(content.mock.calls[0]?.[1]).toBe(10))
    if (advanced) {
      // The request starts before the position and conflict state are restored.
      await vi.waitFor(() => expect(host!.textContent).toContain('进度有冲突'))
      expect(save).not.toHaveBeenCalled()
    }
  })
  it.each([{ reportedTotal: 3, tocOffline: false }, { reportedTotal: 2, tocOffline: true }])('keeps old in-range recovery when the roster is not known to be complete', async opts => {
    const { content } = await setup({ initial: pos(1, 4, 4), ...opts, indices: [0, 1], extras: [{ ...row(9), is_volume: true, chapter_index: undefined }] })
    await vi.waitFor(() => expect(visibleTitle()).toBe('可读目录条目 1'))
    expect(content.mock.calls[0]?.[1]).toBe(1)
  })
  it('does not count duplicate, negative, fractional or volume indices as complete', async () => {
    const { content } = await setup({ initial: pos(1, 2, 4), reportedTotal: 4, indices: [0, 1],
      extras: [row(1), row(-3), row(1.5), { ...row(8), is_volume: true, chapter_index: undefined }] })
    await vi.waitFor(() => expect(visibleTitle()).toBe('可读目录条目 1'))
    expect(content.mock.calls[0]?.[1]).toBe(1)
  })
  it('does not save when the explicitly selected recovery chapter fails to load', async () => {
    const { localPut, save } = await setup({ initial: pos(1, 5, 4), failIndex: 10 })
    await expectRecovery()
    byLabel('目录')!.click()
    const btn = () => [...host!.querySelectorAll<HTMLButtonElement>('dialog.toc-dialog .virtual-list button')]
      .find(b => b.textContent?.includes('可读目录条目 10'))
    await vi.waitFor(() => expect(btn()?.disabled).toBe(false)); btn()!.click()
    await vi.waitFor(() => expect(host!.textContent).toContain('夹具：没有正文'))
    checkpoint()
    expect(save).not.toHaveBeenCalled(); expect(localPut).not.toHaveBeenCalled()
  })
  it('keeps the empty-catalog message and does not request or save a chapter', async () => {
    const { content, localPut, save } = await setup({ initial: pos(0, 0, 4), indices: [] })
    await vi.waitFor(() => expect(host!.textContent).toContain('目录中没有可读章节'))
    expect(content).not.toHaveBeenCalled(); expect(localPut).not.toHaveBeenCalled(); expect(save).not.toHaveBeenCalled()
  })
  it('only replaces a missing conflicted draft when the user explicitly chooses the valid remote position', async () => {
    const { save, localPut, content } = await setup({ initial: pos(0, 3, 8), draft: { index: 1, offset: 6, base: pos(0, 3, 7) } })
    await expectRecovery()
    expect(localPut).not.toHaveBeenCalled()
    expect(byLabel('使用另一端位置')?.disabled).toBe(false)
    byLabel('使用另一端位置')!.click()
    await vi.waitFor(async () => expect(await db.positions.get(key)).toMatchObject({ index: 0, offset: 3, dirty: false, base: { version: 8 } }))
    expect(content.mock.calls[0]?.[1]).toBe(0)
    expect(host!.textContent).not.toContain('进度有冲突')
    expect(save).not.toHaveBeenCalled()
  })
  it('ignores a late recovery request after changing books', async () => {
    let release!: () => void
    const hold = new Promise<void>(resolve => { release = resolve })
    const { router, content, localPut, save } = await setup({ initial: pos(1, 5, 4), hold })
    await expectRecovery()
    byLabel('目录')!.click()
    const readTen = () => [...host!.querySelectorAll<HTMLButtonElement>('dialog.toc-dialog .virtual-list button')]
      .find(b => b.textContent?.includes('可读目录条目 10'))
    await vi.waitFor(() => expect(readTen()?.disabled).toBe(false)); readTen()!.click()
    await vi.waitFor(() => expect(content.mock.calls.some(call => call[0] === bookId && call[1] === 10)).toBe(true))
    await router.push('/reader/r2-other-fixture-book')
    await expectRecovery()
    release()
    await new Promise<void>(resolve => setTimeout(resolve, 25))
    expect(host!.textContent).toContain('请从目录选择可读章节')
    expect(save).not.toHaveBeenCalled(); expect(localPut).not.toHaveBeenCalled()
  })

})
