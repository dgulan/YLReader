import 'fake-indexeddb/auto'
import Dexie from 'dexie'
import { createPinia, disposePinia } from 'pinia'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { getSession, request, sessionEvents, setSession, type Model } from '@/api/client'
import { bookKey, chapterContext, clearBookCache, db, getChapter, putChapter } from '@/db/chapters'
import { useUser } from '@/stores/user'
import { loadBookBootstrap } from '@/views/reader/bookBootstrap'
import { loadChapter } from '@/views/reader/chapterLoading'

const owner = 'fixture-a'
const peer = 'fixture-b'
const activeBook = 'fixture-book'
const otherBook = 'fixture-other'
const storageKey = 'yreader-session'

function session(label: string, id = owner): Model<'TokensResponse'> {
  return {
    access_token: label, refresh_token: label + '-refresh', token_type: 'Bearer', expires_in: 900,
    user: { id, username: id, role: 'user', token_version: 1, created_at: '2026-11-12T00:00:00Z' },
  }
}
function deferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>(done => { resolve = done })
  return { promise, resolve }
}
const json = (value: unknown, status = 200) => new Response(JSON.stringify(value), { status })
const unauthorized = () => json({ error: { code: 'unauthorized' } }, 401)
const empty = () => new Response(null, { status: 204 })
const book = (id = activeBook) => ({
  id, name: id, author: '', book_type: 'online', version: 1, status: 'unknown',
  active_source_id: 'fixture-source', total_chapters: 1,
}) as Model<'Book'>
const chapterMetadata = (title: string): Model<'Chapter'> => ({
  id: 1, chapter_index: 0, sort_order: 0, title, normalized_title: title, url: 'fixture-chapter',
  is_volume: false, word_count: title.length, is_overridden: false,
})
const toc = (title: string, id = activeBook): Model<'ChapterList'> => ({
  book_id: id, source_id: 'fixture-source', total: 1, items: [chapterMetadata(title)],
})
const fixtureDate = '2026-11-12T00:00:00Z'
const progress: Model<'Progress'> = {
  book_id: activeBook, chapter_index: 0, char_offset: 0, chapter_ratio: 0, version: 1, server_updated_at: fixtureDate,
}
const chapter = (body: string): Model<'ChapterContent'> => ({
  chapter: chapterMetadata(body), content: body, cached: false, word_count: body.length, is_overridden: false,
})
const signal = () => new AbortController().signal

let pinia: ReturnType<typeof createPinia>
const listeners: Array<() => void> = []
beforeEach(() => {
  setSession(null)
  pinia = createPinia()
})
afterEach(async () => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  disposePinia(pinia)
  for (const fn of listeners.splice(0)) sessionEvents.removeEventListener('change', fn)
  setSession(null)
  await db.transaction('rw', db.chapters, db.books, db.positions, db.preferences, db.jobs, async () => {
    await Promise.all([db.chapters.clear(), db.books.clear(), db.positions.clear(), db.preferences.clear(), db.jobs.clear()])
  })
})

function notifications() {
  const seen: Array<string | undefined> = []
  const listen = () => { seen.push(getSession()?.user.id) }
  sessionEvents.addEventListener('change', listen)
  listeners.push(listen)
  return seen
}
function stubStorage(method: 'setItem' | 'removeItem', key = storageKey) {
  if (method === 'setItem') {
    const prior = Storage.prototype.setItem
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(function (this: Storage, name: string, value: string) {
      if (name === key) throw new DOMException('synthetic storage detail', 'QuotaExceededError')
      prior.call(this, name, value)
    })
  } else {
    const prior = Storage.prototype.removeItem
    vi.spyOn(Storage.prototype, 'removeItem').mockImplementation(function (this: Storage, name: string) {
      if (name === key) throw new DOMException('synthetic storage detail', 'SecurityError')
      prior.call(this, name)
    })
  }
}

