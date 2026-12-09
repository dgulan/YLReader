import 'fake-indexeddb/auto'
import { createPinia } from 'pinia'
import { createApp, effectScope, h, nextTick, ref, type App } from 'vue'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { afterEach, expect, it, vi } from 'vitest'
import { ApiError, getSession, request, setSession, type Model } from '@/api/client'
import { withDeadline, RequestDeadlineError } from '@/api/deadline'
import { api } from '@/api/reader'
import { bookKey, chapterContext, db, putChapter } from '@/db/chapters'
import { useReaderConfig } from '@/stores/readerConfig'
import BookCover from '@/views/bookshelf/BookCover.vue'
import ReaderView from '@/views/reader/ReaderView.vue'
import { useBookmarks } from '@/views/reader/bookmarks'

const session = (id: string, rotation = 'initial'): Model<'TokensResponse'> => ({
  access_token: id + rotation,
  refresh_token: id + rotation,
  token_type: 'Bearer', expires_in: 900,
  user: { id, username: id, role: 'user', token_version: 1, created_at: '2026-12-05T00:00:00Z' },
})
function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (error: unknown) => void
  const promise = new Promise<T>((ok, fail) => { resolve = ok; reject = fail })
  return { promise, resolve, reject }
}
function json(value: unknown, status = 200) {
  return new Response(JSON.stringify(value), { status, headers: { 'Content-Type': 'application/json' } })
}
async function microtasks() {
  for (let i = 0; i < 12; i++) await Promise.resolve()
}
let app: App | undefined
let host: HTMLElement | undefined
function mounted(node: () => ReturnType<typeof h>, setup?: (app: App) => void) {
  host = document.createElement('div')
  document.body.append(host)
  app = createApp({ render: node })
  setup?.(app)
  app.mount(host)
  return host
}
afterEach(() => {
  app?.unmount(); app = undefined
  host?.remove(); host = undefined
  setSession(null)
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

it('W34 0382 retires one shared refresh waiter promptly without affecting the other', async () => {
  setSession(session('reader'))
  const release = deferred<Response>(), started = deferred<void>()
  const canceled = new AbortController(), surviving = new AbortController()
  const added = vi.spyOn(canceled.signal, 'addEventListener'), removed = vi.spyOn(canceled.signal, 'removeEventListener')
  let refreshSignal: AbortSignal | null | undefined
  const calls: string[] = []
  vi.stubGlobal('fetch', vi.fn(async (path: string, init: RequestInit) => {
    calls.push(path)
    if (path === '/api/v1/auth/refresh') { refreshSignal = init.signal; started.resolve(); return release.promise }
    if (getSession()?.access_token === session('reader').access_token) return json({}, 401)
    return json({ book: path })
  }))
  let observed: unknown
  const a = api.content('first', 3, canceled.signal).catch(error => { observed = error; return undefined })
  const b = api.content('second', 3, surviving.signal)
  await started.promise
  await microtasks()
  const reason = new DOMException('reader left', 'AbortError')
  canceled.abort(reason)
  await microtasks()
  const snapshot = { promptly: observed === reason, listeners: added.mock.calls.filter(c => c[0] === 'abort').length,
    removed: removed.mock.calls.filter(c => c[0] === 'abort').length, sharedAborted: refreshSignal?.aborted }
  release.resolve(json(session('reader', 'rotated')))
  await a
  expect(await b).toEqual({ book: '/api/v1/books/second/content?chapter_index=3' })
  expect(snapshot).toEqual({ promptly: true, listeners: 1, removed: 1, sharedAborted: false })
  expect(calls.filter(path => path === '/api/v1/auth/refresh')).toHaveLength(1)
  expect(calls.filter(path => path.includes('/first/'))).toHaveLength(1)
  expect(calls.filter(path => path.includes('/second/'))).toHaveLength(2)
  console.info('0382 shared observations', snapshot, calls)
})

it('W34 0382 preserves preflight and transport abort and honors abort on refresh publication', async () => {
  setSession(session('reader'))
  const prior = new AbortController(), during = new AbortController(), atPublish = new AbortController()
  const pending = deferred<Response>(), refreshing = deferred<void>(), entered = deferred<void>()
  const calls: string[] = []
  vi.stubGlobal('fetch', vi.fn(async (path: string, init: RequestInit) => {
    calls.push(path)
    if (path === '/api/v1/auth/refresh') { refreshing.resolve(); return json(session('reader', 'rotated')) }
    if (path === '/api/v1/transport') { expect(init.signal).toBe(during.signal); entered.resolve(); return pending.promise }
    return json({}, 401)
  }))
  prior.abort()
  await expect(request('/preflight', { signal: prior.signal })).rejects.toMatchObject({ name: 'AbortError' })
  const response = request('/transport', { signal: during.signal })
  await entered.promise
  during.abort(); pending.resolve(json({}, 401))
  await expect(response).rejects.toBe(during.signal.reason)
  const publish = () => { if (getSession()?.access_token === session('reader', 'rotated').access_token) atPublish.abort() }
  const { sessionEvents } = await import('@/api/client')
  sessionEvents.addEventListener('change', publish)
  try {
    const waiting = request('/publish', { signal: atPublish.signal })
    await refreshing.promise
    const result = await waiting.catch(error => error)
    expect(atPublish.signal.aborted).toBe(true)
    expect(result).toBe(atPublish.signal.reason)
  } finally { sessionEvents.removeEventListener('change', publish) }
  expect(calls).toEqual(['/api/v1/transport', '/api/v1/publish', '/api/v1/auth/refresh'])
})

it('W34 0382 retains deadline and refresh failure behavior without cross account replay', async () => {
  setSession(session('a'))
  const sharing = deferred<Response>(), begun = deferred<void>()
  const paths: string[] = []
  vi.stubGlobal('fetch', vi.fn(async (path: string) => {
    paths.push(path)
    if (path === '/api/v1/auth/refresh') { begun.resolve(); return sharing.promise }
    return json({}, 401)
  }))
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  const timed = withDeadline(signal => request('/timed', { signal }), 25).catch(error => error)
  const sibling = request('/sibling').catch(error => error)
  await begun.promise
  await vi.advanceTimersByTimeAsync(25)
  expect(await timed).toBeInstanceOf(RequestDeadlineError)
  setSession(session('b'))
  sharing.resolve(json({}, 401))
  expect(await sibling).toMatchObject({ status: 401, code: 'unauthorized' })
  expect(getSession()?.user.id).toBe('b')
  expect([...paths].sort()).toEqual(['/api/v1/auth/refresh', '/api/v1/sibling', '/api/v1/timed'])
})

it('W34 0297 releases prior session covers and discards late blobs but reuses refreshed session covers', async () => {
  const make = vi.fn<() => string>().mockReturnValueOnce('blob:first').mockReturnValueOnce('blob:second')
    .mockReturnValueOnce('blob:third').mockReturnValue('blob:other')
  const revoke = vi.fn()
  class FixtureURL extends URL {
    static createObjectURL = make
    static revokeObjectURL = revoke
  }
  vi.stubGlobal('URL', FixtureURL)
  const late = deferred<Blob>(), entered = deferred<void>()
  const coverResponse = () => new Response(new Blob(['synthetic'], { type: 'image/png' }), { headers: { 'Content-Type': 'image/png' } })
  const fetcher = vi.fn(async (path: string) => {
    if (path.endsWith('/late/cover')) {
      const r = coverResponse()
      r.blob = () => { entered.resolve(); return late.promise }
      return r
    }
    return coverResponse()
  })
  vi.stubGlobal('fetch', fetcher)
  const book = ref('cover'), lateVisible = ref(true)
  setSession(session('owner'))
  const region = mounted(() => h('div', [
    h(BookCover, { title: 'first', bookId: book.value, url: 'https://fixture.invalid/cover' }),
    h(BookCover, { title: 'reuse', bookId: book.value, url: 'https://fixture.invalid/cover' }),
    ...(lateVisible.value ? [h(BookCover, { title: 'late', bookId: 'late', url: 'https://fixture.invalid/late' })] : []),
  ]))
  const images = () => [...region.querySelectorAll('img')].map(i => i.getAttribute('src'))
  await entered.promise
  await vi.waitFor(() => expect(images()).toEqual(['blob:first', 'blob:first']))
  setSession(session('owner', 'refresh'))
  await nextTick()
  expect(images()).toEqual(['blob:first', 'blob:first'])
  expect(revoke).not.toHaveBeenCalled()
  lateVisible.value = false
  await nextTick()
  setSession(null)
  setSession(session('owner', 'login'))
  late.resolve(new Blob(['late'], { type: 'image/png' }))
  await microtasks()
  await vi.waitFor(() => expect(images()).toEqual(['blob:second', 'blob:second']))
  expect(revoke.mock.calls).toEqual([['blob:first']])
  setSession(session('other'))
  await vi.waitFor(() => expect(images()).toEqual(['blob:third', 'blob:third']))
  expect(revoke.mock.calls).toEqual([['blob:first'], ['blob:second']])
  expect(make).toHaveBeenCalledTimes(3)
  expect(fetcher.mock.calls.filter(([path]) => path.endsWith('/cover/cover'))).toHaveLength(3)
  console.info('0297 synthetic URL releases before cleanup', revoke.mock.calls)
})

it('W34 0289 syncs only validated pending settings after a successful GET despite local write failure', async () => {
  setSession(session('settings-reader'))
  await db.preferences.put({ owner: 'settings-reader', values: { theme: 'night', fontSize: 20 }, pending: { 'reader.theme': 'night' } })
  const pinia = createPinia(), store = useReaderConfig(pinia)
  const get = vi.spyOn(api, 'settings').mockResolvedValue({ 'reader.font_size': 24, 'other.value': true })
  const reply = deferred<Model<'Settings'>>()
  const entered = deferred<void>()
  const patch = vi.spyOn(api, 'patchSettings').mockImplementation(() => { entered.resolve(); return reply.promise })
  const write = vi.spyOn(db.preferences, 'put').mockRejectedValue(new Error('synthetic quota'))
  try {
    const initialized = store.initialize('settings-reader')
    await Promise.race([initialized, entered.promise])
    const observation = { calls: patch.mock.calls.map(([value]) => value), localError: store.error, saving: store.saving }
    reply.resolve({ 'reader.theme': 'night', 'reader.font_size': 24, 'other.value': true })
    await initialized
    expect(get).toHaveBeenCalledTimes(1)
    expect(observation.calls).toEqual([{ 'reader.theme': 'night' }])
    expect(observation.localError).toContain('本机设置缓存不可用')
    expect(observation.saving).toBe(true)
    expect(store.fontSize).toBe(24)
    expect(store.dirty).toBe(false)
    expect(store.error).toContain('本机设置缓存不可用')
    console.info('0289 evaluated independent pending patch', observation)
  } finally { store.$dispose(); write.mockRestore(); await db.preferences.delete('settings-reader') }
})

it('W34 0289 preserves pending data across failed GET and ignores a late patch after account change', async () => {
  setSession(session('settings-old'))
  const owned = { owner: 'settings-old', values: { theme: 'green' as const, fontSize: 20 }, pending: { 'reader.theme': 'green' as const } }
  await db.preferences.put(owned)
  const store = useReaderConfig(createPinia())
  vi.spyOn(api, 'settings').mockRejectedValueOnce(new TypeError('offline')).mockResolvedValue({ 'reader.font_size': 24 })
  const patchAck = deferred<Model<'Settings'>>(), patchStarted = deferred<void>()
  const patch = vi.spyOn(api, 'patchSettings').mockImplementation(() => { patchStarted.resolve(); return patchAck.promise })
  try {
    await store.initialize('settings-old')
    expect(store.error).toContain('尚未同步')
    expect(patch).not.toHaveBeenCalled()
    expect(await db.preferences.get('settings-old')).toEqual(owned)
    const retry = store.retry()
    await patchStarted.promise
    setSession(session('settings-new'))
    await store.initialize('settings-new')
    patchAck.resolve({ 'reader.theme': 'green' })
    await retry
    expect(patch.mock.calls[0]?.[1]?.aborted).toBe(true)
    expect(store.fontSize).toBe(24)
    expect(store.theme).toBe('paper')
  } finally { store.$dispose(); await db.preferences.bulkDelete(['settings-old', 'settings-new']) }
})

const mark = (id: string, book: string): Model<'Bookmark'> => ({ id, book_id: book, chapter_index: 0, char_offset: 0, created_at: '2026-12-05T00:00:00Z' })
it('W34 0381 suppresses delayed mutation results after book and account changes', async () => {
  setSession(session('bookmark-a'))
  const scope = effectScope(), book = ref('a-book')
  const bookmarks = scope.run(() => useBookmarks(book))!
  const created = deferred<Model<'Bookmark'>>(), removed = deferred<void>(), nextList = deferred<Model<'Bookmark'>[]>(), lastList = deferred<Model<'Bookmark'>[]>()
  const create = vi.spyOn(api, 'createBookmark').mockImplementation(() => created.promise)
  const remove = vi.spyOn(api, 'deleteBookmark').mockImplementation(() => removed.promise)
  const lists = vi.spyOn(api, 'bookmarks').mockImplementationOnce(() => nextList.promise).mockImplementationOnce(() => lastList.promise)
  try {
    const position = { chapter_index: 0, char_offset: 0, chapter_title: 'fixture chapter' }
    const first = bookmarks.create(position)
    book.value = 'b-book'
    const b = bookmarks.load()
    created.resolve(mark('old-created', 'a-book'))
    expect(await first).toBe(false)
    expect(bookmarks.busy.value).toBe(true)
    expect(bookmarks.items.value).toEqual([])
    nextList.resolve([mark('valid-b', 'b-book')]); await b
    const deletion = bookmarks.remove('valid-b')
    setSession(null)
    setSession(session('bookmark-a', 'relogin'))
    const c = bookmarks.load()
    removed.reject(new ApiError(403, 'forbidden', null))
    expect(await deletion).toBe(false)
    expect(bookmarks.busy.value).toBe(true)
    expect(bookmarks.error.value).toBe('')
    lastList.resolve([mark('still-valid', 'b-book')]); await c
    setSession(session('bookmark-a', 'rotation'))
    expect(bookmarks.items.value.map(item => item.id)).toEqual(['still-valid'])
    expect(create.mock.calls).toEqual([['a-book', position]])
    expect(remove.mock.calls).toEqual([['valid-b']])
    expect(lists.mock.calls).toEqual([['b-book'], ['b-book']])
    const otherAccount = deferred<Model<'Bookmark'>[]>()
    lists.mockImplementationOnce(() => otherAccount.promise)
    const oldOwner = bookmarks.load()
    setSession(session('bookmark-b'))
    otherAccount.resolve([mark('old-owner', 'b-book')]); await oldOwner
    expect(bookmarks.items.value).toEqual([])
    expect(bookmarks.busy.value).toBe(false)
    console.info('0381 stale server acknowledgements discarded while newer list remained busy')
  } finally { scope.stop() }
})

it('W34 0283 trims the active book window even if obsolete neighbors never finish before navigation', async () => {
  const owner = 'window-reader', peer = 'window-peer', id = 'window-book', other = 'window-other'
  setSession(session(owner))
  const first = deferred<Model<'ChapterContent'>>(), second = deferred<Model<'ChapterContent'>>()
  const waiting = new Set<number>()
  const makeBook = (id: string): Model<'Book'> => ({
    id, name: id, author: 'fixture', book_type: 'online', active_source_id: 'source', total_chapters: 8, version: 1,
  } as Model<'Book'>)
  const chapter = (i: number): Model<'ChapterList'>['items'][number] => ({
    id: i + 1, chapter_index: i, sort_order: i, title: 'Chapter ' + i, normalized_title: 'n' + i,
    url: 'https://fixture.invalid/chapter/' + i, word_count: 6, is_volume: false, is_overridden: false,
  })
  const body = (i: number): Model<'ChapterContent'> => ({
    chapter: chapter(i), content: 'body ' + i, cached: false, word_count: 6, source_id: 'source', is_overridden: false,
    prev_chapter_index: i === 0 ? null : i - 1, next_chapter_index: i === 7 ? null : i + 1,
  })
  const context = chapterContext(makeBook(id))
  for (const [u, b, i] of [[owner, id, 0], [owner, id, 2], [owner, other, 0], [peer, id, 0]] as const)
    await putChapter(u, b, i, context, body(i))
  await db.positions.put({ owner: peer, key: bookKey(peer, id), base: { book_id: id, chapter_index: 0, char_offset: 7, chapter_ratio: 0, version: 1 }, index: 0, offset: 7, dirty: true })
  vi.spyOn(api, 'settings').mockResolvedValue({})
  vi.spyOn(api, 'book').mockImplementation(async id => makeBook(id))
  vi.spyOn(api, 'chapters').mockImplementation(async id => ({ book_id: id, source_id: 'source', total: 8, items: Array.from({ length: 8 }, (_, i) => chapter(i)) }))
  vi.spyOn(api, 'progress').mockResolvedValue({ book_id: id, chapter_index: 3, char_offset: 0, chapter_ratio: 0, version: 1 })
  vi.spyOn(api, 'saveProgress').mockResolvedValue({ book_id: id, chapter_index: 4, char_offset: 0, chapter_ratio: 0, version: 2 })
  const requests: { index: number; signal?: AbortSignal }[] = []
  vi.spyOn(api, 'content').mockImplementation(async (_book, index, signal) => {
    requests.push({ index, signal })
    if ((index === 4 || index === 2) && !waiting.has(index)) {
      waiting.add(index)
      return index === 4 ? first.promise : second.promise
    }
    return body(index)
  })
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/reader/:bookId', component: ReaderView }] })
  await router.push('/reader/' + id)
  // jsdom does not implement the native dialog methods used by ReaderView.
  const close = Object.getOwnPropertyDescriptor(HTMLDialogElement.prototype, 'close')
  if (!close) Object.defineProperty(HTMLDialogElement.prototype, 'close', { configurable: true, value(this: HTMLDialogElement) { this.open = false } })
  const rect = Object.getOwnPropertyDescriptor(Range.prototype, 'getBoundingClientRect')
  if (!rect) Object.defineProperty(Range.prototype, 'getBoundingClientRect', { configurable: true, value: () => new DOMRect() })
  const el = mounted(() => h(RouterView), a => { a.use(createPinia()); a.use(router) })
  const rows = async (u: string, b: string) => (await db.chapters.where('[owner+bookId]').equals([u, b]).toArray()).map(row => row.index).sort((a, b) => a - b)
  try {
    await vi.waitFor(() => expect(waiting.size).toBe(2))
    const priorTrim = await rows(owner, id)
    const next = [...el.querySelectorAll('button')].find(b => b.textContent === '下一章')!
    expect(next.disabled).toBe(false)
    next.click()
    await vi.waitFor(() => expect(el.querySelector('.chapter-body')?.textContent).toBe('body 4'))
    await vi.waitFor(async () => expect(await rows(owner, id)).toEqual([2, 3, 4, 5, 6]))
    first.resolve(body(4)); second.resolve({ ...body(2), content: 'obsolete' })
    await microtasks()
    expect(requests.find(x => x.index === 2)?.signal?.aborted).toBe(true)
    expect((await db.chapters.get(owner + ':' + id + ':2'))?.content.content).toBe('body 2')
    expect(await rows(owner, other)).toEqual([0])
    expect(await rows(peer, id)).toEqual([0])
    expect((await db.positions.get(bookKey(peer, id)))?.dirty).toBe(true)
    expect(priorTrim).toEqual([2, 3])
    console.info('0283 active rows and foreign cache controls', priorTrim, await rows(owner, id), await rows(peer, id))
  } finally {
    first.resolve(body(4)); second.resolve(body(2))
    app?.unmount(); app = undefined
    if (!close) Reflect.deleteProperty(HTMLDialogElement.prototype, 'close')
    if (!rect) Reflect.deleteProperty(Range.prototype, 'getBoundingClientRect')
    await db.chapters.bulkDelete((await db.chapters.where('owner').anyOf(owner, peer).toArray()).map(x => x.key))
    await db.positions.bulkDelete([bookKey(owner, id), bookKey(peer, id)])
    await db.books.delete(bookKey(owner, id)); await db.preferences.delete(owner)
  }
})
