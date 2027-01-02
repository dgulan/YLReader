import { describe, expect, it, vi } from 'vitest'
import { BrowserSessionV2, clearLegacyBrowserCredentialKeys } from './browserSessionV2'

const alice = {id:'aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa', username:'alice', created_at:'2026-12-15T00:00:00Z', role:'user'}
const bob = {...alice,id:'bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb',username:'bob'}
const firstDevice = '11111111-1111-4111-8111-111111111111'
const nextDevice = '22222222-2222-4222-8222-222222222222'
const body = (v: unknown,status=200) => new Response(JSON.stringify(v),{status})
const receipt = (user: typeof alice, device = firstDevice) =>
  Response.json(user, {headers: {'X-YLReader-Session': device}})
describe('v2 browser cookie transport', () => {
  it('uses a cookie only and defaults to temporary; correct origin header on writes', async () => {
    const f=vi.fn<typeof fetch>().mockResolvedValueOnce(receipt(Object.assign({},alice,{not_public:'drop'}))).mockResolvedValueOnce(body([]))
    const s=new BrowserSessionV2(f)
    expect(await s.login('alice','fixture')).toEqual({...alice,display_name:undefined,last_login_at:undefined})
    expect(JSON.parse(String(f.mock.calls[0]?.[1]?.body))).toEqual({username:'alice',password:'fixture',remember:false})
    expect(f.mock.calls[0]?.[1]?.credentials).toBe('same-origin')
    await s.productRequest('/books',{method:'POST',headers:{Authorization:'do-not-forward','X-YLReader-Account':'foreign','X-YLReader-Session':nextDevice}})
    const h=new Headers(f.mock.calls[1]?.[1]?.headers)
    expect(h.get('Authorization')).toBeNull()
    expect(h.get('X-YLReader-CSRF')).toBe('1')
    expect(h.get('X-YLReader-Account')).toBe(alice.id)
    expect(h.get('X-YLReader-Session')).toBe(firstDevice)
  })
  it('recovers only from authoritative me and preserves a confirmed account after ordinary network errors', async () => {
    const f=vi.fn<typeof fetch>().mockResolvedValueOnce(receipt(alice)).mockRejectedValueOnce(new TypeError('offline'))
    const s=new BrowserSessionV2(f)
    expect((await s.restore())?.id).toBe(alice.id)
    await expect(s.restore()).rejects.toThrow('offline')
    expect(s.snapshot().user?.id).toBe(alice.id)
  })
  it('distinguishes stale-account 409 from business CAS and blocks writes until confirming the owner', async () => {
    const f=vi.fn<typeof fetch>().mockResolvedValueOnce(receipt(alice))
      .mockResolvedValueOnce(body({error:{code:'version_conflict'}},409))
      .mockResolvedValueOnce(body({error:{code:'session_account_changed'}},409))
      .mockResolvedValueOnce(receipt(bob, nextDevice))
    const s=new BrowserSessionV2(f)
    await s.restore()
    expect((await s.productRequest('/books')).status).toBe(409)
    expect(s.snapshot().user?.id).toBe(alice.id)
    await s.productRequest('/books')
    expect(s.snapshot().user).toBeNull()
    await expect(s.productRequest('/books',{method:'POST'})).rejects.toThrow('account_not_confirmed')
    expect((await s.restore())?.id).toBe(bob.id)
  })
  it('does not adopt a late me response or automatically sign in after an unknown logout receipt', async () => {
    let reply!: (response:Response)=>void
    const f=vi.fn<typeof fetch>().mockImplementationOnce(()=>new Promise(resolve=>{reply=resolve}))
      .mockResolvedValueOnce(receipt(alice)).mockRejectedValueOnce(new TypeError('offline'))
      .mockResolvedValueOnce(new Response(null,{status:204}))
    const s=new BrowserSessionV2(f)
    const check=s.restore()
    await vi.waitFor(() => expect(f).toHaveBeenCalledTimes(1))
    s.invalidate()
    reply(receipt(alice))
    await expect(check).rejects.toThrow('stale_session_projection')
    await s.restore()
    await expect(s.logout()).rejects.toThrow('offline')
    expect(s.snapshot().state).toBe('logout-unconfirmed')
    await expect(s.restore()).rejects.toThrow('logout_unconfirmed')
    await s.logout()
    expect(s.snapshot()).toMatchObject({state:'signed-out',user:null})
  })
  it('removes obsolete credentials only, leaving reading data out of scope', () => {
    const removeItem=vi.fn()
    clearLegacyBrowserCredentialKeys({removeItem})
    expect(removeItem.mock.calls.flat()).toEqual(['yreader-session','yreader-refresh-uncertain-owner'])
  })
})

