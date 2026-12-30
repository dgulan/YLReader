import 'fake-indexeddb/auto'
import { reactive, ref } from 'vue'
import { beforeEach, afterAll, it, expect } from 'vitest'
import { db, putChapter, getChapter, putPosition, persistCachedBook, persistBookRulesVersion, contentRulesVersion, retainWindow, clearUserCache, clearBookCache, writePreferences, readPreferences } from './chapters'
import { rememberCacheJob } from '@/views/admin/cacheTask'
import type { Model } from '@/api/client'
const content: Model<'ChapterContent'> = { chapter: { id: 1, chapter_index: 0, sort_order: 0, title: '一', normalized_title: '一', url: 'local://book', is_volume: false, is_overridden: false, word_count: 2 }, content: '正文', word_count: 2, cached: false, is_overridden: false }
beforeEach(async () => { await db.open(); await db.chapters.clear(); await db.books.clear(); await db.positions.clear() })
afterAll(async () => { await db.delete() })
it('retires old body cache entries only for active content rules with numeric references', () => {
  const rule: Model<'ReplaceRule'> = {
    id: 'r', name: '章节', pattern: '([0-9]+)、', replacement: '第$1章', scope: 'content', is_enabled: true, order_index: 1,
  }
  expect(contentRulesVersion([rule])).toMatch(/^r2:/)
  expect(contentRulesVersion([{ ...rule, replacement: '章节' }])).toMatch(/^r1:/)
  expect(contentRulesVersion([{ ...rule, is_enabled: false }])).toBe('r1:empty')
  expect(contentRulesVersion([{ ...rule, scope: 'title' }])).toBe('r1:empty')
})
it('persists reactive book, TOC and chapter snapshots, including proxies inside shallow copies', async () => {
  const progress = reactive({ book_id: 'book', chapter_index: 0, char_offset: 1, chapter_ratio: 0.5, version: 3 })
  const book = ref<Model<'Book'>>({
    id: 'book', name: '书', author: '', book_type: 'online', active_source_id: 'source', status: 'unknown',
    total_chapters: 1, version: 1, created_at: '', updated_at: '', progress, latest_chapter_at: null,
  })
  const chapter = reactive({ ...content.chapter, url: 'https://fixture.invalid/1' })
  const toc = reactive<Model<'ChapterList'>>({ book_id: 'book', source_id: 'source', total: 1, items: [chapter] })
  const entry = { owner: 'a', key: 'a:book', book: book.value, toc }
  expect(await persistCachedBook(entry)).toBe(true)
  expect(await persistBookRulesVersion('a', book.value, 'r1:empty')).toBe(true)
  await putPosition({ owner: entry.owner, key: entry.key, base: progress, index: 0, offset: 1, dirty: false })
  const refreshed = { ...entry, book: { ...book.value }, toc: { ...toc, source_version: 2 } }
  const body = reactive({ ...content, chapter })
  expect(await persistCachedBook(refreshed, {
    requireSameBookContext: true, requireExisting: true,
    chapter: { index: 0, context: 'source:1:r1:empty', content: body },
  })).toBe(true)
  progress.char_offset = 2
  chapter.title = '已修改'
  const stored = await db.books.get(entry.key)
  expect((await db.positions.get(entry.key))?.base.char_offset).toBe(1)
  expect(stored?.book.progress?.char_offset).toBe(1)
  expect(stored?.book.latest_chapter_at).toBeNull()
  expect(stored?.rulesVersion).toBe('r1:empty')
  expect(stored?.toc.source_version).toBe(2)
  expect(stored?.toc.items.map(item => item.title)).toEqual(['一'])
  expect((await getChapter('a', 'book', 0, 'source:1:r1:empty'))?.chapter.title).toBe('一')
})
it('isolates cached chapters by user and active source context', async () => {
  await putChapter('a', 'book', 0, 'source-a:1', content)
  expect((await getChapter('a', 'book', 0, 'source-a:1'))?.content).toBe('正文')
  expect(await getChapter('b', 'book', 0, 'source-a:1')).toBeUndefined()
  expect(await getChapter('a', 'book', 0, 'source-b:1')).toBeUndefined()
})
it('retains only the current chapter and two neighbors on either side', async () => {
  for (let i = 0; i < 9; i++) await putChapter('a', 'book', i, 'source:1', content)
  await retainWindow('a', 'book', 4)
  expect((await db.chapters.toArray()).map(c => c.index)).toEqual([2, 3, 4, 5, 6])
})
it('clears one users offline data without deleting another users chapters', async () => {
  await putChapter('a', 'book', 0, 'x', content); await putChapter('b', 'book', 0, 'x', content)
  await db.positions.put({ key: 'a:book', owner: 'a', base: { book_id: 'book', chapter_index: 0, char_offset: 0, chapter_ratio: 0, version: 2 }, index: 1, offset: 5, dirty: true })
  await clearUserCache('a')
  expect(await db.positions.count()).toBe(0); expect(await db.chapters.count()).toBe(1); expect((await db.chapters.toArray())[0]?.owner).toBe('b')
})

it('invalidates only the switched book and leaves other books and accounts intact', async () => {
  await putChapter('a', 'one', 0, 'old', content); await putChapter('a', 'two', 0, 'other', content); await putChapter('b', 'one', 0, 'other', content)
  await db.jobs.put({ key: 'a:one', owner: 'a', bookId: 'one', job: { id: 'inflight', type: 'full_cache', status: 'running', progress: 1, created_at: '' } })
  await clearBookCache('a', 'one')
  expect((await db.jobs.get('a:one'))?.job.id).toBe('inflight')
  expect(await getChapter('a', 'one', 0, 'old')).toBeUndefined(); expect(await db.chapters.count()).toBe(2)
})

it('persists reactive cache jobs and preferences with nested proxies without DataCloneError', async () => {
  const nestedJob = reactive({
    id: 'job-proxy', type: 'full_cache', status: 'running', progress: 10, created_at: '',
    payload: reactive({ from: 0, to: 10 }),
  }) as unknown as Model<'Job'>
  await rememberCacheJob('a', 'book-proxy', nestedJob)
  expect((await db.jobs.get('a:book-proxy'))?.job.id).toBe('job-proxy')

  const reactivePrefs = reactive({
    owner: 'a',
    values: reactive({ theme: 'paper' as const, fontSize: 18 }),
    pending: reactive({ 'reader.font_size': 18 }),
  })
  await db.transaction('rw', [db.preferences, db.preferenceProtections], () =>
    writePreferences(reactivePrefs, undefined),
  )
  const loaded = await readPreferences('a')
  expect(loaded?.values.fontSize).toBe(18)
  expect(loaded?.pending['reader.font_size']).toBe(18)
})
