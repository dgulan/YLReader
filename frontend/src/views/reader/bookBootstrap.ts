import { ApiError, type Model } from '@/api/client'
import { RequestDeadlineError } from '@/api/deadline'
import { contentRulesVersion, readingCacheValidity } from '@/db/chapters'
import type { CachedBook, LocalPosition } from '@/db/chapters'
import { canReadOffline, isOnlineSourceDomainError } from './offline'

function offlineBootstrapError(cause: unknown): Error {
  if (cause instanceof RequestDeadlineError) return new Error('网络连接超时；尚无离线记录，请联网打开这本书')
  if (cause instanceof TypeError) return new Error('网络连接中断；尚无离线记录，请联网打开这本书')
  if (cause instanceof ApiError && [502, 503, 504].includes(cause.status)) {
    return new Error(`服务暂不可用（${cause.status}）；尚无离线记录，请联网打开这本书`)
  }
  return new Error('尚无离线记录，请联网打开这本书')
}

export interface BootstrapIO {
  fetchBook: (bookId: string, signal: AbortSignal) => Promise<Model<'Book'>>
  onBookLoaded?: (book: Model<'Book'>) => void
  fetchChapters: (bookId: string, signal: AbortSignal) => Promise<Model<'ChapterList'>>
  fetchProgress: (bookId: string, signal: AbortSignal) => Promise<Model<'Progress'>>
  fetchReplaceRules?: (signal: AbortSignal) => Promise<Model<'ReplaceRule'>[]>
  readCachedBook: (owner: string, bookId: string) => Promise<CachedBook | undefined>
  writeCachedBook: (entry: CachedBook) => Promise<unknown>
  chapterContext: (book: Model<'Book'>, rulesVersion?: string) => string
  bookKey: (owner: string, bookId: string) => string
}

export interface BootstrapRequest {
  readonly owner: string
  readonly bookId: string
  readonly local: LocalPosition | undefined
  readonly signal: AbortSignal
}

export type RulesVersionState = 'confirmed' | 'offline_cached' | 'unknown'

export interface BootstrapResult {
  book: Model<'Book'>
  toc: Model<'ChapterList'>
  progress: Model<'Progress'>
  offline: boolean
  rulesVersion?: string
  rulesState: RulesVersionState
}

