export interface BrowserAccountV2 {
  id: string
  username: string
  role: 'admin' | 'user'
  display_name?: string | null
  created_at: string
  last_login_at?: string | null
}

export type SessionStateV2 = 'unknown' | 'signed-out' | 'signed-in' | 'logout-unconfirmed'

export class BrowserSessionError extends Error {
  constructor(public readonly status: number, message: string) { super(message) }
}

const apiOrigin = '/api/v1'
type BrowserFetch = typeof fetch
type Notify = () => void

function accountFrom<T>(value: T): BrowserAccountV2 {
  const a = value as unknown as Partial<BrowserAccountV2> | null
  if (!a || typeof a.id !== 'string' || !a.id || typeof a.username !== 'string' ||
      typeof a.created_at !== 'string' || (a.role !== 'admin' && a.role !== 'user')) {
    throw new BrowserSessionError(502, 'invalid_account_response')
  }
  // Copy only public properties; never retain extraneous credentials.
  return { id: a.id, username: a.username, role: a.role, display_name: a.display_name,
    created_at: a.created_at, last_login_at: a.last_login_at }
}

function browserPath(path: string): string {
  if (!path.startsWith('/') || path.startsWith('//') || path.includes('#') || path.includes('\\') ||
      /(?:^|\/)\.\.?(?:\/|$|\?)|%2e|%2f|%5c/i.test(path.split('?', 1)[0]!)) {
    throw new BrowserSessionError(400, 'not_a_product_path')
  }
  return apiOrigin + path
}

// Replaces the known obsolete credential keys only on an explicit v2 cutover.
// Do not delete reader drafts, chapter caches, device fonts or other preferences.
export function clearLegacyBrowserCredentialKeys(storage: Pick<Storage, 'removeItem'>) {
  storage.removeItem('yreader-session')
  storage.removeItem('yreader-refresh-uncertain-owner')
}

export class BrowserSessionV2 {
  private account: BrowserAccountV2 | null = null
  private status: SessionStateV2 = 'unknown'
  private generation = 0
  private mutation: Promise<void> = Promise.resolve()
  private recover: { generation: number; work: Promise<BrowserAccountV2 | null> } | undefined

  constructor(private readonly send: BrowserFetch = fetch, private readonly changed: Notify = () => {}) {}

  snapshot() { return { state: this.status, user: this.status === 'signed-in' ? this.account : null, generation: this.generation } as const }

  private publish(state: SessionStateV2, account: BrowserAccountV2 | null) {
    const changed = state !== this.status || account?.id !== this.account?.id
    this.status = state
    this.account = account === null ? null : Object.freeze(account)
    if (changed) { this.generation++; this.changed() }
  }

  // A storage/BroadcastChannel/pageshow signal can invalidate the projection,
  // never establish an account. While disconnected, don't adopt another owner.
  invalidate() {
    this.generation++
    this.recover = undefined
    if (this.status !== 'logout-unconfirmed') {
      this.status = 'unknown'
      this.account = null
    }
    this.changed()
  }

  private queue<T>(f: () => Promise<T>): Promise<T> {
    const run = () => {
      const locking = typeof navigator === 'undefined' ? undefined : navigator.locks
      return locking?.request('ylreader-v2-auth-cookie', f) ?? f()
    }
    const next = this.mutation.then(run, run)
    this.mutation = next.then(() => {}, () => {})
    return next
  }

  private async perform(path: string, init: RequestInit = {}, owner?: string) {
    const method = (init.method ?? 'GET').toUpperCase()
    const headers = new Headers(init.headers)
    headers.delete('Authorization')
    headers.delete('X-YLReader-Account')
    headers.delete('X-YLReader-CSRF')
    if (owner) headers.set('X-YLReader-Account', owner)
    if (!['GET', 'HEAD', 'OPTIONS'].includes(method)) headers.set('X-YLReader-CSRF', '1')
    return this.send(browserPath(path), {...init, method, headers, credentials: 'same-origin', redirect: 'error', cache: 'no-store'})
  }

  // GET /auth/me is the only recovery authority. Network/503/other operational
  // failures cannot clear a previously established account.
  async restore(): Promise<BrowserAccountV2 | null> {
    if (this.status === 'logout-unconfirmed') throw new BrowserSessionError(409, 'logout_unconfirmed')
    await this.mutation
    const generation = this.generation
    if (this.snapshot().state === 'logout-unconfirmed') throw new BrowserSessionError(409, 'logout_unconfirmed')
    if (this.recover?.generation === generation) return this.recover.work
    const work = (async () => {
      const r = await this.perform('/auth/me')
      if (generation !== this.generation) throw new BrowserSessionError(409, 'stale_session_projection')
      if (r.status === 401) { this.publish('signed-out', null); return null }
      if (!r.ok) throw new BrowserSessionError(r.status, 'account_recovery_unavailable')
      const a = accountFrom(await r.json())
      if (generation !== this.generation) throw new BrowserSessionError(409, 'stale_session_projection')
      this.publish('signed-in', a)
      return a
    })().finally(() => { if (this.recover?.work === work) this.recover = undefined })
    this.recover = {generation, work}
    return work
  }

  login(username: string, password: string, remember = false): Promise<BrowserAccountV2> {
    return this.queue(async () => {
      this.invalidate()
      const g = this.generation
      const r = await this.perform('/auth/login', {
        method: 'POST', headers: {'Content-Type': 'application/json'}, body: JSON.stringify({username, password, remember}),
      })
      if (!r.ok) throw new BrowserSessionError(r.status, 'login_failed')
      const a = accountFrom(await r.json())
      if (this.generation !== g) throw new BrowserSessionError(409, 'stale_session_projection')
      this.publish('signed-in', a)
      return a
    })
  }

  logout(): Promise<void> {
    return this.queue(async () => {
      const owner = this.account?.id
      if (!owner) throw new BrowserSessionError(409, 'logout_owner_unknown')
      // Conceal local protected state until receipt; don't represent an
      // unknown receipt as confirmed revocation or silently restore it.
      const last = this.account
      this.publish('logout-unconfirmed', last)
      const g = this.generation
      const r = await this.perform('/auth/logout', {method: 'POST'}, owner)
      if (r.status !== 204 || this.generation !== g) throw new BrowserSessionError(r.status, 'logout_unconfirmed')
      this.publish('signed-out', null)
    })
  }

  async productRequest(path: string, init: RequestInit = {}): Promise<Response> {
    if (path.startsWith('/auth/')) throw new BrowserSessionError(400, 'use_session_entry_point')
    const generation = this.generation, owner = this.account?.id
    if (!owner || this.status !== 'signed-in') throw new BrowserSessionError(401, 'account_not_confirmed')
    const r = await this.perform(path, init, owner)
    if (this.generation !== generation) {
      await r.body?.cancel().catch(() => {})
      throw new BrowserSessionError(409, 'stale_session_projection')
    }
    if (r.status === 401) this.publish('signed-out', null)
    if (r.status === 409) {
      // Not every 409 is a session fence. Preserve normal product CAS
      // conflicts and let the reader display them with the original body.
      const body = await r.clone().json().catch(() => null)
      if (this.generation !== generation) {
        await r.body?.cancel().catch(() => {})
        throw new BrowserSessionError(409, 'stale_session_projection')
      }
      if (body?.error?.code === 'session_account_changed') this.invalidate()
    }
    return r
  }
}
