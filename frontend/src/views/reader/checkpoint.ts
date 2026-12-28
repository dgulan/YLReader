import { onBeforeSessionInvalidate } from '@/api/client'

// Ordinary callers share one outcome; only explicit deferred intents run later.
export function singleFlight<T>(run: () => Promise<T>) {
  let pending: Promise<T> | undefined
  const invoke = () => {
    pending ??= Promise.resolve().then(run).finally(() => { pending = undefined })
    return pending
  }
  // An explicit reconnect intent must survive an older in-flight failure.
  // Ordinary callers still share that outcome without scheduling retries.
  return Object.assign(invoke, { afterPending: (next: () => Promise<T>) => pending ? pending.then(next, next) : next() })
}

export function watchPageCheckpoint(checkpoint: (pageHide?: boolean) => void, doc: Document = document, win: Window = window) {
  const visibility = () => { if (doc.visibilityState === 'hidden') checkpoint() }
  // Production lifecycle is registered first in main.ts. Use its synchronous
  // pre-invalidation hook, but retain the ordinary listener for standalone
  // readers/tests. Each native pagehide event is processed at most once.
  const seen = new WeakSet<Event>()
  const pagehide = (event: Event) => {
    if (seen.has(event)) return
    seen.add(event)
    checkpoint(true)
  }
  const unregister = win === window ? onBeforeSessionInvalidate(pagehide) : () => {}
  doc.addEventListener('visibilitychange', visibility)
  win.addEventListener('pagehide', pagehide)
  return () => {
    unregister()
    doc.removeEventListener('visibilitychange', visibility)
    win.removeEventListener('pagehide', pagehide)
  }
}
