export class RequestDeadlineError extends Error {
  constructor() { super('request deadline exceeded'); this.name = 'RequestDeadlineError' }
}
export async function withDeadline<T>(run: (signal: AbortSignal) => Promise<T>, milliseconds = 15_000): Promise<T> {
  const controller = new AbortController()
  let timer: ReturnType<typeof setTimeout> | undefined
  const deadline = new Promise<never>((_, reject) => {
    timer = setTimeout(() => { const error = new RequestDeadlineError(); controller.abort(error); reject(error) }, milliseconds)
  })
  try { return await Promise.race([Promise.resolve().then(() => run(controller.signal)), deadline]) }
  finally { clearTimeout(timer) }
}

// AbortSignal.any is missing before Safari 17.4 and Chrome 116.
export function anySignal(signals: readonly AbortSignal[]): AbortSignal {
  if (typeof AbortSignal.any === 'function') return AbortSignal.any([...signals])
  const controller = new AbortController()
  const stop = () => { for (const signal of signals) signal.removeEventListener('abort', abort) }
  const abort = (event: Event) => { stop(); controller.abort((event.target as AbortSignal).reason) }
  for (const signal of signals) {
    if (signal.aborted) { stop(); controller.abort(signal.reason); break }
    signal.addEventListener('abort', abort, { once: true })
  }
  return controller.signal
}
