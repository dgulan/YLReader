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
    await Promise.resolve()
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
