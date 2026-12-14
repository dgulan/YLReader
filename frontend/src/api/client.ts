import type { components } from './schema'
import { withDeadline } from './deadline'
export type Model<K extends keyof components['schemas']> = components['schemas'][K]
type Session = Model<'TokensResponse'>
const sessionKey = 'yreader-session'
const uncertainOwnerKey = 'yreader-refresh-uncertain-owner'
export const sessionEvents = new EventTarget()
let sessionGeneration = 0
let sessionStorageInvalidated = false

export function getSessionGeneration() { return sessionGeneration }

export function getSession(): Session | null {
  if (sessionStorageInvalidated) return null
  try { const value = sessionStorage.getItem(sessionKey); const parsed = value ? JSON.parse(value) as Partial<Session> : null; return parsed && typeof parsed.access_token === 'string' && typeof parsed.refresh_token === 'string' && typeof parsed.user?.id === 'string' ? parsed as Session : null } catch { return null }
}
export function setSession(value: Session | null) {
  const previousOwner = getSession()?.user.id
  try {
    if (value) sessionStorage.setItem(sessionKey, JSON.stringify(value))
    else sessionStorage.removeItem(sessionKey)
    sessionStorage.removeItem(uncertainOwnerKey)
    sessionStorageInvalidated = false
  } catch {
    // Storage may still contain credentials. Keep them invalid for this page.
    sessionStorageInvalidated = true
    if (value) throw new Error('无法保存登录状态，请重试')
  } finally {
    if (sessionStorageInvalidated || previousOwner !== value?.user.id) sessionGeneration++
    uncertainRefresh = undefined
    sessionEvents.dispatchEvent(new Event('change'))
  }
}
export class ApiError extends Error {
  constructor(public status: number, public code: string, public data: unknown) { super(code) }
}
let refreshing: { generation: number; token: string; task: Promise<void> } | undefined
let uncertainRefresh: string | undefined
async function refresh(waitSignal?: AbortSignal) {
  waitSignal?.throwIfAborted()
  const prior = getSession()
  if (!prior) throw new ApiError(401, 'unauthorized', null)
  const generation = sessionGeneration
  const current = () => sessionGeneration === generation && getSession()?.refresh_token === prior.refresh_token
  let persistedUncertainty = false
  try { persistedUncertainty = sessionStorage.getItem(uncertainOwnerKey) === prior.user.id } catch { /* Runtime latch still fails closed. */ }
  if (uncertainRefresh === prior.refresh_token || persistedUncertainty) throw new ApiError(503, 'session_refresh_uncertain', null)
  if (!refreshing || refreshing.generation !== generation || refreshing.token !== prior.refresh_token) {
    const entry = { generation, token: prior.refresh_token, task: Promise.resolve() }
    entry.task = (async () => {
      const next = await withDeadline(async signal => {
        if (!current()) return undefined
        const r = await fetch('/api/v1/auth/refresh', { method: 'POST', signal, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ refresh_token: prior.refresh_token }) })
        signal.throwIfAborted()
        if (!current()) return undefined
        if (!r.ok) {
          if (r.status === 401) setSession(null)
          throw new ApiError(r.status, 'session_refresh_failed', null)
        }
        const value = await r.json() as Session
        signal.throwIfAborted()
        if (!value?.access_token || !value.refresh_token || value.user?.id !== prior.user.id) throw new Error('invalid refresh response')
        return value
      })
      if (!next) return
      if (current()) setSession(next)
    })().catch(error => {
      if (!current()) return
      if (!(error instanceof ApiError && error.status >= 400 && error.status < 500)) {
        uncertainRefresh = prior.refresh_token
        try { sessionStorage.setItem(uncertainOwnerKey, prior.user.id) } catch { /* No extra credential is persisted. */ }
        throw new ApiError(503, 'session_refresh_uncertain', null)
      }
      throw error
    }).finally(() => { if (refreshing === entry) refreshing = undefined })
    refreshing = entry
  }
  const task = refreshing.task
  if (!waitSignal) return task

  let abort!: () => void
  const canceled = new Promise<never>((_, reject) => {
    abort = () => reject(waitSignal.reason)
    waitSignal.addEventListener('abort', abort, { once: true })
    if (waitSignal.aborted) abort()
  })
  try { await Promise.race([task, canceled]) }
  finally { waitSignal.removeEventListener('abort', abort) }
}
function assertSessionGeneration(generation: number) {
  if (generation !== sessionGeneration) throw new ApiError(401, 'unauthorized', null)
}

