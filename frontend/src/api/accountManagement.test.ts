import { expect,it,vi } from 'vitest'
import { BrowserSessionV2 } from './browserSessionV2'
const id='aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa'
const device='bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb'
const login=()=>new Response(JSON.stringify({id,username:'fixture',role:'user',created_at:''}),{headers:{'X-YLReader-Session':device}})
it('keeps the account for a wrong current password; clears it only on confirmed change',async()=>{
  const f=vi.fn<typeof fetch>().mockResolvedValueOnce(login()).mockResolvedValueOnce(new Response(null,{status:422})).mockResolvedValueOnce(new Response(null,{status:204}))
  const announce=vi.fn()
  const s=new BrowserSessionV2(f,undefined,true,announce)
  await s.login('fixture','synthetic')
  await expect(s.changePassword('wrong','replacementfixture')).rejects.toThrow('invalid_current_password')
  expect(s.snapshot().user?.id).toBe(id)
  await s.changePassword('correct','replacementfixture')
  expect(s.snapshot().state).toBe('signed-out')
  const h=new Headers(f.mock.calls[2]?.[1]?.headers)
  expect(h.get('X-YLReader-Account')).toBe(id)
  expect(h.get('X-YLReader-Session')).toBe(device)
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

it.each([
 [422,'invalid_current_password'], [409,'account_conflict'], [503,'account_rename_unavailable'], [429,'credentials_change_failed']
] as const)('preserves session on definitive credential rejection %s',async(status,code)=>{
 const f=vi.fn<typeof fetch>().mockResolvedValueOnce(login()).mockResolvedValueOnce(Response.json({error:{code}},{status}))
 const s=new BrowserSessionV2(f)
 await s.login('fixture','synthetic')
 await expect(s.updateCredentials('old',{username:'new',password:'NewPass99'})).rejects.toThrow(code)
 expect(s.snapshot().user?.id).toBe(id);expect(f).toHaveBeenCalledTimes(2)
})
it.each([409,500,503,'network'] as const)('invalidates on uncertain combined result %s without retry',async(status)=>{
 const f=vi.fn<typeof fetch>().mockResolvedValueOnce(login())
 if(status==='network')f.mockRejectedValueOnce(new TypeError('fixture'))
 else f.mockResolvedValueOnce(Response.json({error:{code:'unknown'}},{status}))
 const s=new BrowserSessionV2(f)
 await s.login('fixture','synthetic')
 await expect(s.updateCredentials('old',{username:'new',password:'NewPass99'})).rejects.toThrow('credentials_change_unconfirmed')
 expect(s.snapshot().user).toBeNull();expect(f).toHaveBeenCalledTimes(2)
})
it('combined credentials update sends one request with expected account/device and signs out once',async()=>{
 const f=vi.fn<typeof fetch>().mockResolvedValueOnce(login()).mockResolvedValueOnce(new Response(null,{status:204}))
 const announce=vi.fn(),s=new BrowserSessionV2(f,undefined,true,announce)
 await s.login('fixture','synthetic')
 await s.updateCredentials('old',{username:'new',password:'NewPass99'})
 expect(f).toHaveBeenCalledTimes(2);expect(f.mock.calls[1]![0]).toBe('/api/v1/auth/credentials')
 const init=f.mock.calls[1]![1]!,headers=new Headers(init.headers)
 expect(JSON.parse(String(init.body))).toEqual({current_password:'old',new_username:'new',new_password:'NewPass99'})
 expect(headers.get('X-YLReader-Account')).toBe(id);expect(headers.get('X-YLReader-Session')).toBe(device);expect(headers.get('X-YLReader-CSRF')).toBe('1')
 expect(s.snapshot().state).toBe('signed-out');expect(announce).toHaveBeenCalledTimes(2)
})
it('queued credential write does not cross a replaced account projection',async()=>{
 const f=vi.fn<typeof fetch>().mockResolvedValueOnce(login())
 const s=new BrowserSessionV2(f)
 await s.login('fixture','synthetic')
 const pending=s.updateCredentials('old',{username:'new'})
 s.fixture({id:'other',username:'other',role:'user',created_at:''},'other-device')
 await expect(pending).rejects.toThrow('credentials_change_unconfirmed')
 expect(f).toHaveBeenCalledTimes(1);expect(s.snapshot().user?.id).toBe('other')
})
