import { expect,it,vi } from 'vitest'
import { BrowserSessionV2 } from './browserSessionV2'
const id='aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa'
const login=()=>new Response(JSON.stringify({id,username:'fixture',role:'user',created_at:''}),{headers:{'X-YLReader-Session':id}})
it('keeps the account for a wrong current password; clears it only on confirmed change',async()=>{
  const f=vi.fn<typeof fetch>().mockResolvedValueOnce(login()).mockResolvedValueOnce(new Response(null,{status:422})).mockResolvedValueOnce(new Response(null,{status:204}))
  const announce=vi.fn()
  const s=new BrowserSessionV2(f,undefined,false,announce)
  await s.login('fixture','synthetic')
  await expect(s.changePassword('wrong','replacementfixture')).rejects.toThrow('invalid_current_password')
  expect(s.snapshot().user?.id).toBe(id)
  await s.changePassword('correct','replacementfixture')
  expect(s.snapshot().state).toBe('signed-out')
  const h=new Headers(f.mock.calls[2]?.[1]?.headers)
  expect(h.get('X-YLReader-Account')).toBe(id)
  expect(h.get('X-YLReader-Session')).toBe(id)
  expect(h.get('X-YLReader-CSRF')).toBe('1')
  expect(announce).toHaveBeenCalledTimes(2)
})
it('invalidates private state after an unknown change receipt without automatic retry',async()=>{
  const f=vi.fn<typeof fetch>().mockResolvedValueOnce(login()).mockRejectedValueOnce(new TypeError('fixture'))
  const s=new BrowserSessionV2(f)
  await s.login('fixture','synthetic')
  await expect(s.changePassword('correct','replacementfixture')).rejects.toThrow('password_change_unconfirmed')
  expect(s.snapshot().user).toBe(null)
  expect(f).toHaveBeenCalledTimes(2)
})