it('YLB-009 releases only the stale logout intent after a confirmed account fence', async () => {
  const key='ylreader-v2-pending-logout', announce=vi.fn()
  sessionStorage.removeItem(key)
  const f=vi.fn<typeof fetch>().mockRejectedValueOnce(new TypeError('offline'))
    .mockResolvedValueOnce(body({error:{code:'session_account_changed'}},409))
    .mockResolvedValueOnce(receipt(bob, nextDevice))
  const s=new BrowserSessionV2(f,()=>{},true,announce,sessionStorage)
  s.fixture({...alice,role:'user'},firstDevice)
  try {
    await expect(s.logout()).rejects.toThrow('offline')
    expect(s.snapshot().state).toBe('logout-unconfirmed')
    expect(sessionStorage.getItem(key)).not.toBeNull()
    announce.mockClear()
    await expect(s.logout()).rejects.toThrow('session_account_changed')
    expect(s.snapshot()).toMatchObject({state:'unknown',user:null})
    expect(sessionStorage.getItem(key)).toBeNull()
    expect(announce).not.toHaveBeenCalled()
    expect(f).toHaveBeenCalledTimes(2)
    expect(new Headers(f.mock.calls[1]![1]!.headers).get('X-YLReader-Account')).toBe(alice.id)
    expect(new Headers(f.mock.calls[1]![1]!.headers).get('X-YLReader-Session')).toBe(firstDevice)
    expect((await s.restore())?.id).toBe(bob.id)
    expect(f.mock.calls[2]![0]).toMatch(/\/auth\/me$/)
    expect(announce).not.toHaveBeenCalled()
  } finally { sessionStorage.removeItem(key) }
})

it('YLB-025 times out a stalled revocation and releases the serialized cookie lock', async () => {
  const previous=Object.getOwnPropertyDescriptor(navigator,'locks')
  let held=false, finish!: (v:Response)=>void
  const lock=vi.fn(async (_name:string, optsOrRun:LockOptions|(()=>Promise<unknown>), maybeRun?:()=>Promise<unknown>)=>{
    const run=typeof optsOrRun==='function'?optsOrRun:maybeRun!
    expect(held).toBe(false);held=true;try{return await run()}finally{held=false}
  })
  Object.defineProperty(navigator,'locks',{configurable:true,value:{request:lock}})
  vi.useFakeTimers()
  const f=vi.fn<typeof fetch>().mockImplementationOnce(()=>new Promise(resolve=>{finish=resolve})).mockResolvedValueOnce(new Response(null,{status:204}))
  const s=new BrowserSessionV2(f);s.fixture({...alice,role:'user'},firstDevice)
  const revoke=s.revokeDevice('other').catch(e=>e)
  const logout=s.logout()
  try {
    await vi.advanceTimersByTimeAsync(0)
    expect(held).toBe(true);expect(f).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(15_000)
    expect(f.mock.calls[0]![1]?.signal?.aborted).toBe(true)
    expect(await revoke).toMatchObject({name:'RequestDeadlineError'})
    await logout
    expect(lock).toHaveBeenCalledTimes(2);expect(held).toBe(false)
    expect(s.snapshot().state).toBe('signed-out')
  } finally {
    finish?.(new Response(null,{status:204}));await Promise.allSettled([revoke,logout])
    vi.useRealTimers();if(previous)Object.defineProperty(navigator,'locks',previous);else Reflect.deleteProperty(navigator,'locks')
  }
})

it('keeps unconfirmed logout for an unrelated 409 and never clears a newer session on stale response',async()=>{
  const f=vi.fn<typeof fetch>().mockResolvedValueOnce(body({error:{code:'other_conflict'}},409))
  const s=new BrowserSessionV2(f);s.fixture({...alice,role:'user'},firstDevice)
  await expect(s.logout()).rejects.toThrow('logout_unconfirmed')
  expect(s.snapshot().state).toBe('logout-unconfirmed')
  let finish!: (r:Response)=>void
  f.mockImplementationOnce(()=>new Promise(resolve=>{finish=resolve}))
  const pending=s.logout()
  await vi.waitFor(()=>expect(f).toHaveBeenCalledTimes(2))
  s.fixture({...bob,role:'user'},nextDevice)
  finish(body({error:{code:'session_account_changed'}},409))
  await expect(pending).rejects.toThrow('logout_unconfirmed')
  expect(s.snapshot()).toMatchObject({state:'signed-in',user:{id:bob.id},device:nextDevice})
})