it('W36 0276 rejects an old 401 after explicit same-account logout and login without replay', async () => {
  setSession(session('fixture-old'))
  const user = useUser(pinia)
  const old = deferred<Response>()
  const calls: Array<[string, string | null]> = []
  vi.stubGlobal('fetch', vi.fn((url: string, init?: RequestInit) => {
    calls.push([url, new Headers(init?.headers).get('Authorization')])
    if (url.endsWith('/logout')) return empty()
    if (url.endsWith('/login')) return json(session('fixture-new'))
    if (calls.length === 1) return old.promise
    return json({ accepted: true })
  }))
  const requestResult = request('/books', { method: 'POST' }).catch(error => error)
  await user.logout()
  expect(await user.login('fixture-user', 'fixture-password')).toBe(true)
  old.resolve(unauthorized())
  const error = await requestResult
  expect.soft(error).toMatchObject({ status: 401, code: 'unauthorized' })
  expect(calls).toEqual([
    ['/api/v1/books', 'Bearer fixture-old'],
    ['/api/v1/auth/logout', 'Bearer fixture-old'],
    ['/api/v1/auth/login', null],
  ])
  expect(getSession()?.access_token).toBe('fixture-new')
  expect(user.user?.id).toBe(owner)
})

it('W36 0276 keeps the replacement session when an old shared refresh completes', async () => {
  setSession(session('fixture-old'))
  const user = useUser(pinia)
  const refreshStarted = deferred<void>()
  const late = deferred<Response>()
  const calls: Array<[string, string | null]> = []
  vi.stubGlobal('fetch', vi.fn((url: string, init?: RequestInit) => {
    const auth = new Headers(init?.headers).get('Authorization')
    calls.push([url, auth])
    if (url.endsWith('/refresh')) { refreshStarted.resolve(); return late.promise }
    return auth === 'Bearer fixture-old' ? unauthorized() : json({ owner: 'replacement' })
  }))
  const results = Promise.allSettled([request('/books'), request('/sources')])
  await refreshStarted.promise
  setSession(null)
  setSession(session('fixture-replacement'))
  late.resolve(json(session('fixture-obsolete-rotation')))
  expect.soft((await results).map(x => x.status)).toEqual(['rejected', 'rejected'])
  expect(calls).toEqual([
    ['/api/v1/books', 'Bearer fixture-old'], ['/api/v1/sources', 'Bearer fixture-old'], ['/api/v1/auth/refresh', null],
  ])
  expect(getSession()?.access_token).toBe('fixture-replacement')
  expect(user.signedIn).toBe(true)
})

it('W36 0276 discards a replay body resolving after the logical session changes', async () => {
  setSession(session('fixture-old'))
  const reading = deferred<void>()
  const body = deferred<unknown>()
  const calls: Array<[string, string | null]> = []
  vi.stubGlobal('fetch', vi.fn((url: string, init?: RequestInit) => {
    const auth = new Headers(init?.headers).get('Authorization')
    calls.push([url, auth])
    if (url.endsWith('/refresh')) return json(session('fixture-rotated'))
    if (auth === 'Bearer fixture-old') return unauthorized()
    const response = json(null)
    response.json = () => { reading.resolve(); return body.promise }
    return response
  }))
  const pending = request('/books').catch(error => error)
  await reading.promise
  setSession(null)
  setSession(session('fixture-new'))
  body.resolve({ obsolete: true })
  expect(await pending).toMatchObject({ status: 401, code: 'unauthorized' })
  expect(calls.map(x => x[1])).toEqual(['Bearer fixture-old', null, 'Bearer fixture-rotated'])
  expect(getSession()?.access_token).toBe('fixture-new')
})

it('W36 0370 notifies local logout and clears only the existing owner scope when removal throws', async () => {
  setSession(session('fixture-old'))
  const user = useUser(pinia)
  const seen = notifications()
  await db.books.bulkPut([
    { key: bookKey(owner, activeBook), owner, book: book(), toc: toc('old') },
    { key: bookKey(peer, activeBook), owner: peer, book: book(), toc: toc('peer') },
  ])
  stubStorage('removeItem')
  const logout = vi.fn((_: string, _options?: RequestInit) => empty())
  vi.stubGlobal('fetch', logout)
  const result = await Promise.allSettled([user.logout()])
  expect.soft(result[0]?.status).toBe('fulfilled')
  expect.soft(getSession()).toBeNull()
  expect.soft(user.signedIn).toBe(false)
  expect.soft(seen).toEqual([undefined])
  expect.soft(logout).toHaveBeenCalledTimes(1)
  if (logout.mock.calls[0]) expect(new Headers(logout.mock.calls[0][1]?.headers).get('Authorization')).toBe('Bearer fixture-old')
  expect.soft(await db.books.get(bookKey(owner, activeBook))).toBeUndefined()
  expect((await db.books.get(bookKey(peer, activeBook)))?.toc.items[0]?.title).toBe('peer')
  expect(sessionStorage.getItem(storageKey)).not.toBeNull()
})

