import { anySignal, RequestDeadlineError, withDeadline } from '@/api/deadline'
import { ApiError, getSession, getSessionGeneration, requestBookCover, requestSearchCover, sessionEvents } from '@/api/client'

type Entry = { owner: string; raw: string; base: string; revision?: number; controller: AbortController; refs: number; bytes?: number; url?: string; pending?: Promise<string>; failed?: { until: number; cause: unknown }; queued?: QueueItem }
const covers = new Map<string, Entry>()
const MAX_COVERS = 64, MAX_BYTES = 32 * 1024 * 1024
type QueueItem = { foreground: boolean; run: () => void }
const queue: QueueItem[] = []
let active = 0, activeForeground = 0
let scheduled = false

function pump() {
  while (active < 4 && queue.length) {
    const foreground = queue.findIndex(item => item.foreground)
    // Leave one slot available for a newly visible card when only overscan is active.
    if (foreground < 0 && activeForeground === 0 && active >= 3) break
    queue.splice(Math.max(foreground, 0), 1)[0]!.run()
  }
}

function schedule<T>(entry: Entry, foreground: boolean, signal: AbortSignal, work: () => Promise<T>): Promise<T> {
  return new Promise((resolve, reject) => {
    const item: QueueItem = { foreground, run() {
      signal.removeEventListener('abort', cancel)
      entry.queued = undefined
      active++
      if (item.foreground) activeForeground++
      void work().then(resolve, reject).finally(() => { active--; if (item.foreground) activeForeground--; pump() })
    } }
    function cancel() {
      const index = queue.indexOf(item)
      if (index !== -1) queue.splice(index, 1)
      reject(signal.reason)
    }
    if (signal.aborted) { cancel(); return }
    signal.addEventListener('abort', cancel, { once: true })
    entry.queued = item
    queue.push(item)
    if (!scheduled) {
      // Let that rendering turn's viewport and overscan observations join one queue.
      scheduled = true
      setTimeout(() => { scheduled = false; pump() }, 0)
    }
  })
}

function key(owner: string, id: string) { return JSON.stringify([owner, id]) }

export function coverBase(raw: string, base?: string | null) {
  return /^[a-z][a-z0-9+.-]*:/i.test(raw) ? '' : base ?? ''
}

function releaseCover(slot: string, entry: Entry) {
  if (covers.get(slot) !== entry) return
  covers.delete(slot)
  entry.controller.abort()
  if (entry.url) URL.revokeObjectURL(entry.url)
}

// Insertion order is LRU order; only completed, unpinned URLs may be evicted.
function touch(slot: string, entry: Entry) {
  covers.delete(slot)
  covers.set(slot, entry)
}
function prune() {
  let failures=0
  for(const [slot,e] of covers)if(!e.refs&&!e.pending&&e.failed){
    if(e.failed.until<=Date.now())releaseCover(slot,e);else failures++
  }
  for(const [slot,e] of covers){
    if(failures<=MAX_COVERS)break
    if(!e.refs&&!e.pending&&e.failed){failures--;releaseCover(slot,e)}
  }
  let count = 0, bytes = 0
  for (const entry of covers.values()) {
    if (entry.url) { count++; bytes += entry.bytes ?? 0 }
  }
  for (const [slot, entry] of covers) {
    if (count <= MAX_COVERS && bytes <= MAX_BYTES) break
    if (!entry.url || entry.pending || entry.refs) continue
    count--; bytes -= entry.bytes ?? 0
    releaseCover(slot, entry)
  }
}

let sessionOwner = getSession()?.user.id
let coverGeneration=getSessionGeneration()
sessionEvents.addEventListener('change', () => {
  const nextOwner = getSession()?.user.id
  const nextGeneration=getSessionGeneration()
  if (nextOwner === sessionOwner && nextGeneration===coverGeneration) return
  coverGeneration=nextGeneration
  sessionOwner = nextOwner
  for (const [slot, entry] of covers) {
    releaseCover(slot, entry)
  }
})

export function invalidateBookCover(owner: string, id: string, next?: string, base?: string, revision?: number) {
  const slot = key(owner, id)
  const current = covers.get(slot)
  if (current && (current.raw !== next || (base !== undefined && current.base !== base) || (revision !== undefined && current.revision !== revision))) releaseCover(slot, current)
}

export function cachedBookCover(owner: string, id: string, raw: string, base = '', revision?: number): string | undefined {
  const slot = key(owner, id), entry = covers.get(slot)
  if (entry?.raw === raw && entry.base === base && entry.revision === revision && entry.url) { touch(slot, entry); return entry.url }
}

export function prioritizeBookCover(owner: string, id: string, raw: string, base: string, revision?: number) {
  const entry = covers.get(key(owner, id))
  if (entry?.raw === raw && entry.base === base && entry.revision === revision && entry.queued) {
    entry.queued.foreground = true
    if (!scheduled) pump()
  }
}

