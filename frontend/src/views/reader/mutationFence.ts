import { ApiError } from '@/api/client'

export type MutationIntent = {
  kind: 'mapping' | 'mapping-delete' | 'switch' | 'override' | 'clear' | 'add-book'
  source?: string
  url?: string
  mappingId?: string
}
export type PendingMutation = MutationIntent & { token: string }

// Share in-memory fallback state across components in this tab so cross-page
// fences (e.g. BookshelfView <-> SourceSwitcher) still agree when sessionStorage
// is unavailable or hits quota limits.
const sharedFallback = new Map<string, PendingMutation>()
const sharedFailedWrites = new Set<string>()
// Only durable editor operations use this cleanup journal. A failed local
// removal of a known result must not be misreported as an unknown server write.
const sharedKnownCleanup = new Map<string, PendingMutation>()

export function clearMutationFenceMemory() {
  sharedFallback.clear()
  sharedFailedWrites.clear()
  sharedKnownCleanup.clear()
}

// Keep uncertainty across dialog close/remount/reload in this tab.
// No automatic retry: a fresh authoritative read must establish the requested state.
export function createMutationFence() {
  const fallback = sharedFallback
  const failedWrites = sharedFailedWrites
  const knownCleanup = sharedKnownCleanup
  const key = (owner: string, book: string, scope: string) => 'ylreader:unconfirmed-reader:' + JSON.stringify([owner,book,scope])
  function get(k: string): PendingMutation | undefined {
    try {
      const raw = sessionStorage.getItem(k)
      if (raw) return JSON.parse(raw) as PendingMutation
      if (!failedWrites.has(k)) {
        fallback.delete(k)
        return undefined
      }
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
  // The editor must persist an intent before sending a write: a page reload
  // cannot recover an in-memory-only fence. Existing reader callers retain
  // their original fallback semantics.
  function clearKnown(k: string) {
    const value=knownCleanup.get(k)
    if (!value) return
    try {
      const raw=sessionStorage.getItem(k)
      if (raw && (JSON.parse(raw) as PendingMutation).token===value.token) {
        sessionStorage.removeItem(k)
        if (sessionStorage.getItem(k)===raw) return
      }
      // Do not erase an unrelated token even if it now occupies the same key.
      if(fallback.get(k)?.token===value.token)fallback.delete(k)
      knownCleanup.delete(k);failedWrites.delete(k)
    } catch { /* Keep conservative protection until storage is accessible. */ }
  }
  function beginDurable(k: string, intent: MutationIntent) {
    const value = {...intent,token:crypto.randomUUID()},raw=JSON.stringify(value)
    let wrote=false
    try {
      if(sessionStorage.getItem(k)!==null)return undefined
      sessionStorage.setItem(k,raw);wrote=true
      if(sessionStorage.getItem(k)===raw){
        fallback.set(k,value);failedWrites.delete(k)
        return value
      }
    } catch { /* A write is not admitted without a successful readback. */ }
    if(wrote){
      // No API call was made. The local marker is cleanup-only, not an
      // unknown network result. Attempt token-matched removal immediately.
      fallback.set(k,value);knownCleanup.set(k,value);clearKnown(k)
    }
    return undefined
  }
  function completeDurable(k:string,value:PendingMutation){
    if(get(k)?.token!==value.token)return
    knownCleanup.set(k,value);clearKnown(k)
  }
  function entries(owner: string, book: string, scopePrefix: string) {
    const prefix = 'ylreader:unconfirmed-reader:'
    const keys = new Set(fallback.keys())
    try {
      for (let i=0; i<sessionStorage.length; i++) {
        const k=sessionStorage.key(i)
        if (k?.startsWith(prefix)) keys.add(k)
      }
    } catch { /* Previously retained intents remain discoverable in memory. */ }
    return [...keys].flatMap(k => {
      try {
        const parts: unknown = JSON.parse(k.slice(prefix.length))
        if (!Array.isArray(parts) || parts.length!==3 || parts[0]!==owner ||
            parts[1]!==book || typeof parts[2]!=='string' || !parts[2].startsWith(scopePrefix)) return []
        clearKnown(k)
        const intent=get(k)
        return intent ? [{key:k,intent,cleanupOnly:knownCleanup.get(k)?.token===intent.token}] : []
      } catch { return [] }
    })
  }
  return {key,get,begin,complete,beginDurable,completeDurable,entries}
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
