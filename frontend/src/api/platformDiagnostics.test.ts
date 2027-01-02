import { expect, it, vi } from 'vitest'
import { BrowserSessionError } from './browserSessionV2'
import { loginSession } from './client'
import { RequestDeadlineError } from './deadline'
import { emptySearchMessage, loginMessage } from './platformDiagnostics'

it('does not present a failed search as an ordinary no-match', () => {
  expect(emptySearchMessage(0, 1)).toMatch('搜索失败')
  expect(emptySearchMessage(0, 0)).not.toMatch('搜索失败')
  expect(emptySearchMessage(1, 1)).toBeNull()
})
it('distinguishes trust, wrong credentials, throttling and operational failures without displaying server input', () => {
  for (const [status, msg] of [[401,'用户名或密码'],[403,'安全校验'],[429,'尝试过多'],[503,'服务暂不可用']] as const) {
    const displayed=loginMessage(new BrowserSessionError(status,'internal details'),true)
    expect(displayed).toContain(msg)
    expect(displayed).not.toContain('internal details')
  }
  expect(loginMessage(new BrowserSessionError(503, 'auth_lock_timeout'), true)).toContain('等待超时')
  expect(loginMessage(new RequestDeadlineError(),true)).toContain('超时')
  expect(loginMessage(new Error('internal details'),true)).toContain('检查网络')
  expect(loginMessage(undefined,false)).toContain('不受信任')
})

it('handles the real client error adapter without exposing its payload', async () => {
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response('private fixture', {status:403})))
  try {
    await expect(loginSession('fixture','synthetic')).rejects.toSatisfy(
      (e: unknown) => loginMessage(e,true).includes('安全校验') && !loginMessage(e,true).includes('private fixture'))
  } finally { vi.unstubAllGlobals() }
})
