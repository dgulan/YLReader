import { describe, it, expect, vi } from 'vitest'
import type { Model } from '@/api/client'
import { loadChapter, matchesChapter, preloadChapters, type ChapterRequest } from './chapterLoading'

const content = { content: '原书正文😀' } as Model<'ChapterContent'>
function deferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>(r => { resolve = r })
  return { promise, resolve }
}
function fixture() {
  const controller = new AbortController()
  const request: ChapterRequest = { owner: 'user-a', bookId: 'book-a', context: 'source-a:1', index: 5, signal: controller.signal }
  const io = { fetch: vi.fn(async () => content), read: vi.fn(async () => content), write: vi.fn(async () => {}), cacheError: vi.fn() }
  return { controller, request, io }
}

describe('chapter request ownership and cancellation', () => {
  it('uses the original book and source even if reactive caller fields change during fetch', async () => {
    const { request, io } = fixture(), pending = deferred<Model<'ChapterContent'>>()
    io.fetch.mockImplementation(() => pending.promise)
    const result = loadChapter(request, io)
    Object.assign(request, { owner: 'user-b', bookId: 'book-b', context: 'source-b:2', index: 9 })
    pending.resolve(content)
    expect((await result).cached).toBe(false)
    expect(io.write).toHaveBeenCalledExactlyOnceWith('user-a', 'book-a', 5, 'source-a:1', content)
  })
  it('discards a late response even when the fetch implementation ignores cancellation', async () => {
    const { request, io, controller } = fixture(), pending = deferred<Model<'ChapterContent'>>()
    io.fetch.mockImplementation(() => pending.promise)
    const result = loadChapter(request, io)
    controller.abort(); pending.resolve(content)
    await expect(result).rejects.toMatchObject({ name: 'AbortError' })
    expect(io.write).not.toHaveBeenCalled(); expect(io.read).not.toHaveBeenCalled()
  })
  it('skips stale local bodies after a mutation but allows the server to reuse its trial fetch', async () => {
    const { request, io } = fixture()
    const update = { ...request, preferCache: true, skipLocal: true }
    await loadChapter(update, io)
    expect(io.fetch).toHaveBeenCalledWith(request.bookId, request.index, request.signal, undefined)
    io.fetch.mockRejectedValue(new TypeError('offline'))
    await expect(loadChapter(update, io)).rejects.toThrow('offline')
    expect(io.read).not.toHaveBeenCalled()
  })
  it('uses only the matching offline cache for network errors', async () => {
    const { request, io } = fixture()
    io.fetch.mockRejectedValue(new TypeError('offline'))
    expect(await loadChapter(request, io)).toEqual({ result: content, cached: true })
    expect(io.read).toHaveBeenCalledExactlyOnceWith('user-a', 'book-a', 5, 'source-a:1')
    expect(io.write).not.toHaveBeenCalled()
  })
  it('requests a fresh copy and updates the offline cache after success', async () => {
    const { request, io } = fixture()
    const refreshed = { ...content, content: '更新后的完整正文' }
    io.fetch.mockResolvedValue(refreshed)
    const result = await loadChapter({ ...request, refresh: true }, io)
    expect(io.fetch).toHaveBeenCalledExactlyOnceWith(request.bookId, request.index, request.signal, true)
    expect(io.read).not.toHaveBeenCalled()
    expect(io.write).toHaveBeenCalledExactlyOnceWith(request.owner, request.bookId, request.index, request.context, refreshed)
    expect(result).toEqual({ result: refreshed, cached: false })
  })
  it('reports a refresh failure and keeps the offline copy', async () => {
    const { request, io } = fixture()
    io.fetch.mockRejectedValue(new TypeError('offline'))
    await expect(loadChapter({ ...request, refresh: true }, io)).rejects.toThrow('offline')
    expect(io.read).not.toHaveBeenCalled()
    expect(io.write).not.toHaveBeenCalled()
  })
  it('does not fall back for server errors or canceled network failures', async () => {
    const { request, io, controller } = fixture()
    io.fetch.mockRejectedValue(new Error('server failure'))
    await expect(loadChapter(request, io)).rejects.toThrow('server failure')
    controller.abort()
    await expect(loadChapter(request, io)).rejects.toMatchObject({ name: 'AbortError' })
    expect(io.read).not.toHaveBeenCalled()
  })
  it('ignores canceled cache completions and does not report a spurious cache error', async () => {
    const { request, io, controller } = fixture(), pending = deferred<void>()
    io.write.mockImplementation(() => pending.promise)
    const result = loadChapter(request, io)
    await vi.waitFor(() => expect(io.write).toHaveBeenCalledTimes(1))
    controller.abort(); pending.resolve()
    await expect(result).rejects.toMatchObject({ name: 'AbortError' })
    expect(io.cacheError).not.toHaveBeenCalled()
  })
  it('preserves online content when storage is unavailable', async () => {
    const { request, io } = fixture()
    io.write.mockRejectedValue(new Error('quota'))
    expect(await loadChapter(request, io)).toEqual({ result: content, cached: false })
    expect(io.cacheError).toHaveBeenCalledTimes(1)
  })
})

