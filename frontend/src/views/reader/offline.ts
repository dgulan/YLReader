import { ApiError } from '@/api/client'
import { RequestDeadlineError } from '@/api/deadline'
const onlineSourceDomainCodes = new Set([
  'source_request_failed',
  'source_timeout',
  'sandbox_timeout',
  'response_too_large',
  'redirect_limit',
])
export function isOnlineSourceDomainError(error: unknown): error is ApiError {
  return error instanceof ApiError && (error.status === 502 || error.status === 504) && onlineSourceDomainCodes.has(error.code)
}
export function canReadOffline(error: unknown) {
  return error instanceof RequestDeadlineError || error instanceof TypeError || (error instanceof ApiError && [502, 503, 504].includes(error.status) && !error.code.startsWith('session_refresh_'))
}
