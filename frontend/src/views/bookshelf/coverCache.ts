import { ApiError, getSession, getSessionGeneration, requestBookCover, sessionEvents } from '@/api/client'

type Entry = { owner: string; raw: string; base: string; revision?: number; controller: AbortController; url?: string; pending?: Promise<string>; failed?: { until: number; cause: unknown }; queued?: QueueItem }
const covers = new Map<string, Entry>()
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
  covers.delete(slot)
  entry.controller.abort()
  if (entry.url) URL.revokeObjectURL(entry.url)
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
  const entry = covers.get(key(owner, id))
  if (entry?.raw === raw && entry.base === base && entry.revision === revision) return entry.url
}

export function prioritizeBookCover(owner: string, id: string, raw: string, base: string, revision?: number) {
  const entry = covers.get(key(owner, id))
  if (entry?.raw === raw && entry.base === base && entry.revision === revision && entry.queued) {
    entry.queued.foreground = true
    if (!scheduled) pump()
  }
}

export function loadBookCover(owner: string, id: string, raw: string, base = '', foreground = false, revision?: number): Promise<string> {
  if (getSession()?.user.id !== owner) return Promise.reject(new Error('Cover owner changed'))
  invalidateBookCover(owner, id, raw, base, revision)
  const slot = key(owner, id)
  const current = covers.get(slot)
  if (current?.url) return Promise.resolve(current.url)
  if (current?.pending) {
    if (foreground) prioritizeBookCover(owner, id, raw, base, revision)
    return current.pending
  }
  if (current?.failed && Date.now() < current.failed.until) return Promise.reject(current.failed.cause)
  const entry: Entry = { owner, raw, base, revision, controller: new AbortController() }
  covers.set(slot, entry)
  const signal = entry.controller.signal
  entry.pending = schedule(entry, foreground, signal, async () => {
    signal.throwIfAborted()
    if (getSession()?.user.id !== owner) throw new Error('Cover owner changed')
    const blob = await requestBookCover(id, signal)
    signal.throwIfAborted()
    if (getSession()?.user.id !== owner) throw new Error('Cover owner changed')
    entry.url = URL.createObjectURL(blob)
    return entry.url
  }).catch(error => {
    if (covers.get(slot) === entry) {
      entry.pending = undefined
      if (!signal.aborted && error instanceof ApiError && [404, 410, 429, 502, 503, 504].includes(error.status)) {
        entry.failed = { until: Date.now() + 15_000, cause: error }
      } else covers.delete(slot)
    }
    throw error
  })
  return entry.pending
}