it.each(['fetch', 'body'])('FM-5 times out stalled me %s and permits a new restore without stale publication', async mode => {
  vi.useFakeTimers()
  let late!: (v: unknown) => void
  const hang = new Promise<unknown>(resolve => { late = resolve })
  const first = mode === 'fetch' ? hang as Promise<Response> : Promise.resolve({
    ok: true, status: 200, json: () => hang, headers: new Headers(),
  } as Response)
  const f = vi.fn<typeof fetch>().mockReturnValueOnce(first).mockResolvedValueOnce(receipt(bob, nextDevice))
  const s = new BrowserSessionV2(f)
  try {
    const old = s.restore().catch(e => e)
    await vi.advanceTimersByTimeAsync(0)
    expect(f).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(8000)
    expect(f.mock.calls[0]![1]?.signal?.aborted).toBe(true)
    expect(await old).toMatchObject({ name: 'RequestDeadlineError' })
    expect((await s.restore())?.id).toBe(bob.id)
    expect(f).toHaveBeenCalledTimes(2)
    late(mode === 'fetch' ? receipt(alice) : alice)
    await vi.advanceTimersByTimeAsync(0)
    expect(s.snapshot().user?.id).toBe(bob.id)
  } finally { late?.(mode === 'fetch' ? receipt(alice) : alice); vi.useRealTimers() }
})

it('P2-8 login deadline covers a stalled JSON body and releases serialized login queue',async()=>{
 vi.useFakeTimers();let finish!:(v:unknown)=>void
 const stalled=receipt(alice);vi.spyOn(stalled,'json').mockReturnValue(new Promise(resolve=>{finish=resolve}))
 const f=vi.fn<typeof fetch>().mockResolvedValueOnce(stalled).mockResolvedValueOnce(receipt(bob, nextDevice))
 const s=new BrowserSessionV2(f), first=s.login('alice','x').catch(e=>e)
 try {await vi.advanceTimersByTimeAsync(15000);expect(f.mock.calls[0]![1]!.signal!.aborted).toBe(true);expect(await first).toMatchObject({name:'RequestDeadlineError'});expect((await s.login('bob','x')).id).toBe(bob.id)}
 finally{finish?.(alice);await first;vi.useRealTimers()}
})

