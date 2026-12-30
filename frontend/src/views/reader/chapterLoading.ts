import type { Model } from '@/api/client'
import { readingCacheValidity } from '@/db/chapters'
import { canReadOffline, isOnlineSourceDomainError } from './offline'

export function isSyntheticDirectory(toc: Model<'ChapterList'> | undefined): boolean {
  return Boolean(toc && toc.items.length === 0 && toc.total > 0)
}

// Older offline snapshots have no source revision. Once a live directory
// supplies it, a body without the same revision must be fetched again.
export function matchesChapter(
  toc: Model<'ChapterList'> | undefined,
  index: number,
  body: Model<'ChapterContent'>,
  options?: { requireRow?: boolean },
) {
  if (!toc || isSyntheticDirectory(toc)) return !options?.requireRow
  const row = toc.items.find(c => c.chapter_index === index && !c.is_volume)
  if (!row) {
    if (options?.requireRow) return false
    const readableCount = toc.items.filter(c => !c.is_volume).length
    if (readableCount >= toc.total) return false
    return true
  }
  if (row.url && body.chapter?.url && row.url !== body.chapter.url) return false
  const active = row.override_status ? row.override_status === 'active' : Boolean(row.is_overridden)
  if (active !== Boolean(body.is_overridden)) return false
  const version = active ? row.override_source_version : toc.source_version
  if (version != null && version !== body.source_version) return false
  if (!active) return !toc.source_id || !body.source_id || toc.source_id === body.source_id
  return (!row.override_source_id || row.override_source_id === body.source_id) &&
    (!row.override_url || row.override_url === body.chapter?.override_url)
}

export interface ChapterRequest {
  readonly owner: string
  readonly bookId: string
  readonly context: string
  readonly index: number
  readonly signal: AbortSignal
  readonly refresh?: boolean
  readonly preferCache?: boolean
  readonly skipLocal?: boolean
  readonly skipCacheWrite?: boolean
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
  const { owner, bookId, context, index, signal, refresh, preferCache, skipLocal, skipCacheWrite, matches } = request
  const check = readingCacheValidity(owner, bookId, signal)
  check()
  if (!refresh && !skipLocal && preferCache) {
    const cached = await io.read(owner, bookId, index, context).catch(() => undefined)
    check()
    if (cached && (!matches || matches(cached))) return { result: cached, cached: true }
  }
  let result: Model<'ChapterContent'>
  try { result = await io.fetch(bookId, index, signal, refresh) }
  catch (error) {
    check()
    if (refresh || skipLocal || !canReadOffline(error)) throw error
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
  if (!skipCacheWrite) {
    try { await io.write(owner, bookId, index, context, result) }
    catch { check(); io.cacheError() }
    check()
  }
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
