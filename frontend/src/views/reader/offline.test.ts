import { expect, it } from 'vitest'
import { RequestDeadlineError } from '@/api/deadline'
import { ApiError, errorText } from '@/api/client'
import { canReadOffline } from './offline'
it('allows only network and gateway outages to fall back to cached chapters', () => {
  for (const status of [502, 503, 504]) expect(canReadOffline(new ApiError(status, `http_${status}`, null))).toBe(true)
  expect(canReadOffline(new TypeError('network'))).toBe(true)
  for (const status of [400, 401, 403, 404, 409, 422, 500]) expect(canReadOffline(new ApiError(status, 'denied', null))).toBe(false)
  expect(canReadOffline(new ApiError(503, 'session_refresh_uncertain', null))).toBe(false)
})

it('accepts request deadlines as network failures with Chinese retry text, not cancellation', () => {
  const error = new RequestDeadlineError()
  expect(canReadOffline(error)).toBe(true)
  expect(errorText(error)).toBe('网络连接超时，请检查信号后重试')
  expect(canReadOffline(new DOMException('Aborted', 'AbortError'))).toBe(false)
})
