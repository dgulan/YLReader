import { ApiError } from '@/api/client'

export type MutationIntent = {
  kind: 'mapping' | 'switch' | 'override' | 'clear'
  source?: string
  url?: string
}
type PendingMutation = MutationIntent & { token: string }

// Keep uncertainty across dialog close/remount/reload in this tab.
// No automatic retry: a fresh authoritative read must establish the requested state.
export function createMutationFence() {
  const fallback = new Map<string, PendingMutation>()
  const failedWrites = new Set<string>()
  const key = (owner: string, book: string, scope: string) => 'ylreader:unconfirmed-reader:' + JSON.stringify([owner,book,scope])
  function get(k: string): PendingMutation | undefined {
    try {
      const raw = sessionStorage.getItem(k)
      if (raw) return JSON.parse(raw) as PendingMutation
      if (!failedWrites.has(k)) return undefined
    } catch { /* Memory fallback if unavailable. */ }
    return fallback.get(k)
  }
  function begin(k: string, intent: MutationIntent) {
    const value = {...intent,token:crypto.randomUUID()}
    fallback.set(k,value)
    try { sessionStorage.setItem(k,JSON.stringify(value));failedWrites.delete(k) } catch { failedWrites.add(k) }
    return value
  }
  function complete(k: string, value: PendingMutation) {
    if (get(k)?.token !== value.token) return
    fallback.delete(k);failedWrites.delete(k)
    try { sessionStorage.removeItem(k) } catch { /* Storage unavailable. */ }
  }
  return {key,get,begin,complete}
}
export function definiteMutationRejection(error: unknown) {
  return error instanceof ApiError && [400,401,403,404,409,422].includes(error.status) &&
    error.code !== 'stale_session_projection' && error.code !== 'session_account_changed'
}

// Only the SetChapterOverride handler performs these source trial operations
// before opening the write transaction. Other 5xx responses are ambiguous.
export function definiteOverrideTrialRejection(error: unknown) {
  if (!(error instanceof ApiError)) return false
  const body=error.data as {error?:{code?:unknown}}|null
  if(body?.error?.code!==error.code)return false
  return error.status===502&&['source_request_failed','response_too_large','redirect_limit'].includes(error.code) ||
         error.status===504&&['source_timeout','sandbox_timeout'].includes(error.code)
}
