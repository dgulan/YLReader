import { describe, expect, it, vi } from 'vitest'
import { BrowserSessionV2, clearLegacyBrowserCredentialKeys } from './browserSessionV2'

const alice = {id:'fixture-a', username:'alice', created_at:'2026-12-15T00:00:00Z', role:'user'}
const bob = {...alice,id:'fixture-b',username:'bob'}
const body = (v: unknown,status=200) => new Response(JSON.stringify(v),{status})
describe('v2 browser cookie transport', () => {
  it('uses a cookie only and defaults to temporary; correct origin header on writes', async () => {
    const f=vi.fn<typeof fetch>().mockResolvedValueOnce(body({...alice,not_public:'drop'})).mockResolvedValueOnce(body([]))
    const s=new BrowserSessionV2(f)
    expect(await s.login('alice','fixture')).toEqual({...alice,display_name:undefined,last_login_at:undefined})
    expect(JSON.parse(String(f.mock.calls[0]?.[1]?.body))).toEqual({username:'alice',password:'fixture',remember:false})
    expect(f.mock.calls[0]?.[1]?.credentials).toBe('same-origin')
    await s.productRequest('/books',{method:'POST',headers:{Authorization:'do-not-forward','X-YLReader-Account':'foreign'}})
    const h=new Headers(f.mock.calls[1]?.[1]?.headers)
    expect(h.get('Authorization')).toBeNull()
    expect(h.get('X-YLReader-CSRF')).toBe('1')
    expect(h.get('X-YLReader-Account')).toBe(alice.id)
  })
  it('recovers only from authoritative me and preserves a confirmed account after ordinary network errors', async () => {
    const f=vi.fn<typeof fetch>().mockResolvedValueOnce(body(alice)).mockRejectedValueOnce(new TypeError('offline'))
    const s=new BrowserSessionV2(f)
    expect((await s.restore())?.id).toBe(alice.id)
    await expect(s.restore()).rejects.toThrow('offline')
    expect(s.snapshot().user?.id).toBe(alice.id)
  })
  it('distinguishes stale-account 409 from business CAS and blocks writes until confirming the owner', async () => {
    const f=vi.fn<typeof fetch>().mockResolvedValueOnce(body(alice))
      .mockResolvedValueOnce(body({error:{code:'version_conflict'}},409))
      .mockResolvedValueOnce(body({error:{code:'session_account_changed'}},409))
      .mockResolvedValueOnce(body(bob))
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
      .mockResolvedValueOnce(body(alice)).mockRejectedValueOnce(new TypeError('offline'))
      .mockResolvedValueOnce(new Response(null,{status:204}))
    const s=new BrowserSessionV2(f)
    const check=s.restore()
    await vi.waitFor(() => expect(f).toHaveBeenCalledTimes(1))
    s.invalidate()
    reply(body(alice))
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
    .mockResolvedValueOnce(body(bob))
  const s=new BrowserSessionV2(f,()=>{},false,announce,sessionStorage)
  s.fixture({...alice,role:'user'},'device-old')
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
    expect(new Headers(f.mock.calls[1]![1]!.headers).get('X-YLReader-Session')).toBe('device-old')
    expect((await s.restore())?.id).toBe(bob.id)
    expect(f.mock.calls[2]![0]).toMatch(/\/auth\/me$/)
    expect(announce).not.toHaveBeenCalled()
  } finally { sessionStorage.removeItem(key) }
})

it('YLB-025 times out a stalled revocation and releases the serialized cookie lock', async () => {
  const previous=Object.getOwnPropertyDescriptor(navigator,'locks')
  let held=false, finish!: (v:Response)=>void
  const lock=vi.fn(async (_name:string, run:()=>Promise<unknown>)=>{expect(held).toBe(false);held=true;try{return await run()}finally{held=false}})
  Object.defineProperty(navigator,'locks',{configurable:true,value:{request:lock}})
  vi.useFakeTimers()
  const f=vi.fn<typeof fetch>().mockImplementationOnce(()=>new Promise(resolve=>{finish=resolve})).mockResolvedValueOnce(new Response(null,{status:204}))
  const s=new BrowserSessionV2(f);s.fixture({...alice,role:'user'},'device-old')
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
  const s=new BrowserSessionV2(f);s.fixture({...alice,role:'user'},'old')
  await expect(s.logout()).rejects.toThrow('logout_unconfirmed')
  expect(s.snapshot().state).toBe('logout-unconfirmed')
  let finish!: (r:Response)=>void
  f.mockImplementationOnce(()=>new Promise(resolve=>{finish=resolve}))
  const pending=s.logout()
  await vi.waitFor(()=>expect(f).toHaveBeenCalledTimes(2))
  s.fixture({...bob,role:'user'},'new')
  finish(body({error:{code:'session_account_changed'}},409))
  await expect(pending).rejects.toThrow('logout_unconfirmed')
  expect(s.snapshot()).toMatchObject({state:'signed-in',user:{id:bob.id},device:'new'})
})

it.each(['fetch', 'body'])('FM-5 times out stalled me %s and permits a new restore without stale publication', async mode => {
  vi.useFakeTimers()
  let late!: (v: unknown) => void
  const hang = new Promise<unknown>(resolve => { late = resolve })
  const first = mode === 'fetch' ? hang as Promise<Response> : Promise.resolve({
    ok: true, status: 200, json: () => hang, headers: new Headers(),
  } as Response)
  const f = vi.fn<typeof fetch>().mockReturnValueOnce(first).mockResolvedValueOnce(body(bob))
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
    late(mode === 'fetch' ? body(alice) : alice)
    await vi.advanceTimersByTimeAsync(0)
    expect(s.snapshot().user?.id).toBe(bob.id)
  } finally { late?.(mode === 'fetch' ? body(alice) : alice); vi.useRealTimers() }
})

it('P2-8 login deadline covers a stalled JSON body and releases serialized login queue',async()=>{
 vi.useFakeTimers();let finish!:(v:unknown)=>void
 const stalled=body(alice);vi.spyOn(stalled,'json').mockReturnValue(new Promise(resolve=>{finish=resolve}))
 const f=vi.fn<typeof fetch>().mockResolvedValueOnce(stalled).mockResolvedValueOnce(body(bob))
 const s=new BrowserSessionV2(f), first=s.login('alice','x').catch(e=>e)
 try {await vi.advanceTimersByTimeAsync(15000);expect(f.mock.calls[0]![1]!.signal!.aborted).toBe(true);expect(await first).toMatchObject({name:'RequestDeadlineError'});expect((await s.login('bob','x')).id).toBe(bob.id)}
 finally{finish?.(alice);await first;vi.useRealTimers()}
})
