import { RequestDeadlineError, throwIfAborted } from './deadline'
import type { components } from './schemaV2'
import { BrowserSessionV2, BrowserSessionError, clearLegacyBrowserCredentialKeys, type BrowserAccountV2 } from './browserSessionV2'
// Legacy token shape is a compile-time fixture for historical tests only.
interface LegacyTokensFixture {
  access_token: string
  refresh_token: string
  token_type: 'Bearer'
  expires_in: number
  user: {
    id: string
    username: string
    display_name?: string | null
    role: 'admin' | 'user'
    token_version: number
    created_at: string
    last_login_at?: string | null
  }
}
export type Model<K extends keyof components['schemas'] | 'TokensResponse'> = K extends keyof components['schemas'] ? components['schemas'][K] : LegacyTokensFixture
export const sessionEvents = new EventTarget()
export interface SessionRecoveryStatus {
  readonly checking: boolean
  readonly error: string
}
const changeKey = 'ylreader-v2-session-change'
function browserStorage(): Storage | undefined { try { return typeof window==='undefined' ? undefined : window.sessionStorage } catch { return undefined } }
function announce() { try { localStorage.setItem(changeKey, String(Date.now())+':'+Math.random()) } catch { /* Server owner and session fences still enforce writes. */ } }
let recoveryChecking = false
let recoveryError = ''
let recoveryAttempt = 0
let resumeRetryTimer: ReturnType<typeof setTimeout> | undefined
function clearResumeRetry() {
  if (resumeRetryTimer !== undefined) {
    clearTimeout(resumeRetryTimer)
    resumeRetryTimer = undefined
  }
}
function emitRecovery() {
  sessionEvents.dispatchEvent(new Event('recovery'))
}
function setRecoveryState(checking: boolean, error: string) {
  if (recoveryChecking === checking && recoveryError === error) return
  recoveryChecking = checking
  recoveryError = error
  emitRecovery()
}
function formatRecoveryError(error: unknown): string {
  if (error instanceof RequestDeadlineError) return '网络连接超时，请检查信号或网络配置后重试'
  if (error instanceof ApiError) {
    if (error.code === 'stale_session_projection' || error.code === 'logout_unconfirmed') return ''
    if (error.code === 'invalid_session_receipt') return '会话响应头异常（502），请检查代理或服务端配置后重试'
    if (error.code === 'invalid_account_response') return '服务器返回的账号信息格式异常，请稍后重试'
    if (error.code === 'account_recovery_unavailable') {
      return error.status >= 500
        ? `服务暂不可用（${error.status}），请稍后重试`
        : `登录状态确认失败（${error.status}），请重试`
    }
    return errorText(error)
  }
  if (error instanceof TypeError) return '无法连接服务器（网络中断或证书不受信任），请检查网络后重试'
  return '登录状态确认失败，请检查网络后重试'
}
const browser = new BrowserSessionV2((...args)=>fetch(...args),()=>{
  clearResumeRetry()
  if (browser.snapshot().state !== 'unknown' || !recoveryChecking) setRecoveryState(false, '')
  sessionEvents.dispatchEvent(new Event('change'))
},import.meta.env.MODE!=='test',announce,browserStorage())
export function getSessionGeneration() { return browser.snapshot().generation }
export function getSession() { const {user}=browser.snapshot(); return user ? {user} : null }
export function sessionSnapshot() { return browser.snapshot() }
export function sessionRecoverySnapshot(): SessionRecoveryStatus {
  return { checking: recoveryChecking, error: recoveryError }
}
export function setSession(value: {user: BrowserAccountV2 & {token_version?: number}; access_token?: string; refresh_token?: string; token_type?: string; expires_in?: number} | null) {
  // Component fixtures that only specify a user still represent a complete login.
  const fixtureDevice = import.meta.env.MODE === 'test' && value ? '00000000-0000-4000-8000-000000000001' : null
  browser.fixture(value?.user ?? null, value?.access_token ?? fixtureDevice)
}
export class ApiError extends Error {
  constructor(public status: number, public code: string, public data: unknown) { super(code) }
}
async function browserOp<T>(fn:()=>Promise<T>):Promise<T> {
  try { return await fn() } catch(e) { if(e instanceof BrowserSessionError) throw new ApiError(e.status,e.message,null); throw e }
}
export const loginSession = (u:string,p:string,remember=false)=>browserOp(()=>browser.login(u,p,remember))
export const changePasswordSession = (current:string,next:string)=>browserOp(()=>browser.changePassword(current,next))
export const updateCredentialsSession = (current:string,changes:{username?:string;password?:string})=>browserOp(()=>browser.updateCredentials(current,changes))
export const renameSession = (current:string,next:string)=>browserOp(()=>browser.rename(current,next))
export const currentProfile = (signal?:AbortSignal)=>browserOp(()=>browser.profile(signal))
export async function restoreSession() {
  clearResumeRetry()
  const attempt = ++recoveryAttempt
  if (browser.snapshot().state === 'unknown') setRecoveryState(true, '')
  try {
    const account = await browserOp(() => browser.restore())
    if (attempt === recoveryAttempt) setRecoveryState(false, '')
    return account
  } catch (error) {
    if (attempt === recoveryAttempt) {
      const stillUnknown = browser.snapshot().state === 'unknown'
      setRecoveryState(false, stillUnknown ? formatRecoveryError(error) : '')
    }
    throw error
  }
}
export const logoutSession = ()=>browserOp(()=>browser.logout())
export const listDevices = (after?:string)=>browserOp(()=>browser.devices(after))
export const revokeDevice = (id?:string)=>browserOp(()=>browser.revokeDevice(id))
// Synchronous pagehide hooks start owner-scoped local checkpoints before
// invalidating the session projection. No asynchronous work is awaited here.
const beforeSessionInvalidate = new Set<(event: Event) => void>()
export function onBeforeSessionInvalidate(callback: (event: Event) => void) {
  beforeSessionInvalidate.add(callback)
  return () => { beforeSessionInvalidate.delete(callback) }
}
export function startSessionLifecycle() {
  try { clearLegacyBrowserCredentialKeys(sessionStorage); clearLegacyBrowserCredentialKeys(localStorage) } catch { /* No legacy credentials are ever read. */ }
  const resync = (retryTransient = false) => {
    if (sessionSnapshot().state === 'logout-unconfirmed') return
    clearResumeRetry()
    const generation = getSessionGeneration()
    return restoreSession().catch(error => {
      if (!retryTransient || !(error instanceof TypeError)) return
      if (sessionSnapshot().state !== 'unknown' || getSessionGeneration() !== generation) return
      if (typeof document !== 'undefined' && document.visibilityState === 'hidden') return
      resumeRetryTimer = setTimeout(() => {
        resumeRetryTimer = undefined
        if (sessionSnapshot().state !== 'unknown' || getSessionGeneration() !== generation) return
        if (typeof document !== 'undefined' && document.visibilityState === 'hidden') return
        void restoreSession().catch(() => {})
      }, 600)
    })
  }
  window.addEventListener('storage',e=>{if(e.key!==changeKey)return; browser.invalidate();void resync(false)})
  window.addEventListener('pagehide',event=>{
    clearResumeRetry()
    if(sessionSnapshot().state!=='signed-in')return
    for(const checkpoint of [...beforeSessionInvalidate]) {
      try { checkpoint(event) } catch { /* Checkpoint failure cannot delay hiding the protected UI. */ }
    }
    browser.invalidate()
  })
  window.addEventListener('pageshow',e=>{if(e.persisted)void resync(true)})
  window.addEventListener('online',()=>{void resync(true)})
  document.addEventListener('visibilitychange',()=>{if(document.visibilityState==='visible')void resync(true)})
  return resync(false)
}
function assertSessionGeneration(generation: number) {
  if (generation !== getSessionGeneration()) throw new ApiError(409, 'stale_session_projection', null)
}
async function requestResponse(path: string, options: RequestInit, _retry: boolean, generation = getSessionGeneration()): Promise<Response> {
  throwIfAborted(options.signal)
  const r = await browserOp(()=>browser.productRequest(path,options))
  throwIfAborted(options.signal)
  if (!r.ok) {
    let data: { error?: { code?: string } } | null = null
    try { data=await r.json() } catch { /* response may not be JSON */ }
    throwIfAborted(options.signal)
    throw new ApiError(r.status,data?.error?.code ?? ('http_'+r.status),data)
  }
  assertSessionGeneration(generation)
  return r
}
async function parseJsonResponse<T>(response: Response, signal?: AbortSignal): Promise<T> {
  let data: T
  try {
    data = await response.json() as T
  } catch {
    throwIfAborted(signal)
    throw new ApiError(response.status, 'invalid_json', null)
  }
  throwIfAborted(signal)
  return data
}
export async function request<T>(path: string, options: RequestInit = {}, retry = true): Promise<T> {
  const generation = getSessionGeneration()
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
  const generation = getSessionGeneration()
  const authenticated = Boolean(getSession())
  const response = await requestResponse(path, options, true, generation)
  if (authenticated) assertSessionGeneration(generation)
  let raw: string, data: T
  try {
    raw = await response.text()
    data = JSON.parse(raw) as T
  } catch {
    throwIfAborted(options.signal)
    if (authenticated) assertSessionGeneration(generation)
    throw new ApiError(response.status, 'invalid_json', null)
  }
  throwIfAborted(options.signal)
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
  const generation=getSessionGeneration()
  const response = await requestResponse(path, { signal, headers: { Accept: 'application/x-ndjson' } }, true)
  const contentType = response.headers.get('Content-Type')?.trim().toLowerCase() ?? ''
  if (!contentType.startsWith('application/x-ndjson')) {
    const result = await parseJsonResponse<Model<'SearchResponse'>>(response, signal)
    assertSessionGeneration(generation)
    if (!isSearchResult(result)) throw new ApiError(response.status, 'invalid_stream_event', null)
    return result
  }
  if (!response.body) throw new Error('搜索连接已中断')
  const reader = response.body.getReader()
  const abortRead = () => { void reader.cancel().catch(() => {}) }
  const sessionChanged=()=>{if (getSessionGeneration()!==generation) abortRead()}
  sessionEvents.addEventListener('change',sessionChanged)
  signal?.addEventListener('abort', abortRead, { once: true })
  const decoder = new TextDecoder()
  let pending = ''
  const consumeLine = (rawLine: string): Model<'SearchResponse'> | undefined => {
    throwIfAborted(signal)
    assertSessionGeneration(generation)
    const line = rawLine.trim()
    if (!line) return undefined
    const event = parseSearchEvent(line, response.status)
    if (event.type === 'done') {
      throwIfAborted(signal)
      return event.result
    }
    if (event.type === 'group') onGroup(event.group)
    if (event.type === 'probe') onProbe?.(event.searched)
    throwIfAborted(signal)
    return undefined
  }
  try {
    while (true) {
      throwIfAborted(signal)
      let readResult: ReadableStreamReadResult<Uint8Array>
      try {
        readResult = await reader.read()
      } catch (readError) {
        throwIfAborted(signal)
        throw readError
      }
      throwIfAborted(signal)
      assertSessionGeneration(generation)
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
    sessionEvents.removeEventListener('change',sessionChanged)
    try { await reader.cancel().catch(() => {}) }
    finally { reader.releaseLock() }
  }
}

export async function requestBookCover(bookId: string, signal: AbortSignal): Promise<Blob> {
  const generation=getSessionGeneration()
  const response = await requestResponse('/books/' + encodeURIComponent(bookId) + '/cover', { signal, cache: 'no-store', headers: { Accept: 'image/*' } }, true)
  if (!response.headers.get('Content-Type')?.startsWith('image/')) throw new Error('Invalid cover response')
  const blob = await response.blob()
  throwIfAborted(signal)
  assertSessionGeneration(generation)
  return blob
}
export async function requestSearchCover(sourceId: string, url: string, bookUrl: string | undefined, signal: AbortSignal): Promise<Blob> {
  const generation = getSessionGeneration()
  const params = new URLSearchParams({ source_id: sourceId, url })
  if (bookUrl) params.set('book_url', bookUrl)
  const response = await requestResponse('/search/cover?' + params.toString(), { signal, cache: 'no-store', headers: { Accept: 'image/*' } }, true)
  if (!response.headers.get('Content-Type')?.startsWith('image/')) throw new Error('Invalid cover response')
  const blob = await response.blob()
  throwIfAborted(signal)
  assertSessionGeneration(generation)
  return blob
}
export function jsonBody(data: unknown): RequestInit { return { headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(data) } }
export function errorText(error: unknown) {
  if (error instanceof RequestDeadlineError) return '网络连接超时，请检查信号后重试'
  if (error instanceof ApiError) {
    const messages: Record<string, string> = {
      import_timeout: '导入处理超时，结果尚未确认。请先刷新书架，必要时重新选择同一文件。',
      import_busy: '已有其他书籍正在导入，本次导入尚未开始，请稍后重试。',
      unauthorized: '登录已失效，请重新登录',
      validation_error: '输入格式不正确',
      progress_conflict: '另一端已更新阅读进度',
      chapter_identity_mismatch: '章节目录或书源已变动，请刷新目录后重试',
      relocation_failed: '目标源目录为空或无法定位，请先同步目录',
      no_matching_source: '当前书籍尚无可用书源，请重新选择书源',
      blocked_private_address: '书源地址被安全策略阻止',
      session_account_changed: '当前浏览器已切换账号或会话，请重新确认身份。',
      stale_session_projection: '账号或会话已变化，已丢弃旧请求。',
      logout_unconfirmed: '退出结果尚未确认，请检查网络后重试。',
      auth_lock_timeout: '其他标签页正在处理登录或会话操作，等待超时，请稍后重试。',
      service_unavailable: '服务暂不可用，请稍后重试',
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
