import type { Model } from '@/api/client'
import { readingCacheValidity } from '@/db/chapters'
import { canReadOffline, isOnlineSourceDomainError } from './offline'

export interface ChapterRequest {
  readonly owner: string
  readonly bookId: string
  readonly context: string
  readonly index: number
  readonly signal: AbortSignal
  readonly refresh?: boolean
  readonly preferCache?: boolean
  readonly matches?: (cached: Model<'ChapterContent'>) => boolean
}
interface ChapterIO {
  fetch: (book: string, index: number, signal: AbortSignal, refresh?: boolean) => Promise<Model<'ChapterContent'>>
  read: (owner: string, book: string, index: number, context: string) => Promise<Model<'ChapterContent'> | undefined>
  write: (owner: string, book: string, index: number, context: string, content: Model<'ChapterContent'>) => Promise<unknown>
  cacheError: () => void
}
export async function loadChapter(request: ChapterRequest, io: ChapterIO) {
  // Destructure before awaiting even if a caller passes a reactive object.
  const { owner, bookId, context, index, signal, refresh, preferCache, matches } = request
  const check = readingCacheValidity(owner, bookId, signal)
  check()
  if (!refresh && preferCache) {
    const cached = await io.read(owner, bookId, index, context).catch(() => undefined)
    check()
    if (cached && (!matches || matches(cached))) return { result: cached, cached: true }
  }
  let result: Model<'ChapterContent'>
  try { result = await io.fetch(bookId, index, signal, refresh) }
  catch (error) {
    check()
    if (refresh || !canReadOffline(error)) throw error
    const cached = await io.read(owner, bookId, index, context).catch(() => {
      check()
      throw new Error('本机章节缓存不可用，请联网后重试')
    })
    check()
    if (!cached || (matches && !matches(cached))) {
      if (isOnlineSourceDomainError(error)) throw error
      throw new Error('当前章节未缓存，请联网后重试')
    }
    return { result: cached, cached: true }
  }
  check()
  if (matches && !matches(result)) {
    return { result, cached: false, mismatched: true as const }
  }
  try { await io.write(owner, bookId, index, context, result) }
  catch { check(); io.cacheError() }
  check()
  return { result, cached: false }
}

export async function preloadChapters(indices: readonly number[], signal: AbortSignal, load: (index: number) => Promise<unknown>) {
  let next = 0
  async function worker() {
    while (!signal.aborted && next < indices.length) {
      const index = indices[next++]!
      try { await load(index) } catch { /* Neighbor failures never replace current content. */ }
    }
  }
  await Promise.all([worker(), worker()])
}
