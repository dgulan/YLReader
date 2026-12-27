/* Static shell only. A waiting update cannot replace a live reader tab. */
const CACHE_PREFIX = 'ylreader-shell-'
const CACHE_VERSION = '__YLREADER_SW_VERSION__'
const INDEX_SHA256 = '__YLREADER_SW_INDEX_SHA256__'
const CACHE_NAME = CACHE_PREFIX + CACHE_VERSION
const injected = '__YLREADER_PRECACHE_ASSETS__'
const STATIC_ASSETS = Array.isArray(injected) ? injected : []
const PINNED = new Set(['/manifest.webmanifest', '/icon.svg', '/apple-touch-icon.png', ...STATIC_ASSETS])
const APP_ROUTE = /^(?:\/(?:login|bookshelf|admin|settings(?:\/(?:accounts|sessions|replace-rules))?)\/?|\/(?:reader\/[^/.]+|books\/[^/.]+\/(?:cache|edit)|admin\/sources\/[^/.]+)\/?|\/)$/

function isCacheableResponse(response, url) {
  if (!response || response.status !== 200 || response.type !== 'basic' || response.redirected || response.url !== url) return false
  const h = response.headers
  return !/\b(?:no-store|private)\b/i.test(h.get('Cache-Control') || '') &&
    !/\b(?:cookie|authorization)\b/i.test(h.get('Vary') || '') &&
    !h.has('Set-Cookie') && !h.has('Content-Disposition')
}

async function pin(cache, path) {
  const url = new URL(path, self.location.origin).href
  const response = await fetch(url, { credentials: 'omit', redirect: 'error', cache: 'reload' })
  if (!isCacheableResponse(response, url)) throw new Error('Unusable app shell release')
  if (path === '/') {
    const body = await response.clone().arrayBuffer()
    const hash = Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256', body)), b => b.toString(16).padStart(2, '0')).join('')
    if (hash !== INDEX_SHA256) throw new Error('Mismatched app shell release')
  }
  await cache.put(url, response)
}

self.addEventListener('install', event => {
  event.waitUntil((async () => {
    const cache = await caches.open(CACHE_NAME)
    try {
      await pin(cache, '/')
      // The manifest is generated at build time; do not learn new URLs from requests.
      for (const path of PINNED) await pin(cache, path)
    } catch (error) {
      await caches.delete(CACHE_NAME)
      throw error
    }
    // No skipWaiting: the browser keeps the previous generation for all its clients.
  })())
})

self.addEventListener('activate', event => {
  event.waitUntil((async () => {
    const keys = await caches.keys()
    await Promise.all(keys.filter(key => key.startsWith(CACHE_PREFIX) && key !== CACHE_NAME).map(key => caches.delete(key)))
    // Do not claim a page whose HTML was loaded before this generation activated.
  })())
})

self.addEventListener('fetch', event => {
  const request = event.request
  if (request.method !== 'GET') return
  const url = new URL(request.url)
  if (url.origin !== self.location.origin || url.pathname === '/api' || url.pathname.startsWith('/api/')) return
  const isAppDocument = request.mode === 'navigate' && APP_ROUTE.test(url.pathname)
  if (!isAppDocument && (url.search || !PINNED.has(url.pathname))) return
  const key = isAppDocument ? new URL('/', url.origin).href : url.href
  event.respondWith((async () => {
    const cache = await caches.open(CACHE_NAME)
    // An evicted cache must not import another generation's shell into this worker.
    // The browser can obtain the live shell, but this request never mutates the cache.
    return (await cache.match(key)) || fetch(request)
  })())
})