describe('required account and device headers', () => {
  const key = 'ylreader-v2-pending-logout'
  it.each(['login', 'restore'] as const)('never publishes a signed-in state without a valid %s receipt', async operation => {
    const f = vi.fn<typeof fetch>()
    const s = new BrowserSessionV2(f)
    for (const response of [body(alice), receipt(alice, '-'.repeat(36)), receipt(alice, firstDevice + ', ' + firstDevice)]) {
      f.mockResolvedValueOnce(response)
      await expect(operation === 'login' ? s.login('alice', 'fixture') : s.restore())
        .rejects.toMatchObject({status: 502, message: 'invalid_session_receipt'})
      expect(s.snapshot()).toMatchObject({state: 'unknown', user: null, device: null})
    }
  })

  it.each([null, nextDevice, firstDevice + ', ' + firstDevice])('invalidates the old tab on profile receipt %s and recovers only via me', async device => {
    const f = vi.fn<typeof fetch>()
      .mockResolvedValueOnce(receipt(alice))
      .mockResolvedValueOnce(device === null ? body(alice) : receipt(alice, device))
      .mockResolvedValueOnce(receipt(alice, nextDevice))
      .mockResolvedValueOnce(body([]))
    const s = new BrowserSessionV2(f)
    await s.restore()
    const before = s.snapshot().generation
    await expect(s.profile()).rejects.toMatchObject({status: 409, message: 'session_account_changed'})
    expect(s.snapshot()).toMatchObject({state: 'unknown', user: null, device: null, generation: before + 1})
    await expect(s.productRequest('/books')).rejects.toThrow('account_not_confirmed')
    expect(f).toHaveBeenCalledTimes(2)
    await s.restore()
    await s.devices()
    const headers = new Headers(f.mock.calls[3]![1]!.headers)
    expect(headers.get('X-YLReader-Account')).toBe(alice.id)
    expect(headers.get('X-YLReader-Session')).toBe(nextDevice)
  })

  it('rejects incomplete signed-in projections before sending or persisting a logout', async () => {
    const f = vi.fn<typeof fetch>()
    const storage = {getItem: vi.fn(() => null), setItem: vi.fn(), removeItem: vi.fn()}
    const s = new BrowserSessionV2(f, undefined, true, undefined, storage)
    for (const run of [() => s.productRequest('/books'), () => s.devices(), () => s.revokeDevice(),
      () => s.changePassword('x','y'), () => s.rename('x','y'), () => s.updateCredentials('x',{username:'y'}), () => s.logout()]) {
      s.fixture({...alice, role:'user'}, null)
      await expect(run()).rejects.toMatchObject({status:409, message:'session_account_changed'})
      expect(s.snapshot().state).toBe('unknown')
    }
    expect(f).not.toHaveBeenCalled()
    expect(storage.setItem).not.toHaveBeenCalled()
  })

  it.each(['{', '{}', JSON.stringify({owner:alice.id}), JSON.stringify({owner:alice.id,device:''}),
    JSON.stringify({owner:alice.id,device:'invalid'}), JSON.stringify({device:firstDevice})])('discards incomplete pending logout %s', async raw => {
    const f = vi.fn<typeof fetch>().mockResolvedValueOnce(receipt(alice, nextDevice))
    const storage = {getItem: () => raw, setItem: vi.fn(), removeItem: vi.fn()}
    const s = new BrowserSessionV2(f, undefined, true, undefined, storage)
    expect(s.snapshot().state).toBe('unknown')
    expect(storage.removeItem).toHaveBeenCalledWith(key)
    await expect(s.logout()).rejects.toThrow('logout_owner_unknown')
    expect(f).not.toHaveBeenCalled()
    await s.restore()
    expect(s.snapshot().device).toBe(nextDevice)
  })

  it('retries logout only for the persisted device, even after the same account logged in again', async () => {
    const storage = {getItem: () => JSON.stringify({owner:alice.id, device:firstDevice}), setItem:vi.fn(), removeItem:vi.fn()}
    const f = vi.fn<typeof fetch>().mockResolvedValueOnce(body({error:{code:'session_account_changed'}},409))
      .mockResolvedValueOnce(receipt(alice, nextDevice))
    const s = new BrowserSessionV2(f, undefined, true, undefined, storage)
    await expect(s.restore()).rejects.toThrow('logout_unconfirmed')
    await expect(s.logout()).rejects.toMatchObject({status:409, message:'session_account_changed'})
    expect(storage.removeItem).toHaveBeenCalledWith(key)
    const headers = new Headers(f.mock.calls[0]![1]!.headers)
    expect(headers.get('X-YLReader-Account')).toBe(alice.id)
    expect(headers.get('X-YLReader-Session')).toBe(firstDevice)
    expect(headers.get('X-YLReader-CSRF')).toBe('1')
    await s.restore()
    expect(s.snapshot().device).toBe(nextDevice)
    expect(f.mock.calls.map(([url]) => url)).toEqual(['/api/v1/auth/logout','/api/v1/auth/me'])
  })
})

it('invalidates a previously confirmed session on a missing restore receipt', async () => {
  const f = vi.fn<typeof fetch>().mockResolvedValueOnce(receipt(alice)).mockResolvedValueOnce(body(alice))
  const s = new BrowserSessionV2(f)
  await s.restore()
  await expect(s.restore()).rejects.toMatchObject({status:502, message:'invalid_session_receipt'})
  expect(s.snapshot()).toMatchObject({state:'unknown', user:null, device:null})
  await expect(s.productRequest('/books')).rejects.toThrow('account_not_confirmed')
  expect(f).toHaveBeenCalledTimes(2)
})

it('sends the current device when revoking another device or renaming the account', async () => {
  const f = vi.fn<typeof fetch>().mockResolvedValueOnce(receipt(alice))
    .mockResolvedValueOnce(new Response(null, {status:204}))
    .mockResolvedValueOnce(new Response(null, {status:204}))
  const s = new BrowserSessionV2(f)
  await s.restore()
  await s.revokeDevice(nextDevice)
  await s.rename('current', 'renamed')
  for (const [,init] of f.mock.calls.slice(1)) {
    const headers = new Headers(init?.headers)
    expect(headers.get('X-YLReader-Account')).toBe(alice.id)
    expect(headers.get('X-YLReader-Session')).toBe(firstDevice)
    expect(headers.get('X-YLReader-CSRF')).toBe('1')
  }
})

