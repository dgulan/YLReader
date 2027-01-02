import { throwIfAborted, withDeadline } from './deadline'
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
const pendingLogoutKey = 'ylreader-v2-pending-logout'
const uuid = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/
type LogoutTarget = { owner: string; device: string }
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
  private device: string | null = null
  private loginIntent=0
  private uncommittedLogin: LogoutTarget | null = null
  private pending: LogoutTarget | null = null
  private mutation: Promise<void> = Promise.resolve()
  private recover: { generation: number; work: Promise<BrowserAccountV2 | null> } | undefined

  constructor(private readonly send: BrowserFetch = fetch, private readonly changed: Notify = () => {},
    private readonly strictReceipt = true, private readonly announce: Notify = () => {},
    private readonly pendingStorage?: Pick<Storage, 'getItem' | 'setItem' | 'removeItem'>,
    private readonly lockTimeoutMs = 10_000) {
    let raw: string | null | undefined
    try { raw = pendingStorage?.getItem(pendingLogoutKey) } catch { return }
    if (raw == null) return
    try {
      const p = JSON.parse(raw)
      if (this.validID(p?.owner) && this.validID(p?.device)) {
        this.pending = { owner: p.owner, device: p.device }
        this.status = 'logout-unconfirmed'
      } else this.savePending(null)
    } catch { this.savePending(null) }
  }
  private savePending(p: LogoutTarget | null) {
    this.pending = p
    try { if (p) this.pendingStorage?.setItem(pendingLogoutKey, JSON.stringify(p))
    else this.pendingStorage?.removeItem(pendingLogoutKey) } catch { /* No credential is stored. */ }
  }
  private validID(value: unknown): value is string {
    return typeof value === 'string' && value.length > 0 &&
      (this.strictReceipt ? uuid.test(value) : !/[\s,]/.test(value))
  }
  private sessionChanged(): never {
    this.invalidate()
    throw new BrowserSessionError(409, 'session_account_changed')
  }
  private requireDevice(value: string | null | undefined): string {
    if (!this.validID(value)) this.sessionChanged()
    return value
  }
  private receipt(r: Response, generation: number) {
    const v = r.headers.get('X-YLReader-Session')
    if (!this.validID(v)) {
      if (generation === this.generation && this.status === 'signed-in') this.invalidate()
      throw new BrowserSessionError(502, 'invalid_session_receipt')
    }
    return v
  }
  fixture(account: BrowserAccountV2 | null, device: string | null = null) {
    if (import.meta.env.MODE !== 'test') throw new Error('fixture outside tests')
    this.savePending(null)
    this.loginIntent++
    this.publish(account ? 'signed-in' : 'signed-out', account, device)
  }

  snapshot() { return { state: this.status, user: this.status === 'signed-in' ? this.account : null, generation: this.generation, device: this.status === 'signed-in' ? this.device : null } as const }

  private publish(state: SessionStateV2, account: BrowserAccountV2 | null, device: string | null = null) {
    const changed = state !== this.status || account?.id !== this.account?.id || device !== this.device
    this.status = state
    this.device = device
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
      this.device = null
    }
    this.changed()
  }

  private acquireAuthLock<T>(f: () => Promise<T>): Promise<T> {
    const locking = typeof navigator === 'undefined' ? undefined : navigator.locks
    if (!locking) return f()
    const ac = new AbortController()
    let acquired = false
    let timedOut = false
    const timer = setTimeout(() => {
      if (acquired) return
      timedOut = true
      ac.abort()
    }, this.lockTimeoutMs)
    return locking.request('ylreader-v2-auth-cookie', { signal: ac.signal }, async () => {
      if (timedOut || ac.signal.aborted) {
        throw new BrowserSessionError(503, 'auth_lock_timeout')
      }
      acquired = true
      clearTimeout(timer)
      return await f()
    }).catch(err => {
      clearTimeout(timer)
      if (timedOut) throw new BrowserSessionError(503, 'auth_lock_timeout')
      throw err
    })
  }

  private queue<T>(f: () => Promise<T>): Promise<T> {
    const run = () => this.acquireAuthLock(f)
    const next = this.mutation.then(run, run)
    this.mutation = next.then(() => {}, () => {})
    return next
  }

  private async perform(path: string, init: RequestInit = {}, owner?: string, device?: string | null) {
    const method = (init.method ?? 'GET').toUpperCase()
    const headers = new Headers(init.headers)
    headers.delete('Authorization')
    headers.delete('X-YLReader-Account')
    headers.delete('X-YLReader-CSRF')
    headers.delete('X-YLReader-Session')
    if (owner !== undefined) {
      headers.set('X-YLReader-Account', owner)
      headers.set('X-YLReader-Session', this.requireDevice(device))
    }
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
      // Bound the whole response, including a stalled body. Only the
      // winning result may publish; a late response cannot adopt an account.
      const { r, a } = await withDeadline(async signal => {
        const r = await this.perform('/auth/me', { signal })
        if (generation !== this.generation) throw new BrowserSessionError(409, 'stale_session_projection')
        return { r, a: r.ok ? accountFrom(await r.json()) : null }
      }, 8_000)
      if (generation !== this.generation) throw new BrowserSessionError(409, 'stale_session_projection')
      if (r.status === 401) { this.publish('signed-out', null); return null }
      if (!r.ok || !a) throw new BrowserSessionError(r.status, 'account_recovery_unavailable')
      this.publish('signed-in', a, this.receipt(r, generation))
      return a
    })().finally(() => { if (this.recover?.work === work) this.recover = undefined })
    this.recover = {generation, work}
    return work
  }

  login(username: string, password: string, remember = false): Promise<BrowserAccountV2> {
    const intent=++this.loginIntent
    return this.queue(async () => {
      this.invalidate()
      const g = this.generation
      const {r,a} = await withDeadline(async signal=>{
        const r=await this.perform('/auth/login',{method:'POST',signal,headers:{'Content-Type':'application/json'},body:JSON.stringify({username,password,remember})})
        if(!r.ok) throw new BrowserSessionError(r.status,'login_failed')
        return {r,a:accountFrom(await r.json())}
      })
      const device=this.receipt(r, g)
      if (intent!==this.loginIntent || this.generation!==g) {
        this.uncommittedLogin={owner:a.id,device}
        throw new BrowserSessionError(409, 'stale_session_projection')
      }
      this.uncommittedLogin=null
      this.savePending(null)
      this.publish('signed-in', a, device)
      this.announce()
      return a
    })
  }

  logout(): Promise<void> {
    this.loginIntent++
    return this.queue(async () => {
      const target = this.uncommittedLogin ?? this.pending ??
        (this.account ? { owner: this.account.id, device: this.requireDevice(this.device) } : null)
      if (!target) throw new BrowserSessionError(409, 'logout_owner_unknown')
      const firstAttempt = this.status !== 'logout-unconfirmed'
      this.savePending(target)
      this.publish('logout-unconfirmed', null)
      const g=this.generation
      let r: Response
      try {
        r=await withDeadline(signal=>this.perform('/auth/logout', {method:'POST',signal},target.owner,target.device))
      } catch (e) {
        if (firstAttempt && this.generation===g) this.announce()
        throw e
      }
      if (r.status===409 && this.generation===g) {
        const payload=await withDeadline(()=>r.json()).catch(()=>null)
        if (this.generation===g && payload?.error?.code==='session_account_changed') {
          this.uncommittedLogin=null
          this.savePending(null)
          this.publish('unknown',null)
          throw new BrowserSessionError(409,'session_account_changed')
        }
      }
      if (r.status!==204 || this.generation!==g) {
        if (firstAttempt && this.generation===g) this.announce()
        throw new BrowserSessionError(r.status, 'logout_unconfirmed')
      }
      this.uncommittedLogin=null
      this.savePending(null)
      this.publish('signed-out', null)
      this.announce()
    })
  }

  async profile(signal?:AbortSignal) {
    throwIfAborted(signal)
    const g=this.generation,owner=this.account?.id,device=this.device
    if(!owner||this.status!=='signed-in')throw new BrowserSessionError(401,'account_not_confirmed')
    const r=await this.perform('/auth/me',{signal})
    throwIfAborted(signal)
    if(g!==this.generation)throw new BrowserSessionError(409,'stale_session_projection')
    if(r.status===401)this.publish('signed-out',null)
    if(!r.ok)throw new BrowserSessionError(r.status, r.status===401?'unauthorized':'account_recovery_unavailable')
    // A profile read cannot adopt a different login, even for the same user.
    if (r.headers.get('X-YLReader-Session') !== this.requireDevice(device)) this.sessionChanged()
    const a=accountFrom(await r.json())
    throwIfAborted(signal)
    if(g!==this.generation)throw new BrowserSessionError(409,'stale_session_projection')
    if (a.id !== owner) this.sessionChanged()
    return a
  }

  async devices(after?: string) {
    const g=this.generation, owner=this.account?.id, device=this.device
    if (!owner || this.status!=='signed-in') throw new BrowserSessionError(401,'account_not_confirmed')
    const { r, payload } = await withDeadline(async signal => {
      const r=await this.perform('/auth/sessions'+(after?'?after='+encodeURIComponent(after):''),{signal},owner,device)
      throwIfAborted(signal)
      if (this.generation!==g) {
        await r.body?.cancel().catch(()=>{})
        throw new BrowserSessionError(409,'stale_session_projection')
      }
      const payload=await r.json().catch(()=>null)
      throwIfAborted(signal)
      return { r, payload }
    })
    if (this.generation!==g) throw new BrowserSessionError(409,'stale_session_projection')
    if (r.status===401) this.publish('signed-out',null)
    if (r.status===409 && payload?.error?.code==='session_account_changed') this.invalidate()
    if (!r.ok) throw new BrowserSessionError(r.status,payload?.error?.code ?? 'session_list_failed')
    if (!Array.isArray(payload)) throw new BrowserSessionError(502,'invalid_session_list')
    return payload as {id:string;created_at:string;expires_at:string;persistent:boolean}[]
  }

  revokeDevice(id?:string):Promise<void> {
    const submittedGeneration=this.generation
    return this.queue(async()=>{
      const g=this.generation, owner=this.account?.id, device=this.device
      if (g!==submittedGeneration) throw new BrowserSessionError(409,'stale_session_projection')
      if (!owner || this.status!=='signed-in') throw new BrowserSessionError(401,'account_not_confirmed')
      const r=await withDeadline(signal=>this.perform('/auth/sessions'+(id?'/'+encodeURIComponent(id):''),{method:'DELETE',signal},owner,device))
      if(g!==this.generation) throw new BrowserSessionError(409,'stale_session_projection')
      if(r.status===401) this.publish('signed-out',null)
      if(r.status===409) this.invalidate()
      if(r.status!==204) throw new BrowserSessionError(r.status,'session_revoke_failed')
      if(!id || id===device){ this.publish('signed-out',null); this.announce() }
    })
  }

  changePassword(current: string, replacement: string): Promise<void> {
    return this.changeCredential('password', current, {new_password:replacement})
  }

  rename(current: string, replacement: string): Promise<void> {
    return this.changeCredential('username', current, {new_username:replacement})
  }

  updateCredentials(current: string, changes: { username?: string; password?: string }): Promise<void> {
    return this.changeCredential('credentials', current, {new_username:changes.username, new_password:changes.password})
  }

  private changeCredential(kind: 'password' | 'username' | 'credentials', current: string, changes: {new_username?:string;new_password?:string}): Promise<void> {
    const unconfirmed = kind + '_change_unconfirmed'
    const submittedGeneration = this.generation
    return this.queue(async () => {
      const {generation, user, device}=this.snapshot()
      if (generation!==submittedGeneration) throw new BrowserSessionError(409,unconfirmed)
      if (!user) throw new BrowserSessionError(401,'account_not_confirmed')
      this.requireDevice(device)
      let r: Response
      try {
        r=await withDeadline(signal=>this.perform('/auth/'+kind,{
          method:'POST',signal,headers:{'Content-Type':'application/json'},
          body:JSON.stringify({current_password:current,...changes}),
        },user.id,device))
      } catch {
        if (generation===this.generation) { this.invalidate(); this.announce() }
        throw new BrowserSessionError(503,unconfirmed)
      }
      if (generation!==this.generation) throw new BrowserSessionError(409,unconfirmed)
      if (r.status===204) {
        this.publish('signed-out',null); this.announce(); return
      }
      if (r.status===401) this.publish('signed-out',null)
      if (kind!=='password' && (r.status===409 || r.status===503)) {
        const payload = await withDeadline(() => r.json()).catch(() => null)
        if (generation!==this.generation) throw new BrowserSessionError(409,unconfirmed)
        if (r.status===409 && payload?.error?.code==='account_conflict') throw new BrowserSessionError(409,'account_conflict')
        if (r.status===503 && payload?.error?.code==='account_rename_unavailable') throw new BrowserSessionError(503,'account_rename_unavailable')
      }
      if (r.status===409 || r.status>=500) {
        this.invalidate(); this.announce()
        throw new BrowserSessionError(r.status,unconfirmed)
      }
      throw new BrowserSessionError(r.status,r.status===422?'invalid_current_password':kind+'_change_failed')
    })
  }

  async productRequest(path: string, init: RequestInit = {}): Promise<Response> {
    if (path.startsWith('/auth/') && !/^\/auth\/users(?:\?after=[a-f0-9-]+|\/[a-f0-9-]+)?$/i.test(path)) throw new BrowserSessionError(400, 'use_session_entry_point')
    const generation = this.generation, owner = this.account?.id
    if (!owner || this.status !== 'signed-in') throw new BrowserSessionError(401, 'account_not_confirmed')
    const r = await this.perform(path, init, owner, this.device)
    throwIfAborted(init.signal)
    if (this.generation !== generation) {
      await r.body?.cancel().catch(() => {})
      throw new BrowserSessionError(409, 'stale_session_projection')
    }
    if (r.status === 401) this.publish('signed-out', null)
    if (r.status === 409) {
      // Not every 409 is a session fence. Preserve normal product CAS
      // conflicts and let the reader display them with the original body.
      const body = await r.clone().json().catch(() => null)
      throwIfAborted(init.signal)
      if (this.generation !== generation) {
        await r.body?.cancel().catch(() => {})
        throw new BrowserSessionError(409, 'stale_session_projection')
      }
      if (body?.error?.code === 'session_account_changed') this.invalidate()
    }
    return r
  }
}