function coverEntry(owner: string, id: string, raw: string, base: string, revision?: number) {
  invalidateBookCover(owner, id, raw, base, revision)
  const slot = key(owner, id)
  const existing = covers.get(slot)
  if (existing) return existing
  const entry: Entry = { owner, raw, base, revision, refs: 0, controller: new AbortController() }
  covers.set(slot, entry)
  return entry
}

// A mounted card reserves the exact entry before any asynchronous load. A
// release from an old session/revision cannot unpin its replacement.
export function retainBookCover(owner: string, id: string, raw: string, base = '', revision?: number): () => void {
  if (getSession()?.user.id !== owner) return () => {}
  const slot = key(owner, id), entry = coverEntry(owner, id, raw, base, revision)
  entry.refs++
  let retained = true
  return () => {
    if (!retained) return
    retained = false
    entry.refs--
    if (covers.get(slot) !== entry) return
    if (!entry.refs && !entry.pending && !entry.url && (!entry.failed || entry.failed.until <= Date.now())) releaseCover(slot, entry)
    else prune()
  }
}

async function boundedFetch(signal: AbortSignal, run: (combined: AbortSignal) => Promise<Blob>) {
  return withDeadline(async deadline => {
    const combined = anySignal([signal, deadline])
    combined.throwIfAborted()
    let abort!: () => void
    const cancelled = new Promise<never>((_, reject) => {
      abort = () => reject(combined.reason)
      combined.addEventListener('abort', abort, { once: true })
    })
    try { return await Promise.race([run(combined), cancelled]) }
    finally { combined.removeEventListener('abort', abort) }
  }, 12_000)
}

function loadCoverEntry(
  owner: string,
  id: string,
  raw: string,
  base: string,
  foreground: boolean,
  revision: number | undefined,
  run: (signal: AbortSignal) => Promise<Blob>,
): Promise<string> {
  if (getSession()?.user.id !== owner) return Promise.reject(new Error('Cover owner changed'))
  const slot = key(owner, id), entry = coverEntry(owner, id, raw, base, revision)
  if (entry.url) { touch(slot, entry); return Promise.resolve(entry.url) }
  if (entry.pending) {
    if (foreground) prioritizeBookCover(owner, id, raw, base, revision)
    return entry.pending
  }
  if (entry.failed && Date.now() < entry.failed.until) {touch(slot,entry);return Promise.reject(entry.failed.cause)}
  entry.failed = undefined
  const signal = entry.controller.signal
  entry.pending = schedule(entry, foreground, signal, async () => {
    signal.throwIfAborted()
    if (getSession()?.user.id !== owner) throw new Error('Cover owner changed')
    const blob = await boundedFetch(signal, run)
    signal.throwIfAborted()
    if (getSession()?.user.id !== owner || covers.get(slot) !== entry) throw new Error('Cover owner changed')
    entry.url = URL.createObjectURL(blob)
    entry.bytes = blob.size
    entry.pending = undefined
    touch(slot, entry)
    prune()
    return entry.url
  }).catch(error => {
    if (covers.get(slot) === entry) {
      entry.pending = undefined
      if (!signal.aborted && (error instanceof RequestDeadlineError || error instanceof TypeError
        || (error instanceof Error && error.name === 'AbortError')
        || (error instanceof ApiError && [404, 410, 429, 502, 503, 504].includes(error.status)))) {
        entry.failed = { until: Date.now() + 15_000, cause: error };touch(slot,entry);prune()
      } else if (!entry.refs) releaseCover(slot, entry)
    }
    throw error
  })
  return entry.pending
}

export function loadBookCover(owner: string, id: string, raw: string, base = '', foreground = false, revision?: number): Promise<string> {
  return loadCoverEntry(owner, id, raw, base, foreground, revision, signal => requestBookCover(id, signal))
}

function searchSlotId(sourceId: string, raw: string, base: string) {
  return 'search:' + JSON.stringify([sourceId, raw, base])
}

export function cachedSearchCover(owner: string, sourceId: string, raw: string, base = ''): string | undefined {
  return cachedBookCover(owner, searchSlotId(sourceId, raw, base), raw, base)
}

export function retainSearchCover(owner: string, sourceId: string, raw: string, base = ''): () => void {
  return retainBookCover(owner, searchSlotId(sourceId, raw, base), raw, base)
}

export function prioritizeSearchCover(owner: string, sourceId: string, raw: string, base = '') {
  prioritizeBookCover(owner, searchSlotId(sourceId, raw, base), raw, base)
}

export function loadSearchCover(owner: string, sourceId: string, raw: string, base = '', foreground = false): Promise<string> {
  return loadCoverEntry(owner, searchSlotId(sourceId, raw, base), raw, base, foreground, undefined,
    signal => requestSearchCover(sourceId, raw, base || undefined, signal))
}