it('W36 0370 notifies an invalidated session when the 401 removal fails', async () => {
  setSession(session('fixture-old'))
  const user = useUser(pinia)
  const seen = notifications()
  stubStorage('removeItem')
  vi.stubGlobal('fetch', vi.fn(unauthorized))
  const failure = await request('/auth/me', {}, false).catch(error => error)
  expect.soft(failure).toMatchObject({ status: 401, code: 'unauthorized' })
  expect.soft(seen).toEqual([undefined])
  expect(getSession()).toBeNull()
  expect(user.signedIn).toBe(false)
})

it('W36 0370 notifies failed login persistence without publishing a signed-in store', async () => {
  const user = useUser(pinia)
  const seen = notifications()
  stubStorage('setItem')
  vi.stubGlobal('fetch', vi.fn(() => json(session('fixture-new'))))
  const result = await user.login('fixture-user', 'fixture-password').catch(error => error)
  expect.soft(result).toBeInstanceOf(Error)
  expect.soft(String(result)).not.toContain('synthetic storage detail')
  expect.soft(seen).toEqual([undefined])
  expect(user.signedIn).toBe(false)
  expect(sessionStorage.getItem(storageKey)).toBeNull()
})

it('W36 0370 fails closed and notifies if rotated credentials cannot be stored', async () => {
  setSession(session('fixture-old'))
  const user = useUser(pinia)
  const seen = notifications()
  stubStorage('setItem')
  const calls: string[] = []
  vi.stubGlobal('fetch', vi.fn((url: string) => {
    calls.push(url)
    return url.endsWith('/refresh') ? json(session('fixture-rotated')) : unauthorized()
  }))
  const error = await request('/books').catch(failure => failure)
  expect.soft(error).toMatchObject({ status: 401 })
  expect.soft(seen).toEqual([undefined])
  expect.soft(getSession()).toBeNull()
  expect.soft(user.signedIn).toBe(false)
  expect(calls).toEqual(['/api/v1/books', '/api/v1/auth/refresh'])
})

function releaseChapter(id: string, who: string, payload: Promise<Model<'ChapterContent'>>, didQueue?: () => void) {
  return loadChapter({ owner: who, bookId: id, context: chapterContext(book(id)), index: 0, signal: signal() }, {
    fetch: () => payload, read: getChapter,
    write: (...args) => { const task = putChapter(...args); didQueue?.(); return task },
    cacheError: () => { throw new Error('Unexpected fixture cache error') },
  })
}
function releaseBook(id: string, who: string, payload: Promise<Model<'ChapterList'>>) {
  return loadBookBootstrap({ owner: who, bookId: id, local: undefined, signal: signal() }, {
    fetchBook: async () => book(id), fetchChapters: () => payload, fetchProgress: async () => progress,
    readCachedBook: (user, b) => db.books.get(bookKey(user, b)),
    writeCachedBook: row => db.books.put(row), bookKey, chapterContext,
  })
}
function readChapter(id: string, who: string) {
  return getChapter(who, id, 0, chapterContext(book(id)))
}

