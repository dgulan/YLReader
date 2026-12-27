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
const owner = 'r2-fixture-reader', bookId = 'r3-fixture-book', source = 'fixture-source'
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
  initial: Model<'Progress'>; indices?: number[]; reportedTotal?: number; bookTotal?: number; adjusted?: Model<'Progress'>;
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
    status: 'unknown', active_source_id: source, total_chapters: opts.bookTotal ?? total, version: 1 } as Model<'Book'>))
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
function checkpoint() {
  window.dispatchEvent(new Event('pagehide')); window.dispatchEvent(new Event('online'))
}
afterEach(() => {
  app?.unmount(); host?.remove(); app = undefined; host = undefined
  setSession(null); vi.unstubAllGlobals(); vi.restoreAllMocks()
})
describe('TestR3DoubleMissingConflict', () => {
  const base = pos(0, 2, 7)
  type Setup = Awaited<ReturnType<typeof setup>>
  const context = (draftIndex = 1, remoteIndex = 5, options: Partial<Parameters<typeof setup>[0]> = {}) =>
    setup({ initial: pos(remoteIndex, 3, 8), draft: { index: draftIndex, offset: 6, base }, ...options })
  const btn = (label: string) => byLabel(label)
  const panel = () => host!.querySelector<HTMLElement>('.conflict-preview')
  const pick = (i: number) => [...(panel()?.querySelectorAll<HTMLButtonElement>('.virtual-list button') ?? [])].find(b => b.textContent?.includes('可读目录条目 ' + i))
  const previewText = () => panel()?.querySelector('pre')?.textContent
  async function ordinaryRows() {
    await vi.waitFor(() => expect(btn('目录')?.disabled).toBe(false))
    btn('目录')!.click()
    const items = () => [...host!.querySelectorAll<HTMLButtonElement>('dialog.toc-dialog .virtual-list button')]
    await vi.waitFor(() => expect(items().length).toBeGreaterThan(0))
    return items()
  }
  async function closeDrawer() {
    host!.querySelector<HTMLDialogElement>('dialog.toc-dialog')?.close()
  }
  async function unchanged(q: Setup) {
    checkpoint()
    expect(await db.positions.get(key)).toEqual(q.draft)
    expect(q.save).not.toHaveBeenCalled(); expect(q.localPut).not.toHaveBeenCalled()
  }
  async function openPreview() {
    await vi.waitFor(() => expect(btn('只读预览')?.disabled).toBe(false))
    btn('只读预览')!.click()
    await vi.waitFor(() => expect(panel()).not.toBeNull())
  }
  async function result(i: number) {
    await vi.waitFor(() => expect(pick(i)?.disabled).toBe(false))
    pick(i)!.click()
    await vi.waitFor(() => expect(previewText()).toContain('合成正文第 ' + i + ' 章'))
  }
  function optionsFor(indices: number[], remote: number, version = 8) {
    vi.mocked(api.book).mockImplementation(async id => ({ id, name: 'R3 样书', book_type: 'online', status: 'unknown', active_source_id: source, total_chapters: indices.length, version: 2 } as Model<'Book'>))
    vi.mocked(api.chapters).mockImplementation(async id => ({ book_id: id, source_id: source, total: indices.length, items: indices.map(i => row(i)) }))
    vi.mocked(api.progress).mockResolvedValue(pos(remote, 3, version))
  }
  it.each([[1,1],[1,5],[99,5]])('provides a usable safe reading action when both indices are missing: local=%i remote=%i', async (ours, theirs) => {
    const q = await context(ours, theirs)
    const rows = await ordinaryRows()
    expect(btn('保留本机位置')?.disabled).toBe(true)
    expect(btn('使用另一端位置')?.disabled).toBe(true)
    expect(rows.filter(x => !x.disabled)).toHaveLength(0)
    expect(q.content).not.toHaveBeenCalled(); await unchanged(q)
    await closeDrawer()
    // R2 is red because every available action is blocked, not just because a label differs.
    const actionable = [btn('保留本机位置'), btn('使用另一端位置'), btn('只读预览')].some(x => x && !x.disabled)
    expect(actionable, 'R3_NO_SAFE_READING_ACTION').toBe(true)
    await openPreview()
    expect(q.content).not.toHaveBeenCalled()
    await result(10); await unchanged(q)
    await result(0)
    btn('关闭预览')!.click(); await vi.waitFor(() => expect(panel()).toBeNull())
    expect(q.content.mock.calls.map(x => x[1])).toEqual([10, 0])
    expect(host!.textContent).toContain('进度有冲突'); await unchanged(q)
  })
  it.each([{ours:10,theirs:0,local:true,remote:true},{ours:10,theirs:5,local:true,remote:false},{ours:1,theirs:0,local:false,remote:true}])(
    'preserves existing conflict choices when an endpoint is valid ($ours,$theirs)', async opt => {
      const q=await context(opt.ours,opt.theirs)
      const hits=await ordinaryRows()
      expect(hits.every(x=>x.disabled)).toBe(true)
      await vi.waitFor(() => expect(btn('保留本机位置')?.disabled).toBe(!opt.local))
      expect(btn('使用另一端位置')?.disabled).toBe(!opt.remote)
      expect(btn('只读预览')).toBeUndefined()
      expect(q.save).not.toHaveBeenCalled()
    })
  it('preserves R2 same-version preview without entering the conflict-only state', async () => {
    const q=await context(1,5,{initial:pos(5,3,7)})
    await selectDirectory(10); await unchanged(q)
    expect(btn('只读预览')).toBeUndefined()
  })
  it.each([
    { name:'book-total-mismatch', opts:{bookTotal:3} },
    { name:'partial', opts:{reportedTotal:3} },
    { name:'unavailable', opts:{tocOffline:true} },
    { name:'empty', opts:{indices:[]} },
    { name:'duplicate', opts:{extras:[row(0)]} },
    { name:'volume-with-index-and-insufficient-real-members', opts:{indices:[0],reportedTotal:2,extras:[{...row(10),is_volume:true}]} },
  ])('does not enable special recovery for an untrusted catalog: $name', async t => {
    const q=await context(1,5,t.opts)
    await vi.waitFor(() => expect(host!.querySelector('.reader-viewport')?.getAttribute('aria-busy')).toBe('false'))
    expect(btn('只读预览')).toBeUndefined(); expect(btn('重新核对')).toBeUndefined()
    expect(q.save).not.toHaveBeenCalled()
  })
  it('can retry a failed preview; scrolling, closing and reopening preserve the draft', async () => {
    const q=await context()
    await openPreview()
    const original=q.content.getMockImplementation()!
    q.content.mockRejectedValueOnce(new Error('合成预览失败'))
    pick(10)!.click()
    await vi.waitFor(() => expect(panel()?.textContent).toContain('合成预览失败'))
    btn('重试预览')!.click()
    await vi.waitFor(() => expect(previewText()).toContain('合成正文第 10 章'))
    panel()!.querySelector('pre')!.dispatchEvent(new Event('scroll'))
    btn('关闭预览')!.click()
    await q.router.push('/bookshelf'); await q.router.push('/reader/'+bookId)
    await vi.waitFor(() => expect(btn('只读预览')).toBeDefined())
    expect(panel()).toBeNull()
    expect(q.content.getMockImplementation()).toBe(original)
    await unchanged(q)
  })
  it('ignores preview results after another selection and after changing books', async () => {
    let resolve!: (c: Awaited<ReturnType<typeof api.content>>) => void
    const late=new Promise<Awaited<ReturnType<typeof api.content>>>(r=>{resolve=r})
    const q=await context()
    await openPreview()
    const original=q.content.getMockImplementation()!
    q.content.mockImplementationOnce(() => late)
    pick(10)!.click()
    await result(0)
    const answer=await original(bookId,10)
    resolve(answer)
    await new Promise<void>(r=>setTimeout(r,15))
    expect(previewText()).toContain('合成正文第 0 章')
    let finish!: () => void
    q.content.mockImplementationOnce(() => new Promise(r=>{finish=()=>r(answer)}))
    pick(10)!.click()
    await q.router.push('/reader/r3-other')
    finish()
    await new Promise<void>(r=>setTimeout(r,15))
    expect(panel()).toBeNull()
    expect(host!.textContent).not.toContain('合成正文第 10 章')
    await unchanged(q)
  })
  it('discards a late preview and recheck when the reader session changes', async () => {
    const q=await context()
    await openPreview()
    const original=q.content.getMockImplementation()!
    const answer=await original(bookId,10)
    let finish!: () => void
    q.content.mockImplementationOnce(() => new Promise(r=>{finish=()=>r(answer)}))
    pick(10)!.click()
    let finishBook!: () => void
    const getBook=vi.mocked(api.book);const originalBook=getBook.getMockImplementation()!
    const metadata=await originalBook(bookId)
    getBook.mockImplementationOnce(() => new Promise(r=>{finishBook=()=>r(metadata)}))
    btn('重新核对')!.click()
    await vi.waitFor(() => { expect(finish).toBeTypeOf('function'); expect(finishBook).toBeTypeOf('function') })
    setSession(null)
    finish();finishBook()
    await new Promise<void>(r=>setTimeout(r,15))
    expect(panel()).toBeNull();expect(btn('只读预览')).toBeUndefined()
    expect(host!.textContent).not.toContain('合成正文第 10 章')
    await unchanged(q)
  })
  it('rechecks without saving, keeps preview available while both are missing, and restores a valid remote choice', async () => {
    const q=await context()
    await openPreview(); await result(10)
    const b=vi.mocked(api.book).mock.calls.length, c=vi.mocked(api.chapters).mock.calls.length, p=q.progress.mock.calls.length
    btn('重新核对')!.click()
    await vi.waitFor(() => expect(host!.textContent).toContain('两端原章节仍不在目录'))
    expect([vi.mocked(api.book).mock.calls.length,vi.mocked(api.chapters).mock.calls.length,q.progress.mock.calls.length]).toEqual([b+1,c+1,p+1])
    await unchanged(q)
    optionsFor([0,10],0,9)
    btn('重新核对')!.click()
    await vi.waitFor(() => expect(btn('使用另一端位置')?.disabled).toBe(false))
    expect(btn('保留本机位置')?.disabled).toBe(true)
    expect(panel()).toBeNull(); await unchanged(q)
    btn('使用另一端位置')!.click()
    await vi.waitFor(async () => expect(await db.positions.get(key)).toMatchObject({index:0,offset:3,dirty:false,base:{version:9}}))
    expect(q.save).not.toHaveBeenCalled()
  })
  it('requires explicit choice before using a restored local member at its original offset', async () => {
    const q=await context()
    await openPreview(); await result(10)
    optionsFor([0,1],5)
    const original=q.content.getMockImplementation()!
    q.content.mockImplementation((id,i,sig)=>i===1 ? original(id,0,sig).then(x=>({...x,chapter:row(1)})) : original(id,i,sig))
    btn('重新核对')!.click()
    await vi.waitFor(() => expect(btn('保留本机位置')?.disabled).toBe(false))
    expect(btn('使用另一端位置')?.disabled).toBe(true)
    await unchanged(q)
    btn('保留本机位置')!.click()
    await vi.waitFor(() => expect(q.save.mock.calls[0]?.[1]).toMatchObject({chapter_index:1,char_offset:6}))
    expect(q.save.mock.calls[0]?.[2]).toBe(8)
  })
  it('retains protection after a failed or inconsistent recheck and recovers on retry', async () => {
    const q=await context()
    await openPreview()
    vi.mocked(api.book).mockRejectedValueOnce(new TypeError('合成重新核对超时'))
    btn('重新核对')!.click()
    await vi.waitFor(() => expect(host!.textContent).toContain('未能重新核对'))
    const old=vi.mocked(api.book).getMockImplementation()!
    vi.mocked(api.book).mockImplementationOnce(async id=>({...await old(id),total_chapters:9}))
    btn('重新核对')!.click()
    await vi.waitFor(() => expect(host!.textContent).toContain('未取得完整可信目录'))
    expect(btn('保留本机位置')?.disabled).toBe(true)
    expect(btn('使用另一端位置')?.disabled).toBe(true)
    await result(10); await unchanged(q)
    btn('重新核对')!.click()
    await vi.waitFor(() => expect(host!.textContent).toContain('两端原章节仍不在目录'))
    await unchanged(q)
  })
  it('uses the actual recovery deadline and permits a fresh recheck', async () => {
    const q=await context()
    await openPreview()
    let signal: AbortSignal | undefined
    vi.mocked(api.book).mockImplementationOnce((_id, sig) => { signal=sig; return new Promise(() => {}) })
    vi.useFakeTimers()
    try {
      btn('重新核对')!.click()
      await vi.advanceTimersByTimeAsync(15_001)
      expect(signal?.aborted).toBe(true)
      expect(host!.textContent).toContain('未能重新核对')
      expect(btn('重新核对')?.disabled).toBe(false)
    } finally { vi.useRealTimers() }
    await unchanged(q)
    btn('重新核对')!.click()
    await vi.waitFor(() => expect(host!.textContent).toContain('两端原章节仍不在目录'))
  })
})

it('P2-4 mismatched initial book total with both positions missing offers recheck without unsafe preview',async()=>{
 const q=await setup({initial:pos(5,3,8),draft:{index:1,offset:6,base:pos(0,2,7)},bookTotal:3})
 await vi.waitFor(()=>expect(host!.querySelector('.reader-viewport')?.getAttribute('aria-busy')).toBe('false'))
 expect(byLabel('只读预览')).toBeUndefined()
 expect(byLabel('重新加载目录并核对')?.disabled).toBe(false)
 expect(q.save).not.toHaveBeenCalled()
})