async function requestResponse(path: string, options: RequestInit, retry: boolean, generation = sessionGeneration): Promise<Response> {
	path = path.trim()
	const pathname = path.split(/[?#]/, 1)[0]!
  options.signal?.throwIfAborted()
  const before = getSession()
  const headers = new Headers(options.headers)
  if (before) headers.set('Authorization', `Bearer ${before.access_token}`)
  const r = await fetch(`/api/v1${path}`, { ...options, headers })
  options.signal?.throwIfAborted()
  if (before) assertSessionGeneration(generation)
  if (r.status === 401 && before && retry && !['/auth/login', '/auth/refresh', '/auth/logout'].includes(pathname)) {
    if (getSession()?.user.id !== before.user.id) throw new ApiError(401, 'unauthorized', null)
    if (getSession()?.access_token === before.access_token) await refresh(options.signal ?? undefined)
    options.signal?.throwIfAborted()
    assertSessionGeneration(generation)
    if (getSession()?.user.id !== before.user.id) throw new ApiError(401, 'unauthorized', null)
    return requestResponse(path, options, false, generation)
  }
  if (!r.ok) {
    let data: { error?: { code?: string } } | null = null
    try { data = await r.json() } catch { /* A proxy may return a non-JSON error. */ }
    options.signal?.throwIfAborted()
    if (before) assertSessionGeneration(generation)
    if (r.status === 401 && before && getSession()?.access_token === before.access_token && pathname !== '/auth/login') setSession(null)
    throw new ApiError(r.status, data?.error?.code ?? `http_${r.status}`, data)
  }
  return r
}
async function parseJsonResponse<T>(response: Response, signal?: AbortSignal): Promise<T> {
  let data: T
  try {
    data = await response.json() as T
  } catch {
    signal?.throwIfAborted()
    throw new ApiError(response.status, 'invalid_json', null)
  }
  signal?.throwIfAborted()
  return data
}
export async function request<T>(path: string, options: RequestInit = {}, retry = true): Promise<T> {
  const generation = sessionGeneration
  const authenticated = Boolean(getSession())
  const response = await requestResponse(path, options, retry, generation)
  if (authenticated) assertSessionGeneration(generation)
  if (response.status === 204) return undefined as T
  const data = await parseJsonResponse<T>(response, options.signal ?? undefined)
  if (authenticated) assertSessionGeneration(generation)
  return data
}
const originalDocuments = new WeakMap<object, string>()

export function originalJsonDocument(value: object): string | undefined {
  return originalDocuments.get(value)
}

// Retain the validated response for export without passing its numbers
// through a second JavaScript JSON encoding.
export async function requestJsonDocument<T extends object>(path: string, options: RequestInit = {}): Promise<T> {
  const generation = sessionGeneration
  const authenticated = Boolean(getSession())
  const response = await requestResponse(path, options, true, generation)
  if (authenticated) assertSessionGeneration(generation)
  let raw: string, data: T
  try {
    raw = await response.text()
    data = JSON.parse(raw) as T
  } catch {
    options.signal?.throwIfAborted()
    if (authenticated) assertSessionGeneration(generation)
    throw new ApiError(response.status, 'invalid_json', null)
  }
  options.signal?.throwIfAborted()
  if (authenticated) assertSessionGeneration(generation)
  if (typeof data === 'object' && data !== null) originalDocuments.set(data, raw)
  return data
}

type SearchEvent =
  | { type: 'group'; group: Model<'SearchGroup'> }
  | { type: 'probe'; searched: number }
  | { type: 'done'; result: Model<'SearchResponse'> }

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function isSearchCount(value: unknown): value is number {
  return typeof value === 'number' && Number.isSafeInteger(value) && value >= 0
}

function isSearchBook(value: unknown): boolean {
  return isRecord(value)
    && typeof value.source_id === 'string'
    && typeof value.book_url === 'string'
    && typeof value.name === 'string'
    && (value.author == null || typeof value.author === 'string')
    && (value.latest_chapter == null || typeof value.latest_chapter === 'string')
    && (value.toc_url == null || typeof value.toc_url === 'string')
}

function isSearchGroup(value: unknown): value is Model<'SearchGroup'> {
  return isRecord(value)
    && typeof value.source_id === 'string'
    && typeof value.source_name === 'string'
    && (value.elapsed_ms === undefined || isSearchCount(value.elapsed_ms))
    && Array.isArray(value.items)
    && value.items.every(isSearchBook)
}

function isSearchFailure(value: unknown): boolean {
  return isRecord(value)
    && typeof value.source_id === 'string'
    && typeof value.code === 'string'
    && typeof value.message === 'string'
}

function isSearchResult(value: unknown): boolean {
  if (!isRecord(value) || typeof value.keyword !== 'string' || !isSearchCount(value.total)) return false
  if (!Array.isArray(value.groups) || !value.groups.every(isSearchGroup)) return false
  // Existing search consumers tolerate omitted failures.
  if (value.failures !== undefined && (!Array.isArray(value.failures) || !value.failures.every(isSearchFailure))) return false
  return value.total === value.groups.reduce((count, group) => count + group.items.length, 0)
}

function parseSearchEvent(line: string, status: number): SearchEvent {
  let parsed: unknown
  try {
    parsed = JSON.parse(line)
  } catch {
    throw new ApiError(status, 'invalid_stream_event', null)
  }
  if (isRecord(parsed)) {
    if (parsed.type === 'group' && isSearchGroup(parsed.group)) return { type: 'group', group: parsed.group }
    if (parsed.type === 'probe' && isSearchCount(parsed.searched)) return { type: 'probe', searched: parsed.searched }
    if (parsed.type === 'done' && isSearchResult(parsed.result)) return parsed as SearchEvent
  }
  throw new ApiError(status, 'invalid_stream_event', null)
}

export async function requestSearchStream(path: string, signal: AbortSignal | undefined, onGroup: (group: Model<'SearchGroup'>) => void, onProbe?: (searched: number) => void): Promise<Model<'SearchResponse'>> {
  const response = await requestResponse(path, { signal, headers: { Accept: 'application/x-ndjson' } }, true)
  const contentType = response.headers.get('Content-Type')?.trim().toLowerCase() ?? ''
  if (!contentType.startsWith('application/x-ndjson')) {
    const result = await parseJsonResponse<Model<'SearchResponse'>>(response, signal)
    if (!isSearchResult(result)) throw new ApiError(response.status, 'invalid_stream_event', null)
    return result
  }
  if (!response.body) throw new Error('搜索连接已中断')
  const reader = response.body.getReader()
  const abortRead = () => { void reader.cancel().catch(() => {}) }
  signal?.addEventListener('abort', abortRead, { once: true })
  const decoder = new TextDecoder()
  let pending = ''
  const consumeLine = (rawLine: string): Model<'SearchResponse'> | undefined => {
    signal?.throwIfAborted()
    const line = rawLine.trim()
    if (!line) return undefined
    const event = parseSearchEvent(line, response.status)
    if (event.type === 'done') {
      signal?.throwIfAborted()
      return event.result
    }
    if (event.type === 'group') onGroup(event.group)
    if (event.type === 'probe') onProbe?.(event.searched)
    signal?.throwIfAborted()
    return undefined
  }
  try {
    while (true) {
      signal?.throwIfAborted()
      let readResult: ReadableStreamReadResult<Uint8Array>
      try {
        readResult = await reader.read()
      } catch (readError) {
        signal?.throwIfAborted()
        throw readError
      }
      signal?.throwIfAborted()
      const { value, done } = readResult
      if (done) {
        pending += decoder.decode()
        const tail = pending.trim()
        if (tail) {
          const finalResult = consumeLine(tail)
          if (finalResult) return finalResult
        }
        throw new Error('搜索连接提前中断，已保留收到的结果')
      }
      pending += decoder.decode(value, { stream: true })
      let end = pending.indexOf('\n')
      while (end >= 0) {
        const line = pending.slice(0, end)
        pending = pending.slice(end + 1)
        const finalResult = consumeLine(line)
        if (finalResult) return finalResult
        end = pending.indexOf('\n')
      }
    }
  } finally {
    signal?.removeEventListener('abort', abortRead)
    try { await reader.cancel().catch(() => {}) }
    finally { reader.releaseLock() }
  }
}

export async function requestBookCover(bookId: string, signal: AbortSignal): Promise<Blob> {
  const response = await requestResponse('/books/' + encodeURIComponent(bookId) + '/cover', { signal, cache: 'no-store', headers: { Accept: 'image/*' } }, true)
  if (!response.headers.get('Content-Type')?.startsWith('image/')) throw new Error('Invalid cover response')
  const blob = await response.blob()
  signal.throwIfAborted()
  return blob
}
export function jsonBody(data: unknown): RequestInit { return { headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(data) } }
export function errorText(error: unknown) {
  if (error instanceof ApiError && error.code === 'session_refresh_uncertain') return '登录续期结果待确认，请重新登录；请勿重复刷新旧令牌'
  if (error instanceof ApiError) {
    const messages: Record<string, string> = {
      import_timeout: '导入处理超时，结果尚未确认。请先刷新书架，必要时重新选择同一文件。',
      unauthorized: '登录已失效，请重新登录',
      validation_error: '输入格式不正确',
      progress_conflict: '另一端已更新阅读进度',
      relocation_failed: '目标源目录为空或无法定位，请先同步目录',
      blocked_private_address: '书源地址被安全策略阻止',
      session_refresh_failed: '暂时无法续期，请稍后重试',
      source_request_failed: '书源请求失败，请稍后重试',
      source_timeout: '书源请求超时，请稍后重试或切换书源',
      sandbox_timeout: '书源规则执行超时，请检查规则或切换书源',
      response_too_large: '书源返回内容过大，无法解析',
      redirect_limit: '书源重定向次数过多，请检查书源地址',
      invalid_json: '服务器返回数据格式异常，请稍后重试',
      invalid_stream_event: '搜索结果流数据异常，已保留收到的结果',
    }
    return messages[error.code] ?? `请求失败（${error.code}）`
  }
  return error instanceof Error ? error.message : '操作失败，请重试'
}
