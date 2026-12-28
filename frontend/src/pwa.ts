export function registerAppShell(prod = import.meta.env.PROD, onWaiting?: () => void): Promise<ServiceWorkerRegistration | undefined> {
  if (!prod || typeof window === 'undefined' || !('serviceWorker' in navigator)) {
    return Promise.resolve(undefined)
  }
  return navigator.serviceWorker.register('/sw.js', { scope: '/', updateViaCache: 'none' }).then(registration => {
    if (onWaiting) {
      const notice = () => {
        if (registration.waiting && navigator.serviceWorker.controller) onWaiting()
      }
      const watched = new WeakSet<ServiceWorker>()
      const observeInstalling = () => {
        const worker = registration.installing
        if (!worker || watched.has(worker)) return
        watched.add(worker)
        worker.addEventListener('statechange', () => {
          if (worker.state === 'installed') notice()
        })
      }
      notice()
      observeInstalling()
      registration.addEventListener('updatefound', observeInstalling)
    }
    // Ask the browser to revalidate the script on open and when the user
    // returns or reconnects. A rollback is a content change, not necessarily
    // a newer Last-Modified timestamp. Never refresh/replace an active page,
    // and let a waiting worker activate only after its old clients close.
    let checking = false
    const check = () => {
      if (checking || !registration.active || registration.installing ||
          registration.waiting || navigator.onLine === false) return
      checking = true
      void registration.update().catch(() => undefined).finally(() => { checking = false })
    }
    window.addEventListener('online', check)
    document.addEventListener('visibilitychange', () => {
      if (document.visibilityState === 'visible') check()
    })
    check()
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