describe('neighbor preloading', () => {
  it('limits concurrency to two and continues after a failed neighbor', async () => {
    const controller = new AbortController(), gates = [deferred<void>(), deferred<void>()]
    let running = 0, peak = 0
    const load = vi.fn(async (i: number) => {
      running++; peak = Math.max(peak, running)
      try { if (i < 2) await gates[i]!.promise; if (i === 2) throw new Error('unavailable') }
      finally { running-- }
    })
    const done = preloadChapters([0, 1, 2, 3], controller.signal, load)
    expect(load.mock.calls.map(([i]) => i)).toEqual([0, 1])
    gates[0]!.resolve(); gates[1]!.resolve(); await done
    expect(peak).toBe(2); expect(load.mock.calls.map(([i]) => i)).toEqual([0, 1, 2, 3])
  })
  it('never starts queued neighbors after cancellation', async () => {
    const controller = new AbortController(), gate = deferred<void>()
    const load = vi.fn(() => gate.promise)
    const done = preloadChapters([1, 2, 3, 4], controller.signal, load)
    controller.abort(); gate.resolve(); await done
    expect(load).toHaveBeenCalledTimes(2)
    await preloadChapters([5], controller.signal, load)
    expect(load).toHaveBeenCalledTimes(2)
  })
})

describe('cache preference after an offline bootstrap', () => {
  it('opens the matching cached chapter without a network call', async () => {
    const { request, io } = fixture()
    expect(await loadChapter({ ...request, preferCache: true }, io)).toEqual({ result: content, cached: true })
    expect(io.fetch).not.toHaveBeenCalled(); expect(io.write).not.toHaveBeenCalled()
  })
  it.each(['miss', 'read-error'])('uses the original network path when cache is %s', async kind => {
    const { request, io } = fixture()
    if (kind === 'read-error') io.read.mockRejectedValueOnce(new Error('storage unavailable'))
    else io.read.mockResolvedValueOnce(undefined as unknown as typeof content)
    expect(await loadChapter({ ...request, preferCache: true }, io)).toEqual({ result: content, cached: false })
    expect(io.fetch).toHaveBeenCalledTimes(1)
  })
  it('ignores cache preference for explicit refresh', async () => {
    const { request, io } = fixture()
    expect((await loadChapter({ ...request, preferCache: true, refresh: true }, io)).cached).toBe(false)
    expect(io.read).not.toHaveBeenCalled(); expect(io.fetch).toHaveBeenCalledExactlyOnceWith(request.bookId, request.index, request.signal, true)
  })
  it('discards cache completion after cancellation before starting a network request', async () => {
    const { request, io, controller } = fixture(), pending = deferred<typeof content>()
    io.read.mockReturnValueOnce(pending.promise)
    const work = loadChapter({ ...request, preferCache: true }, io)
    controller.abort(); pending.resolve(content)
    await expect(work).rejects.toMatchObject({ name: 'AbortError' }); expect(io.fetch).not.toHaveBeenCalled()
  })
})