/** Resolve book metadata, directory and progress without letting a recoverable TOC failure discard cached reading state. */
export async function loadBookBootstrap(request: BootstrapRequest, io: BootstrapIO): Promise<BootstrapResult> {
  const { owner, bookId, local, signal } = request
  const check = readingCacheValidity(owner, bookId, signal)
  check()

  const bookRequest = io.fetchBook(bookId, signal)
  const rulesRequest = io.fetchReplaceRules
    ? io.fetchReplaceRules(signal).then(
      rules => Array.isArray(rules)
        ? { ok: true as const, version: contentRulesVersion(rules) }
        : { ok: false as const, version: undefined },
      () => ({ ok: false as const, version: undefined }),
    )
    : Promise.resolve({ ok: false as const, version: undefined })
  const readingRequests = Promise.allSettled([
    io.fetchChapters(bookId, signal),
    io.fetchProgress(bookId, signal),
  ])
  let liveBook: Model<'Book'> | undefined
  let bookError: unknown
  try {
    liveBook = await bookRequest
  } catch (error) {
    check()
    if (!canReadOffline(error)) throw error
    bookError = error
  }
  check()

  if (!liveBook) {
    const cached = await io.readCachedBook(owner, bookId).catch(() => {
      check()
      throw new Error('本机目录缓存不可用，请联网后重试')
    })
    check()
    if (!cached || !local) {
      if (isOnlineSourceDomainError(bookError)) throw bookError
      throw offlineBootstrapError(bookError)
    }
    return {
      book: cached.book,
      toc: cached.toc,
      progress: local.base,
      offline: true,
      rulesVersion: cached.rulesVersion,
      rulesState: 'offline_cached',
    }
  }

  io.onBookLoaded?.(liveBook)
  const [[tocResult, progressResult], rulesOutcome] = await Promise.all([readingRequests, rulesRequest])
  check()

  if (progressResult.status === 'rejected' && !canReadOffline(progressResult.reason)) {
    throw progressResult.reason
  }
  if (tocResult.status === 'rejected' && !canReadOffline(tocResult.reason)) {
    throw tocResult.reason
  }

  let progress: Model<'Progress'>
  let offline = false
  if (progressResult.status === 'fulfilled') {
    progress = progressResult.value
  } else {
    if (!local) {
      if (isOnlineSourceDomainError(progressResult.reason)) throw progressResult.reason
      throw offlineBootstrapError(progressResult.reason)
    }
    progress = local.base
    offline = true
  }

  const priorCached = !io.fetchReplaceRules || rulesOutcome.ok
    ? undefined
    : await Promise.resolve(io.readCachedBook(owner, bookId)).catch(() => undefined)
  check()
  let rulesVersion: string | undefined
  let rulesState: RulesVersionState
  if (!io.fetchReplaceRules) {
    rulesVersion = undefined
    rulesState = 'confirmed'
  } else if (rulesOutcome.ok) {
    rulesVersion = rulesOutcome.version
    rulesState = 'confirmed'
  } else if (offline) {
    rulesVersion = priorCached?.rulesVersion
    rulesState = 'offline_cached'
  } else {
    // Online bootstrap succeeded, but replace rules could not be confirmed.
    // Do not reuse a potentially stale rulesVersion for live reads/writes.
    rulesVersion = undefined
    rulesState = 'unknown'
  }
  const persistedRulesVersion = rulesOutcome.ok ? rulesVersion : priorCached?.rulesVersion

  let toc: Model<'ChapterList'>
  if (tocResult.status === 'fulfilled') {
    toc = tocResult.value
    if (liveBook.book_type === 'online' && liveBook.active_source_id && toc.source_id !== liveBook.active_source_id) {
      throw new Error('书源已变化，请重新打开这本书')
    }
    liveBook = { ...liveBook, total_chapters: toc.total }
    await io.writeCachedBook({
      key: io.bookKey(owner, bookId),
      owner,
      book: liveBook,
      toc,
      ...(persistedRulesVersion ? { rulesVersion: persistedRulesVersion } : {}),
    }).catch(() => undefined)
    check()
  } else {
    const cached = priorCached ?? await io.readCachedBook(owner, bookId).catch(() => undefined)
    check()
    if (cached) {
      if (io.chapterContext(liveBook) !== io.chapterContext(cached.book)) {
        if (isOnlineSourceDomainError(tocResult.reason)) throw tocResult.reason
        throw new Error('书源或书籍已变化，尚无新版本缓存，请联网重试')
      }
      toc = cached.toc
      liveBook = { ...liveBook, total_chapters: toc.total }
      // Persist newly confirmed content rulesVersion alongside reused cached TOC
      // so chapters cached under the new rules remain readable when offline.
      if (rulesOutcome.ok && rulesVersion && cached.rulesVersion !== rulesVersion) {
        await io.writeCachedBook({
          ...cached,
          book: liveBook,
          rulesVersion,
        }).catch(() => undefined)
        check()
      }
    } else if (liveBook.total_chapters > 0) {
      // Live book and progress succeeded; synthesize a minimal TOC so cached/live chapter content can still open.
      toc = {
        book_id: liveBook.id,
        source_id: liveBook.active_source_id ?? '',
        total: liveBook.total_chapters,
        items: [],
      }
    } else if (isOnlineSourceDomainError(tocResult.reason) || local) {
      throw tocResult.reason
    } else {
      throw offlineBootstrapError(tocResult.reason)
    }
  }

  return {
    book: liveBook,
    toc,
    progress,
    offline,
    rulesVersion,
    rulesState,
  }
}
