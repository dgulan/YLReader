export function registerAppShell(prod = import.meta.env.PROD, onWaiting?: () => void): Promise<ServiceWorkerRegistration | undefined> {
  if (!prod || typeof window === 'undefined' || !('serviceWorker' in navigator)) {
    return Promise.resolve(undefined)
  }
  return navigator.serviceWorker.register('/sw.js', { scope: '/', updateViaCache: 'none' }).then(registration => {
    if (onWaiting) {
      const notice = () => {
        if (registration.waiting && navigator.serviceWorker.controller) onWaiting()
      }
      notice()
      registration.addEventListener('updatefound', () => {
        const worker = registration.installing
        worker?.addEventListener('statechange', () => {
          if (worker.state === 'installed') notice()
        })
      })
    }
    return registration
  }).catch(() => undefined)
}

export function isCacheableShellURL(rawUrl: string, origin: string, method = 'GET'): boolean {
  if (method.toUpperCase() !== 'GET') return false
  let parsed: URL
  try {
    parsed = new URL(rawUrl, origin)
  } catch {
    return false
  }
  if (parsed.origin !== origin) return false
  if (parsed.pathname === '/api' || parsed.pathname.startsWith('/api/')) return false
  if (parsed.pathname.startsWith('/assets/')) return !parsed.search
  return /^(?:\/(?:login|bookshelf|admin|settings(?:\/(?:accounts|sessions|replace-rules))?)\/?|\/(?:reader\/[^/.]+|books\/[^/.]+\/(?:cache|edit)|admin\/sources\/[^/.]+)\/?|\/(?:manifest\.webmanifest|icon\.svg)?)$/.test(parsed.pathname)
}