describe('auth cookie Web Lock acquisition timeout (NEW-42)', () => {
  function installMockLockManager() {
    let held = false
    const waiters: Array<{
      signal?: AbortSignal
      cb: () => Promise<unknown>
      resolve: (v: unknown) => void
      reject: (e: unknown) => void
    }> = []

    const grantNext = () => {
      if (held) return
      while (waiters.length > 0) {
        const next = waiters.shift()!
        if (next.signal?.aborted) continue
        held = true
        Promise.resolve()
          .then(() => next.cb())
          .then(
            val => { held = false; next.resolve(val); grantNext() },
            err => { held = false; next.reject(err); grantNext() },
          )
        return
      }
    }

    const request = vi.fn((_name: string, optsOrCb: LockOptions | (() => Promise<unknown>), maybeCb?: () => Promise<unknown>) => {
      const options = typeof optsOrCb === 'function' ? {} : optsOrCb
      const cb = typeof optsOrCb === 'function' ? optsOrCb : maybeCb!
      return new Promise((resolve, reject) => {
        const signal = options.signal
        if (signal?.aborted) {
          reject(new DOMException('The request was aborted.', 'AbortError'))
          return
        }
        const entry = { signal, cb, resolve, reject }
        if (signal) {
          signal.addEventListener('abort', () => {
            const idx = waiters.indexOf(entry)
            if (idx >= 0) waiters.splice(idx, 1)
            reject(new DOMException('The request was aborted.', 'AbortError'))
          }, { once: true })
        }
        waiters.push(entry)
        grantNext()
      })
    })

    const original = Object.getOwnPropertyDescriptor(navigator, 'locks')
    Object.defineProperty(navigator, 'locks', {
      configurable: true,
      value: { request },
    })

    return {
      request,
      hold() {
        let release!: () => void
        const done = new Promise<void>(r => { release = r })
        void request('ylreader-v2-auth-cookie', () => done)
        return release
      },
      restore() {
        if (original) Object.defineProperty(navigator, 'locks', original)
        else delete (navigator as { locks?: unknown }).locks
      },
    }
  }

  it('aborts waiting auth lock acquisition at timeout, never sends late POST, and allows retry after release', async () => {
    vi.useFakeTimers()
    const locks = installMockLockManager()
    try {
      const f = vi.fn<typeof fetch>().mockResolvedValue(receipt(alice, firstDevice))
      const s = new BrowserSessionV2(f, undefined, true, undefined, undefined, 50)

      // Another tab holds the auth cookie lock.
      const releaseOtherTab = locks.hold()

      const timedOutLogin = s.login('alice', 'secret')
      const assertion = expect(timedOutLogin).rejects.toMatchObject({ status: 503, message: 'auth_lock_timeout' })
      await vi.advanceTimersByTimeAsync(60)
      await assertion
      expect(f).not.toHaveBeenCalled()

      // Releasing the other tab's lock must NOT invoke the aborted login callback late.
      releaseOtherTab()
      await vi.advanceTimersByTimeAsync(20)
      expect(f).not.toHaveBeenCalled()

      // A subsequent retry acquires the lock cleanly and completes login.
      const account = await s.login('alice', 'secret')
      expect(account.id).toBe(alice.id)
      expect(s.snapshot()).toMatchObject({ state: 'signed-in', device: firstDevice })
      expect(f).toHaveBeenCalledTimes(1)
    } finally {
      locks.restore()
      vi.useRealTimers()
    }
  })

  it('does not abort an already-acquired auth mutation when network I/O exceeds lockTimeoutMs', async () => {
    vi.useFakeTimers()
    const locks = installMockLockManager()
    try {
      const f = vi.fn<typeof fetch>().mockImplementation(
        () => new Promise<Response>(resolve => setTimeout(() => resolve(receipt(alice, firstDevice)), 120)),
      )
      const s = new BrowserSessionV2(f, undefined, true, undefined, undefined, 50)

      const loginPromise = s.login('alice', 'secret')
      await vi.advanceTimersByTimeAsync(150)
      const account = await loginPromise
      expect(account.id).toBe(alice.id)
      expect(s.snapshot()).toMatchObject({ state: 'signed-in', device: firstDevice })
      expect(f).toHaveBeenCalledTimes(1)
    } finally {
      locks.restore()
      vi.useRealTimers()
    }
  })

  it('refuses to run callback if a late lock grant fires after abort', async () => {
    vi.useFakeTimers()
    let savedCb: (() => Promise<unknown>) | undefined
    const original = Object.getOwnPropertyDescriptor(navigator, 'locks')
    Object.defineProperty(navigator, 'locks', {
      configurable: true,
      value: {
        request: (_name: string, options: LockOptions, cb: () => Promise<unknown>) => {
          savedCb = cb
          return new Promise((_resolve, reject) => {
            options.signal?.addEventListener('abort', () => {
              reject(new DOMException('aborted', 'AbortError'))
            }, { once: true })
          })
        },
      },
    })
    try {
      const f = vi.fn<typeof fetch>().mockResolvedValue(receipt(alice, firstDevice))
      const s = new BrowserSessionV2(f, undefined, true, undefined, undefined, 50)

      const loginPromise = s.login('alice', 'secret')
      const assertion = expect(loginPromise).rejects.toMatchObject({ status: 503, message: 'auth_lock_timeout' })
      await vi.advanceTimersByTimeAsync(60)
      await assertion

      // Even if a buggy implementation invokes the callback after abort, f() must never run.
      expect(savedCb).toBeDefined()
      await expect(savedCb!()).rejects.toMatchObject({ status: 503, message: 'auth_lock_timeout' })
      expect(f).not.toHaveBeenCalled()
    } finally {
      if (original) Object.defineProperty(navigator, 'locks', original)
      else delete (navigator as { locks?: unknown }).locks
      vi.useRealTimers()
    }
  })
})

