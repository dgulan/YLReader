import { effectScope } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { api } from '@/api/reader'
import { setSession, type Model } from '@/api/client'
import { useAccountProfile } from './settingsProfile'

const scopes: ReturnType<typeof effectScope>[] = []

function setup() {
  const scope = effectScope()
  scopes.push(scope)
  return scope.run(() => useAccountProfile())!
}

afterEach(() => {
  scopes.splice(0).forEach(s => s.stop())
  setSession(null)
  vi.restoreAllMocks()
})

describe('useAccountProfile', () => {
  it('loads GET /auth/me for active session and ignores stale responses after account change', async () => {
    setSession({
      access_token: 't1',
      refresh_token: 'r1',
      token_type: 'Bearer',
      expires_in: 900,
      user: { id: 'u1', username: 'alice', role: 'admin', created_at: '2026-11-01T00:00:00Z' },
    })

    let resolveFirst!: (u: Model<'User'>) => void
    const first = new Promise<Model<'User'>>(r => { resolveFirst = r })
    const meSpy = vi.spyOn(api, 'me').mockReturnValueOnce(first)

    const state = setup()
    const p = state.load()

    setSession({
      access_token: 't2',
      refresh_token: 'r2',
      token_type: 'Bearer',
      expires_in: 900,
      user: { id: 'u2', username: 'bob', role: 'user', created_at: '2026-11-02T00:00:00Z' },
    })
    resolveFirst({ id: 'u1', username: 'alice', role: 'admin', created_at: '2026-11-01T00:00:00Z' })
    await p
    expect(state.profile.value).toBeUndefined()

    meSpy.mockResolvedValueOnce({ id: 'u2', username: 'bob', display_name: 'Bob', role: 'user', created_at: '2026-11-02T00:00:00Z' })
    await state.load()
    expect(state.profile.value?.username).toBe('bob')
    expect(state.profile.value?.display_name).toBe('Bob')
  })
})

it('immediately clears an already-loaded admin and stale error when owner changes',async()=>{
  const admin={id:'ua',username:'alice',role:'admin' as const,created_at:''}
  const regular={id:'ub',username:'bob',role:'user' as const,created_at:''}
  setSession({user:admin,access_token:'a'})
  const me=vi.spyOn(api,'me').mockResolvedValueOnce(admin).mockRejectedValueOnce(new Error('fixture error')).mockRejectedValueOnce(new Error('new-account failure'))
  const state=setup()
  await state.load();expect(state.profile.value?.role).toBe('admin')
  await state.load();expect(state.error.value).not.toBe('')
  setSession({user:regular,access_token:'b'})
  expect(state.profile.value).toBeUndefined();expect(state.error.value).toBe('');expect(state.loading.value).toBe(false);expect(me).toHaveBeenCalledTimes(2)
  await state.load();expect(state.profile.value).toBeUndefined();expect(state.error.value).not.toBe('')
  setSession(null);expect(state.error.value).toBe('');expect(state.profile.value).toBeUndefined()
})
it('aborts old reads, ignores late response, and only auto-reloads once for a new owner when requested',async()=>{
  const a={id:'ua',username:'alice',role:'admin' as const,created_at:''}
  const b={id:'ub',username:'bob',role:'user' as const,created_at:''}
  setSession({user:a,access_token:'a'})
  let resolve!:(v:Model<'User'>)=>void
  const me=vi.spyOn(api,'me').mockImplementationOnce(()=>new Promise(r=>{resolve=r})).mockRejectedValueOnce(new Error('fixture unavailable'))
  const scope=effectScope();scopes.push(scope)
  const state=scope.run(()=>useAccountProfile({reloadOnSessionChange:true}))!
  const pending=state.load()
  const oldSignal=me.mock.calls[0]![0]!
  setSession({user:b,access_token:'b'})
  expect(oldSignal.aborted).toBe(true)
  resolve(a);await pending
  await vi.waitFor(()=>expect(state.loading.value).toBe(false))
  expect(me).toHaveBeenCalledTimes(2);expect(state.profile.value).toBeUndefined()
  setSession({user:b,access_token:'b-device2'})
  await Promise.resolve();expect(me).toHaveBeenCalledTimes(2)
  setSession(null);expect(state.error.value).toBe('');expect(me).toHaveBeenCalledTimes(2)
})
it('preserves loaded profile on same-owner session notification and rejects mismatched returned identity',async()=>{
  const a={id:'ua',username:'alice',role:'admin' as const,created_at:''}
  const b={id:'ub',username:'bob',role:'user' as const,created_at:''}
  setSession({user:a,access_token:'a'})
  const me=vi.spyOn(api,'me').mockResolvedValueOnce(a).mockResolvedValueOnce(b)
  const scope=effectScope();scopes.push(scope)
  const state=scope.run(()=>useAccountProfile({reloadOnSessionChange:true}))!
  await state.load();setSession({user:a,access_token:'a-next-device'})
  expect(state.profile.value?.id).toBe('ua');expect(me).toHaveBeenCalledTimes(1)
  await state.load();expect(state.profile.value).toBeUndefined()
})
