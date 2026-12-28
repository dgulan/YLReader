import { afterEach, describe, expect, it, vi } from 'vitest'
import swSource from '../public/sw.js?raw'
import manifestRaw from '../public/manifest.webmanifest?raw'
import { isCacheableShellURL, registerAppShell } from './pwa'

afterEach(() => {
  vi.restoreAllMocks()
})

describe('PWA app shell', () => {
  it('never caches /api/*, non-GET, cross-origin, or sw.js requests', () => {
    const origin = 'https://reader.example.com'
    expect(isCacheableShellURL('https://reader.example.com/assets/app.js', origin)).toBe(true)
    expect(isCacheableShellURL('https://reader.example.com/bookshelf', origin)).toBe(true)
    expect(isCacheableShellURL('https://reader.example.com/api/v1/books', origin)).toBe(false)
    expect(isCacheableShellURL('https://reader.example.com/api/v1/auth/me', origin)).toBe(false)
    expect(isCacheableShellURL('https://reader.example.com/sw.js', origin)).toBe(false)
    expect(isCacheableShellURL('https://reader.example.com/readyz', origin)).toBe(false)
    expect(isCacheableShellURL('https://reader.example.com/download/private-file', origin)).toBe(false)
    expect(isCacheableShellURL('https://reader.example.com/assets/app.js?unexpected', origin)).toBe(false)
    expect(isCacheableShellURL('https://other.example.com/assets/app.js', origin)).toBe(false)
    expect(isCacheableShellURL('https://reader.example.com/assets/app.js', origin, 'POST')).toBe(false)
  })

  it('public/sw.js explicitly rejects /api/*, Set-Cookie, and non-basic responses and manifest is valid JSON', () => {
    expect(swSource).toContain("url.pathname.startsWith('/api/')")
    expect(swSource).toContain("response.type !== 'basic'")
    expect(swSource).toContain("h.has('Set-Cookie')")
    expect(swSource).toContain('no-store')
    const manifest = JSON.parse(manifestRaw) as { start_url?: string; display?: string }
    expect(manifest.start_url).toBe('/bookshelf')
    expect(manifest.display).toBe('standalone')
  })

  it('registers /sw.js only in production builds', async () => {
    const register = vi.fn(async () => ({}) as ServiceWorkerRegistration)
    Object.defineProperty(navigator, 'serviceWorker', {
      configurable: true,
      value: { register },
    })
    await registerAppShell(false)
    expect(register).not.toHaveBeenCalled()
    await registerAppShell(true)
    expect(register).toHaveBeenCalledWith('/sw.js', { scope: '/', updateViaCache: 'none' })
  })
})

it('pins the 180px Apple icon in the public static shell', () => {
  expect(swSource).toContain("'/apple-touch-icon.png'")
})

it('notices an already-installing waiting worker without initiating another update', async () => {
  const worker = new EventTarget() as EventTarget & { state: string }
  worker.state = 'installing'
  const update = vi.fn(async () => {})
  const registration = Object.assign(new EventTarget(), {
    active: {}, installing: worker, waiting: undefined as typeof worker | undefined, update,
  })
  const notice = vi.fn()
  Object.defineProperty(navigator, 'serviceWorker', {
    configurable: true,
    value: { controller: {}, register: vi.fn(async () => registration) },
  })
  // Capture scoped listeners rather than leaving mocked registration closures
  // attached to the test document/window after the test.
  vi.spyOn(window, 'addEventListener').mockImplementation(() => {})
  vi.spyOn(document, 'addEventListener').mockImplementation(() => {})
  await registerAppShell(true, notice)
  expect(update).not.toHaveBeenCalled()
  worker.state = 'installed'
  registration.waiting = worker
  worker.dispatchEvent(new Event('statechange'))
  expect(notice).toHaveBeenCalledTimes(1)
})

it('revalidates normally on open, coalesces checks, and retries only on a later user/network event', async () => {
  let rejectCheck!: () => void
  const first = new Promise<void>((_resolve, reject) => { rejectCheck = () => reject(new Error('offline')) })
  const update = vi.fn().mockReturnValueOnce(first).mockResolvedValue(undefined)
  const registration = Object.assign(new EventTarget(), {
    active: {}, installing: undefined, waiting: undefined as object | undefined, update,
  })
  let online: EventListener | undefined
  let visible: EventListener | undefined
  vi.spyOn(window, 'addEventListener').mockImplementation((name, listener) => {
    if (name === 'online') online = listener as EventListener
  })
  vi.spyOn(document, 'addEventListener').mockImplementation((name, listener) => {
    if (name === 'visibilitychange') visible = listener as EventListener
  })
  vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('visible')
  vi.spyOn(navigator, 'onLine', 'get').mockReturnValue(true)
  Object.defineProperty(navigator, 'serviceWorker', {
    configurable: true,
    value: { controller: {}, register: vi.fn(async () => registration) },
  })
  await registerAppShell(true)
  expect(update).toHaveBeenCalledTimes(1)
  online?.(new Event('online'))
  visible?.(new Event('visibilitychange'))
  expect(update).toHaveBeenCalledTimes(1)
  rejectCheck()
  await new Promise(resolve => setTimeout(resolve, 0))
  expect(update).toHaveBeenCalledTimes(1)
  online?.(new Event('online'))
  await new Promise(resolve => setTimeout(resolve, 0))
  expect(update).toHaveBeenCalledTimes(2)
  registration.waiting = {}
  visible?.(new Event('visibilitychange'))
  expect(update).toHaveBeenCalledTimes(2)
})