describe('devices() request deadline and stale-generation guards (NEW-44)', () => {
  it('times out a stalled devices() fetch, aborts its signal, and allows a clean retry', async () => {
    vi.useFakeTimers()
    try {
      const f = vi.fn<typeof fetch>()
        .mockImplementationOnce((_url, init) => new Promise((_resolve, reject) => {
          init?.signal?.addEventListener('abort', () => reject(init.signal?.reason ?? new DOMException('aborted', 'AbortError')), { once: true })
        }))
        .mockResolvedValueOnce(body([{ id: firstDevice, created_at: '2026-01-01T00:00:00Z', expires_at: '2026-02-01T00:00:00Z', persistent: false }]))
      const s = new BrowserSessionV2(f)
      s.fixture({ ...alice, role: 'user' }, firstDevice)

      const stalled = s.devices()
      const assertion = expect(stalled).rejects.toMatchObject({ name: 'RequestDeadlineError' })
      await vi.advanceTimersByTimeAsync(15_000)
      await assertion
      expect(f.mock.calls[0]![1]?.signal?.aborted).toBe(true)

      const list = await s.devices()
      expect(list).toHaveLength(1)
      expect(list[0]!.id).toBe(firstDevice)
    } finally {
      vi.useRealTimers()
    }
  })

  it('times out a stalled devices() JSON body and allows a clean retry', async () => {
    vi.useFakeTimers()
    try {
      const stalledResponse = {
        ok: true,
        status: 200,
        headers: new Headers(),
        json: () => new Promise(() => {}),
      } as unknown as Response
      const f = vi.fn<typeof fetch>()
        .mockResolvedValueOnce(stalledResponse)
        .mockResolvedValueOnce(body([{ id: firstDevice, created_at: '2026-01-01T00:00:00Z', expires_at: '2026-02-01T00:00:00Z', persistent: true }]))
      const s = new BrowserSessionV2(f)
      s.fixture({ ...alice, role: 'user' }, firstDevice)

      const stalled = s.devices()
      const assertion = expect(stalled).rejects.toMatchObject({ name: 'RequestDeadlineError' })
      await vi.advanceTimersByTimeAsync(15_000)
      await assertion

      const list = await s.devices()
      expect(list).toHaveLength(1)
      expect(list[0]!.persistent).toBe(true)
    } finally {
      vi.useRealTimers()
    }
  })

  it('discards a late devices() 401 response after the session switches to another account', async () => {
    let finish!: (r: Response) => void
    const f = vi.fn<typeof fetch>().mockImplementationOnce(() => new Promise<Response>(resolve => { finish = resolve }))
    const s = new BrowserSessionV2(f)
    s.fixture({ ...alice, role: 'user' }, firstDevice)

    const inFlight = s.devices()
    await vi.waitFor(() => expect(f).toHaveBeenCalledTimes(1))
    s.fixture({ ...bob, role: 'user' }, nextDevice)

    finish(new Response(null, { status: 401 }))
    await expect(inFlight).rejects.toMatchObject({ status: 409, message: 'stale_session_projection' })
    expect(s.snapshot()).toMatchObject({ state: 'signed-in', user: { id: bob.id }, device: nextDevice })
  })
})
