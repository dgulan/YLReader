import 'fake-indexeddb/auto'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { setSession, type Model } from '@/api/client'
import { loadBookBootstrap, type BootstrapIO } from './bookBootstrap'

function bootstrap(bookSource: string, directorySource: string) {
  const user = { id: 'fixture-owner', username: 'reader', role: 'user' as const, token_version: 1, created_at: '' }
  setSession({ access_token: 'fixture-access', refresh_token: 'fixture-refresh', token_type: 'Bearer', expires_in: 600, user })
  const bookId = 'fixture-book'
  const book = { id: bookId, book_type: 'online', name: '样书', active_source_id: bookSource, total_chapters: 2 } as Model<'Book'>
  const toc = { book_id: bookId, source_id: directorySource, total: 1, items: [] } as Model<'ChapterList'>
  const progress = { book_id: bookId, version: 2, chapter_index: 0, char_offset: 3 } as Model<'Progress'>
  const writeCachedBook = vi.fn<BootstrapIO['writeCachedBook']>().mockResolvedValue(undefined)
  const deps: BootstrapIO = {
    fetchBook: vi.fn().mockResolvedValue(book),
    fetchChapters: vi.fn().mockResolvedValue(toc),
    fetchProgress: vi.fn().mockResolvedValue(progress),
    readCachedBook: vi.fn(),
    writeCachedBook,
    chapterContext: v => v.active_source_id ?? '',
    bookKey: (owner, id) => owner + ':' + id,
  }
  const opened = loadBookBootstrap({ owner: user.id, bookId, local: undefined, signal: new AbortController().signal }, deps)
  return { opened, writeCachedBook, toc, progress }
}

afterEach(() => setSession(null))

describe('TestOPT15ReaderCatalogIdentity', () => {
  it('rejects_new_directory_under_old_source', async () => {
    const { opened, writeCachedBook } = bootstrap('source-old', 'source-new')
    const outcome = await opened.then(() => 'resolved', error => String(error))
    expect(outcome, 'OPT15_READER_CATALOG_IDENTITY: mixed old metadata and new catalog').toContain('书源已变化')
    expect(writeCachedBook).not.toHaveBeenCalled()
  })
  it('rejects_old_directory_under_new_source', async () => {
    const { opened, writeCachedBook } = bootstrap('source-new', 'source-old')
    const outcome = await opened.then(() => 'resolved', error => String(error))
    expect(outcome, 'OPT15_READER_CATALOG_IDENTITY: mixed new metadata and old catalog').toContain('书源已变化')
    expect(writeCachedBook).not.toHaveBeenCalled()
  })
  it('writes_a_consistent_directory_control', async () => {
    const { opened, writeCachedBook, toc, progress } = bootstrap('source-same', 'source-same')
    const result = await opened
    expect(result.book.active_source_id).toBe('source-same')
    expect(result.toc).toEqual(toc)
    expect(result.progress).toEqual(progress)
    expect(result.book.total_chapters).toBe(1)
    expect(writeCachedBook).toHaveBeenCalledOnce()
  })
})
