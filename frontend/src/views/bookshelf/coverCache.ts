import { getSession, requestBookCover, sessionEvents } from '@/api/client'

type Entry = { owner: string; raw: string; base: string; controller: AbortController; url?: string; pending?: Promise<string> }
const covers = new Map<string, Entry>()
const queue: (() => void)[] = []
let active = 0

function pump() {
  while (active < 4 && queue.length) queue.shift()!()
}

function schedule<T>(work: () => Promise<T>): Promise<T> {
  return new Promise((resolve, reject) => {
    queue.push(() => {
      active++
      void work().then(resolve, reject).finally(() => { active--; pump() })
    })
    pump()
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
sessionEvents.addEventListener('change', () => {
  const nextOwner = getSession()?.user.id
  if (nextOwner === sessionOwner) return
  const previousOwner = sessionOwner
  sessionOwner = nextOwner
  for (const [slot, entry] of covers) {
    if (entry.owner === previousOwner) releaseCover(slot, entry)
  }
})

export function invalidateBookCover(owner: string, id: string, next?: string, base?: string) {
  const slot = key(owner, id)
  const current = covers.get(slot)
  if (current && (current.raw !== next || (base !== undefined && current.base !== base))) releaseCover(slot, current)
}

export function cachedBookCover(owner: string, id: string, raw: string, base = ''): string | undefined {
  const entry = covers.get(key(owner, id))
  if (entry?.raw === raw && entry.base === base) return entry.url
}

export function loadBookCover(owner: string, id: string, raw: string, base = ''): Promise<string> {
  invalidateBookCover(owner, id, raw, base)
  const slot = key(owner, id)
  const current = covers.get(slot)
  if (current?.url) return Promise.resolve(current.url)
  if (current?.pending) return current.pending
  const entry: Entry = { owner, raw, base, controller: new AbortController() }
  covers.set(slot, entry)
  const signal = entry.controller.signal
  entry.pending = schedule(async () => {
    signal.throwIfAborted()
    if (getSession()?.user.id !== owner) throw new Error('Cover owner changed')
    const blob = await requestBookCover(id, signal)
    signal.throwIfAborted()
    if (getSession()?.user.id !== owner) throw new Error('Cover owner changed')
    entry.url = URL.createObjectURL(blob)
    return entry.url
  }).catch(error => {
    if (covers.get(slot) === entry) covers.delete(slot)
    throw error
  })
  return entry.pending
}
