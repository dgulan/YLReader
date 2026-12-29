import 'fake-indexeddb/auto'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { throwIfAborted } from '@/api/deadline'
import { setSession, type Model } from '@/api/client'
import { bookKey, chapterContext, clearBookCache, db } from '@/db/chapters'
import { loadBookBootstrap } from './bookBootstrap'
import { loadChapter } from './chapterLoading'
import { loadSearchCover, retainSearchCover } from '@/views/bookshelf/coverCache'

afterEach(() => {
  setSession(null)
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('Segment 5 audit fixes', () => {
  it('S5-P2-07: throwIfAborted falls back cleanly when native throwIfAborted is missing', () => {
    const controller = new AbortController()
    const legacySignal = Object.create(controller.signal, {
      throwIfAborted: { value: undefined },
    }) as AbortSignal
    expect(() => throwIfAborted(legacySignal)).not.toThrow()
    controller.abort(new Error('legacy-abort'))
    expect(() => throwIfAborted(legacySignal)).toThrow('legacy-abort')
  })

  it('S5-P1-02: clearBookCache preserves dirty local positions unless deletedBook is true', async () => {
    const owner = 'audit-s5-owner'
    const bookId = 'audit-s5-book'
    const key = bookKey(owner, bookId)
    const base = {
      book_id: bookId,
      chapter_index: 0,
      char_offset: 0,
      chapter_title: 'Ch 1',
      normalized_title: 'ch 1',
      chapter_ratio: 0,
      progress_percent: 0,
      version: 1,
      updated_at: '2026-01-01T00:00:00Z',
    } as Model<'Progress'>
    await db.positions.put({ key, owner, base, index: 2, offset: 42, dirty: true, writer: 'tab-a' })

    await clearBookCache(owner, bookId)
    const afterSwitch = await db.positions.get(key)
    expect(afterSwitch?.dirty).toBe(true)
    expect(afterSwitch?.index).toBe(2)

    await clearBookCache(owner, bookId, { deletedBook: true })
    expect(await db.positions.get(key)).toBeUndefined()
  })

  it('S5-P2-02: loadBookBootstrap persists updated rulesVersion when reusing cached TOC', async () => {
    const owner = 'audit-s5-rules-owner'
    const bookId = 'audit-s5-rules-book'
    setSession({ user: { id: owner, username: 'u', role: 'user', created_at: '' } })
    const book = {
      id: bookId,
      name: 'Test Book',
      book_type: 'online',
      active_source_id: 'src-1',
      version: 1,
      total_chapters: 2,
    } as Model<'Book'>
    const toc = {
      book_id: bookId,
      source_id: 'src-1',
      total: 2,
      items: [],
    } as Model<'ChapterList'>
    const progress = {
      book_id: bookId,
      chapter_index: 0,
      char_offset: 0,
      version: 1,
    } as Model<'Progress'>
    const written: Array<{ rulesVersion?: string }> = []
    const controller = new AbortController()
    const result = await loadBookBootstrap(
      { owner, bookId, local: undefined, signal: controller.signal },
      {
        fetchBook: async () => book,
        fetchChapters: async () => { throw new TypeError('offline') },
        fetchProgress: async () => progress,
        fetchReplaceRules: async () => [{
          id: 'rule-1',
          name: 'r',
          pattern: 'foo',
          replacement: 'bar',
          scope: 'content',
          is_enabled: true,
          order_index: 1,
        } as Model<'ReplaceRule'>],
        readCachedBook: async () => ({
          key: bookKey(owner, bookId),
          owner,
          book,
          toc,
          rulesVersion: 'r1:empty',
        }),
        writeCachedBook: async entry => { written.push(entry) },
        chapterContext,
        bookKey,
      },
    )
    expect(result.rulesVersion).toBeTruthy()
    expect(result.rulesVersion).not.toBe('r1:empty')
    expect(written).toHaveLength(1)
    expect(written[0]?.rulesVersion).toBe(result.rulesVersion)
  })

  it('S5-P2-03: loadChapter skips writing cache when live content mismatches directory row', async () => {
    const owner = 'audit-s5-content-owner'
    const bookId = 'audit-s5-content-book'
    setSession({ user: { id: owner, username: 'u', role: 'user', created_at: '' } })
    const write = vi.fn()
    const controller = new AbortController()
    const live = {
      book_id: bookId,
      source_id: 'src-1',
      content: 'Wrong chapter body',
      word_count: 18,
      is_overridden: false,
      chapter: { chapter_index: 1, title: 'Ch 3', url: 'https://example.com/c3' },
    } as unknown as Model<'ChapterContent'>

    const out = await loadChapter(
      {
        owner,
        bookId,
        context: 'src-1:1',
        index: 1,
        signal: controller.signal,
        matches: item => item.chapter?.url === 'https://example.com/c2',
      },
      {
        fetch: async () => live,
        read: async () => undefined,
        write,
        cacheError: vi.fn(),
      },
    )
    expect(out.mismatched).toBe(true)
    expect(write).not.toHaveBeenCalled()
  })

  it('S5-P1-01 & S5-P2-06: unpinning a search cover aborts its unreferenced pending request', async () => {
    const owner = 'audit-s5-cover-owner'
    setSession({ user: { id: owner, username: 'u', role: 'user', created_at: '' } })
    let capturedSignal: AbortSignal | undefined
    vi.stubGlobal('fetch', vi.fn((_url: string, opts?: RequestInit) => {
      capturedSignal = opts?.signal ?? undefined
      return new Promise<Response>(() => {})
    }))
    const release = retainSearchCover(owner, 'src-1', 'https://img.example.com/1.jpg', '')
    const pending = loadSearchCover(owner, 'src-1', 'https://img.example.com/1.jpg', '', true)
    const settled = pending.catch(() => 'aborted')
    await vi.waitFor(() => expect(capturedSignal).toBeDefined())
    expect(capturedSignal?.aborted).toBe(false)
    release()
    expect(capturedSignal?.aborted).toBe(true)
    expect(await settled).toBe('aborted')
  })
})