describe('FM-1 realtime directory mismatch', () => {
  it('rejects a stale cached chapter and fetches replacement', async () => {
    const { request, io } = fixture()
    const fresh = { ...content, content: 'fresh' }
    io.fetch.mockResolvedValue(fresh)
    const checked = { ...request, preferCache: true, matches: (cached: Model<'ChapterContent'>) => cached.content === 'fresh' }
    expect(await loadChapter(checked, io)).toEqual({ result: fresh, cached: false })
  })
  it('refuses stale cache even when network fails', async () => {
    const { request, io } = fixture()
    io.fetch.mockRejectedValue(new TypeError('offline'))
    const checked = { ...request, preferCache: true, matches: () => false }
    await expect(loadChapter(checked, io)).rejects.toThrow('当前章节未缓存')
  })
})

describe('effective chapter identity', () => {
  const chapter: Model<'Chapter'> = { id: 1, chapter_index: 5, title: '五', normalized_title: '5',
    is_volume: false, is_overridden: false, sort_order: 5, word_count: 1, url: 'https://a.invalid/5' }
  const toc: Model<'ChapterList'> = { book_id: 'book-a', source_id: 'a', source_version: 2, total: 1, items: [chapter] }
  const active = { ...chapter, is_overridden: true, override_status: 'active' as const,
    override_source_id: 'b', override_source_version: 7, override_url: 'https://b.invalid/5' }
  const primary = { ...content, chapter, source_id: 'a', source_version: 2, is_overridden: false }
  const alternate = { ...primary, chapter: active, is_overridden: true, source_id: 'b', source_version: 7 }

  it('writes the override once and reuses it offline only for the same target and source revision', async () => {
    const { request, io } = fixture()
    const matches = (body: Model<'ChapterContent'>) => matchesChapter({ ...toc, items: [active] }, 5, body)
    io.fetch.mockResolvedValue(alternate)
    await loadChapter({ ...request, matches }, io)
    expect(io.write).toHaveBeenCalledOnce()
    io.read.mockResolvedValue(alternate)
    io.fetch.mockRejectedValue(new TypeError('offline'))
    expect((await loadChapter({ ...request, matches }, io)).cached).toBe(true)
    expect(matches({ ...alternate, chapter })).toBe(false)
    expect(matches({ ...alternate, chapter: { ...active, override_url: 'https://b.invalid/old' } })).toBe(false)
    expect(matches({ ...alternate, source_version: 6 })).toBe(false)
  })

  it('handles stale records from both old and current directories as inactive', () => {
    for (const is_overridden of [true, false]) {
      const stale = { ...toc, items: [{ ...active, is_overridden, override_status: 'stale' as const }] }
      expect(matchesChapter(stale, 5, primary)).toBe(true)
      expect(matchesChapter(stale, 5, alternate)).toBe(false)
    }
  })

  it('rejects old rule versions even when the book version and logical URL have not changed', async () => {
    const { request, io } = fixture()
    io.read.mockResolvedValue({ ...primary, source_version: 1, content: 'old' })
    io.fetch.mockResolvedValue(primary)
    const matches = (body: Model<'ChapterContent'>) => matchesChapter(toc, 5, body)
    expect(await loadChapter({ ...request, preferCache: true, matches }, io)).toMatchObject({ result: primary, cached: false })
    expect(io.fetch).toHaveBeenCalledOnce()
    expect(matches({ ...primary, source_version: undefined })).toBe(false)
    expect(matchesChapter({ ...toc, source_version: undefined }, 5, { ...primary, source_version: undefined })).toBe(true)
  })
})