it('W36 0282 preserves new same-account chapter and TOC writes after logout cleanup', async () => {
  setSession(session('fixture-old'))
  const user = useUser(pinia)
  const oldChapter = deferred<Model<'ChapterContent'>>()
  const oldToc = deferred<Model<'ChapterList'>>()
  const old = Promise.allSettled([
    releaseChapter(activeBook, owner, oldChapter.promise), releaseBook(activeBook, owner, oldToc.promise),
  ])
  vi.stubGlobal('fetch', vi.fn(empty))
  await user.logout()
  setSession(session('fixture-new'))
  await releaseChapter(activeBook, owner, Promise.resolve(chapter('new chapter')))
  await releaseBook(activeBook, owner, Promise.resolve(toc('new TOC')))
  oldChapter.resolve(chapter('obsolete chapter'))
  oldToc.resolve(toc('obsolete TOC'))
  expect.soft((await old).map(x => x.status)).toEqual(['rejected', 'rejected'])
  expect.soft((await readChapter(activeBook, owner))?.content).toBe('new chapter')
  expect((await db.books.get(bookKey(owner, activeBook)))?.toc.items[0]?.title).toBe('new TOC')
})

it('W36 0282 fences an old chapter queued before a real book clear and a late TOC', async () => {
  setSession(session('fixture-old'))
  await releaseChapter(otherBook, owner, Promise.resolve(chapter('other book')))
  await releaseChapter(activeBook, peer, Promise.resolve(chapter('other owner')))
  await db.positions.put({ key: bookKey(owner, otherBook), owner, base: progress, index: 0, offset: 8, dirty: true })
  await db.preferences.put({ owner, values: { theme: 'night', fontSize: 22 }, pending: { 'reader.theme': 'night' } })
  await db.jobs.put({ owner, bookId: otherBook, key: bookKey(owner, otherBook), job: { id: 'existing-job', type: 'full_cache', status: 'running', progress: 0, created_at: fixtureDate } })
  const held = deferred<void>(), unlock = deferred<void>(), queued = deferred<void>()
  const lock = db.transaction('rw', db.chapters, db.books, async () => {
    held.resolve()
    await Dexie.waitFor(unlock.promise, 1500)
  })
  await held.promise
  const oldToc = deferred<Model<'ChapterList'>>()
  const old = Dexie.ignoreTransaction(() => Promise.allSettled([
    releaseChapter(activeBook, owner, Promise.resolve(chapter('queued old chapter')), queued.resolve),
    releaseBook(activeBook, owner, oldToc.promise),
  ]))
  await queued.promise
  const clearing = Dexie.ignoreTransaction(() => clearBookCache(owner, activeBook))
  oldToc.resolve(toc('late TOC'))
  unlock.resolve()
  await lock
  await clearing
  expect.soft((await old).map(x => x.status)).toEqual(['rejected', 'rejected'])
  expect.soft(await readChapter(activeBook, owner)).toBeUndefined()
  expect.soft(await db.books.get(bookKey(owner, activeBook))).toBeUndefined()
  expect((await readChapter(otherBook, owner))?.content).toBe('other book')
  expect((await readChapter(activeBook, peer))?.content).toBe('other owner')
  expect((await db.positions.get(bookKey(owner, otherBook)))?.dirty).toBe(true)
  expect((await db.preferences.get(owner))?.pending).toEqual({ 'reader.theme': 'night' })
  expect((await db.jobs.get(bookKey(owner, otherBook)))?.job.id).toBe('existing-job')
})

it('W36 controls chapter and TOC writes through a normal same-session token refresh', async () => {
  setSession(session('fixture-old'))
  const staged = deferred<Model<'ChapterContent'>>()
  const directory = deferred<Model<'ChapterList'>>()
  const reading = releaseChapter(activeBook, owner, staged.promise)
  const opening = releaseBook(activeBook, owner, directory.promise)
  vi.stubGlobal('fetch', vi.fn((url: string, init?: RequestInit) => url.endsWith('/refresh')
    ? json(session('fixture-rotated'))
    : new Headers(init?.headers).get('Authorization') === 'Bearer fixture-old' ? unauthorized() : json({ ok: true })))
  await expect(request('/auth/me')).resolves.toEqual({ ok: true })
  staged.resolve(chapter('legitimate chapter'))
  directory.resolve(toc('legitimate TOC'))
  await reading
  await opening
  expect((await readChapter(activeBook, owner))?.content).toBe('legitimate chapter')
  expect((await db.books.get(bookKey(owner, activeBook)))?.toc.items[0]?.title).toBe('legitimate TOC')
})

