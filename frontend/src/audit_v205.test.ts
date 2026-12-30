import 'fake-indexeddb/auto'
import { afterEach, expect, test } from 'vitest'
import { createApp, h, nextTick, ref } from 'vue'
import { directoryEntries } from '@/views/reader/directoryEntries'
import VirtualList from '@/components/VirtualList.vue'
import { bookKey, chapterContext, contentRulesVersion, db, getChapter, persistCachedBook, putChapter } from '@/db/chapters'
import { loadBookBootstrap, type BootstrapIO } from '@/views/reader/bookBootstrap'
import { loadChapter, matchesChapter } from '@/views/reader/chapterLoading'
import type { Model } from '@/api/client'

const owner = 'test-owner', bookId = 'test-book', key = bookKey(owner, bookId)
function deferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>(done => { resolve = done })
  return { promise, resolve }
}
const rules = contentRulesVersion([])
const progress = { book_id: bookId, version: 4, chapter_index: 0, char_offset: 0 } as Model<'Progress'>
const local = { key, owner, base: progress, index: 0, offset: 0, dirty: false }
const request = () => ({ owner, bookId, local, signal: new AbortController().signal })
function fixture(source: string, version: number) {
  const book = { id: bookId, active_source_id: source, book_type: 'online', version, total_chapters: 1 } as Model<'Book'>
  const chapter = { chapter_index: 0, url: 'https://books.invalid/' + source, is_volume: false } as Model<'Chapter'>
  const toc = { book_id: bookId, source_id: source, source_version: 1, items: [chapter], total: 1 } as Model<'ChapterList'>
  const body = { chapter, source_id: source, source_version: 1, is_overridden: false, content: 'text-' + source } as Model<'ChapterContent'>
  const context = chapterContext(book, rules)
  const io: BootstrapIO = {
    fetchBook: async () => book, fetchChapters: async () => toc,
    fetchProgress: async () => progress, fetchReplaceRules: async () => [],
    readCachedBook: () => db.books.get(key),
    writeCachedBook: entry => persistCachedBook(entry, { isCurrent: () => true }),
    bookKey, chapterContext,
  }
  return { book, toc, body, context, io }
}
const a = fixture('A', 7), b = fixture('B', 8)
afterEach(async () => { await db.chapters.clear(); await db.books.clear() })
async function saveNew() {
  await loadBookBootstrap(request(), b.io)
  await putChapter(owner, bookId, 0, b.context, b.body)
  expect((await db.books.get(key))?.book.version).toBe(8)
  expect((await getChapter(owner, bookId, 0, b.context))?.content).toBe('text-B')
}
const offline = async (): Promise<never> => { throw new TypeError('network offline') }
async function offlineRead() {
  const state = await loadBookBootstrap(request(), { ...b.io, fetchBook: offline, fetchChapters: offline, fetchProgress: offline, fetchReplaceRules: offline })
  const context = chapterContext(state.book, state.rulesVersion)
  const result = await loadChapter({ ...request(), index: 0, context, preferCache: true, matches: body => matchesChapter(state.toc, 0, body) },
    { fetch: offline, read: getChapter, write: putChapter, cacheError: () => { throw Error('cache error') } })
  return result.result.content
}
test('S4-01 a delayed directory must not roll back a newer source', async () => {
  // Both requests remain valid in their respective tabs. Only delivery order differs.
  const gate = deferred<Model<'ChapterList'>>()
  const old = loadBookBootstrap(request(), { ...a.io, fetchChapters: () => gate.promise })
  await saveNew()
  expect(await offlineRead()).toBe('text-B')
  gate.resolve(a.toc)
  await old
  const cached = await db.books.get(key)
  const read = await offlineRead().catch(e => String(e.message))
  expect([cached?.book.active_source_id, cached?.book.version, read], 'S4-01 cached [source, version, offline read]').toEqual(['B', 8, 'text-B'])
})
test('S4-02 a delayed chapter must not overwrite the newer cached body', async () => {
  await loadBookBootstrap(request(), a.io)
  const gate = deferred<Model<'ChapterContent'>>()
  const old = loadChapter({ ...request(), index: 0, context: a.context, matches: body => matchesChapter(a.toc, 0, body) },
    { fetch: () => gate.promise, read: getChapter, write: putChapter, cacheError: () => { throw Error('cache error') } })
  await saveNew()
  expect(await offlineRead()).toBe('text-B')
  gate.resolve(a.body)
  await old
  const cached = await db.books.get(key)
  const row = await db.chapters.toCollection().first()
  const read = await offlineRead().catch(e => String(e.message))
  expect([cached?.book.version, row?.context, read], 'S4-02 cached [book version, body context, offline read]').toEqual([8, b.context, 'text-B'])
})
test('S4-02 a mismatched chapter rejects the entire directory update', async () => {
  await saveNew()
  const updated = { ...b.toc, source_version: 2 }
  expect(await persistCachedBook({ key, owner, book: b.book, toc: updated, rulesVersion: rules }, {
    chapter: { index: 0, context: a.context, content: a.body },
  })).toBe(false)
  expect((await db.books.get(key))?.toc.source_version).toBe(1)
  expect(await offlineRead()).toBe('text-B')
})
test('S4-03 selected row should be reachable on first mount', async () => {
  const chapters = Array.from({ length: 100 }, (_, id) =>
    ({ chapter_index: id, title: '第' + (id + 1) + '章', is_volume: false } as Model<'Chapter'>))
  const query = ref('无匹配项')
  const root = document.createElement('div')
  document.body.append(root)
  const app = createApp({ render: () => {
    const items = directoryEntries(chapters, query.value, false)
    return items.length ? h(VirtualList, { items, selected: 80 }) : h('p', '没有匹配的章节')
  } })
  try {
    app.mount(root)
    expect(root.querySelector('button')).toBeNull()
    // Manual editing in the search field, without pressing the dedicated Locate button.
    query.value = '第'
    await nextTick(); await nextTick()
    const focusable = root.querySelector('button[tabindex="0"]')?.textContent
    const current = root.querySelector('button[aria-current="true"]')?.textContent
    const list = root.querySelector<HTMLElement>('[role=list]')!
    expect(root.querySelectorAll('button').length).toBeGreaterThan(0)
    const tab = list.tabIndex
    // Control: after a scroll the same row is rendered by the virtual window.
    list.scrollTop = 80 * 44
    list.dispatchEvent(new Event('scroll'))
    await nextTick()
    expect(root.querySelector('button[aria-current="true"]')?.textContent).toBe('第81章')
    expect([focusable, current, tab], 'S4-03 first mount [tab stop, selected row, list tabindex]').toEqual(['第81章', '第81章', -1])
  } finally {
    app.unmount()
    root.remove()
  }
})
