import { createApp, defineComponent, h, nextTick, reactive, type App } from 'vue'
import { createPinia, disposePinia, type Pinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import AppShell from './App.vue'
import { setSession, startSessionLifecycle, sessionSnapshot } from '@/api/client'
import { useUser } from '@/stores/user'

const mockReaderConfig = reactive({
  theme: 'day',
  initialize: vi.fn().mockResolvedValue(undefined),
})
vi.mock('@/stores/readerConfig', () => ({
  useReaderConfig: () => mockReaderConfig,
}))

const key = 'ylreader:logout-notice-seen'
const stub = defineComponent({ render: () => h('main', 'synthetic page') })
let app: App | undefined
let pinia: Pinia | undefined
let host: HTMLDivElement | undefined

const spyTimers = () => ({ scheduled: vi.spyOn(globalThis, 'setTimeout'), cleared: vi.spyOn(globalThis, 'clearTimeout') })
let timers: ReturnType<typeof spyTimers>
function activeRetentionTimers() {
  // A router/focus event may schedule unrelated timers. Track the actual 5000ms
  // handles and their corresponding clearTimeout calls instead of global counts.
  return timers.scheduled.mock.calls.flatMap((args, index) =>
    args[1] === 5000 ? [timers.scheduled.mock.results[index]?.value] : [])
    .filter(handle => !timers.cleared.mock.calls.some(args => args[0] === handle)).length
}

function login(id = 'owner-a') {
  setSession({ user: { id, username: id, role: 'user', created_at: '' } })
}

async function mount(path = '/bookshelf', prepare?: (p: Pinia) => void) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/bookshelf', name: 'bookshelf', component: stub },
      { path: '/admin', name: 'admin', component: stub },
      { path: '/read', name: 'reader', component: stub },
      { path: '/login', name: 'login', component: stub },
    ],
  })
  await router.push(path)
  await router.isReady()
  pinia = createPinia()
  prepare?.(pinia)
  host = document.createElement('div')
  document.body.append(host)
  app = createApp(AppShell)
  app.use(pinia).use(router).mount(host)
  await nextTick()
  return router
}

function unmount() {
  app?.unmount()
  app = undefined
  if (pinia) disposePinia(pinia)
  pinia = undefined
  host?.remove()
  host = undefined
}
function notice() { return host?.querySelector<HTMLElement>('#logout-retention') }
function closeButton() { return host?.querySelector<HTMLButtonElement>('[aria-label="关闭本地数据提示"]') }
function expectVisible() {
  expect(notice()).not.toBeNull()
  expect(notice()?.classList.contains('sr-only')).toBe(false)
}
function expectHidden() {
  expect(notice()?.classList.contains('sr-only')).toBe(true)
  const logout = host?.querySelector('button[aria-describedby="logout-retention"]')
  expect(logout?.textContent).toBe('退出')
  expect(notice()?.textContent).toContain('退出后，已保存的本机阅读数据及未同步更改会保留在此浏览器中。')
  expect(notice()?.textContent).toContain('同一账号重新登录后可继续使用。共用设备请使用独立的浏览器配置文件。')
  expect(closeButton()).toBeNull()
}
async function tick(ms: number) { await vi.advanceTimersByTimeAsync(ms); await nextTick() }

beforeEach(() => {
  vi.useFakeTimers()
  timers = spyTimers()
  mockReaderConfig.theme = 'day'
  sessionStorage.removeItem(key)
  setSession(null)
})
afterEach(() => {
  unmount()
  vi.restoreAllMocks()
  setSession(null)
  sessionStorage.removeItem(key)
  vi.useRealTimers()
})

it('shows the complete notice once, hides at exactly five seconds, and retains the logout description', async () => {
  login()
  await mount()
  expectVisible()
  expect(sessionStorage.getItem(key)).toBe('owner-a')
  await tick(4999)
  expectVisible()
  await tick(1)
  expectHidden()
  expect(activeRetentionTimers()).toBe(0)
})

it('allows immediate manual dismissal and does not replay on shell route changes or remount', async () => {
  login()
  const router = await mount()
  expectVisible()
  expect(closeButton()).not.toBeNull()
  closeButton()!.click()
  await nextTick()
  expectHidden()
  expect(document.activeElement).toBe(host?.querySelector('button[aria-describedby="logout-retention"]'))
  expect(activeRetentionTimers()).toBe(0)
  await router.push('/admin')
  await router.push('/bookshelf')
  await nextTick()
  expectHidden()
  unmount()
  await mount()
  expectHidden()
  expect(activeRetentionTimers()).toBe(0)
})

it('cancels the notice timer when entering the reader and does not replay when returning', async () => {
  login()
  const router = await mount()
  await tick(1000)
  expectVisible()
  await router.push('/read')
  await nextTick()
  expect(notice()).toBeNull()
  expect(activeRetentionTimers()).toBe(0)
  await router.push('/bookshelf')
  await nextTick()
  expectHidden()
})

it('clears the marker on logout, and same-account login restarts the five-second notice', async () => {
  login()
  const router = await mount()
  await tick(2000)
  setSession(null)
  await nextTick()
  expect(sessionStorage.getItem(key)).toBeNull()
  expect(notice()).toBeNull()
  login()
  await router.push('/bookshelf')
  await nextTick()
  expectVisible()
  await tick(4999)
  expectVisible()
  await tick(1)
  expectHidden()
})

it('restarts the full timer when switching accounts and never lets the old timer dismiss the new notice', async () => {
  login()
  await mount()
  await tick(4000)
  login('owner-b')
  await nextTick()
  expectVisible()
  expect(sessionStorage.getItem(key)).toBe('owner-b')
  await tick(1000)
  expectVisible()
  await tick(3999)
  expectVisible()
  await tick(1)
  expectHidden()
})

it('preserves a seen same-account marker during initial unknown session restoration on refresh', async () => {
  sessionStorage.setItem(key, 'owner-a')
  const router = await mount('/login', p => { useUser(p).state = 'unknown' })
  expect(sessionStorage.getItem(key)).toBe('owner-a')
  login()
  await router.push('/bookshelf')
  await nextTick()
  expectHidden()
  expect(activeRetentionTimers()).toBe(0)
})

it('degrades to component memory if sessionStorage is disabled and clears timers on unmount', async () => {
  vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => { throw new Error('storage unavailable') })
  vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new Error('storage unavailable') })
  vi.spyOn(Storage.prototype, 'removeItem').mockImplementation(() => { throw new Error('storage unavailable') })
  login()
  const router = await mount()
  expectVisible()
  await router.push('/read')
  await router.push('/bookshelf')
  await nextTick()
  expectHidden()
  login('owner-b')
  await nextTick()
  expectVisible()
  expect(activeRetentionTimers()).toBe(1)
  unmount()
  expect(activeRetentionTimers()).toBe(0)
})

it('YLB-008 hides protected content during BFCache recovery without losing the route', async () => {
  login()
  const router=await mount('/read')
  const first={id:'owner-a',username:'owner-a',role:'user',created_at:''}
  const recovered = () => Response.json(first, { headers: { 'X-YLReader-Session': '11111111-1111-4111-8111-111111111111' } })
  const f=vi.fn<typeof fetch>().mockResolvedValueOnce(recovered())
    .mockResolvedValueOnce(recovered())
    .mockResolvedValueOnce(new Response(null,{status:401}))
  vi.stubGlobal('fetch',f)
  try {
    await startSessionLifecycle()
    window.dispatchEvent(new Event('pagehide'))
    await tick(0)
    expect(sessionSnapshot().state).toBe('unknown')
    expect(router.currentRoute.value.fullPath).toBe('/read')
    expect(host?.textContent).not.toContain('synthetic page')
    expect(host?.textContent).toContain('正在确认登录状态')
    const show=new Event('pageshow');Object.defineProperty(show,'persisted',{value:true})
    window.dispatchEvent(show);await tick(0)
    expect(sessionSnapshot().state).toBe('signed-in')
    expect(router.currentRoute.value.fullPath).toBe('/read')
    expect(host?.textContent).toContain('synthetic page')
    window.dispatchEvent(new StorageEvent('storage',{key:'ylreader-v2-session-change',newValue:'fixture-change'}))
    await tick(0)
    expect(router.currentRoute.value.path).toBe('/login')
    expect(router.currentRoute.value.query.redirect).toBe('/read')
  } finally {vi.unstubAllGlobals()}
})

it('directly replacing a confirmed reader owner discards the old route before mounting another owner',async()=>{
  login('owner-a')
  const router=await mount('/read')
  expect(host?.querySelector('main')).not.toBeNull()
  login('owner-b')
  await tick(0)
  expect(router.currentRoute.value.path).toBe('/bookshelf')
  expect(host?.textContent).not.toContain('owner-a')
  expect(host?.textContent).toContain('owner-b')
})

it('syncs document theme-color and root/body background across day, scroll, night and shell routes', async () => {
  login('owner-a')
  const router = await mount('/read')
  expect(document.querySelector<HTMLMetaElement>('meta[name="theme-color"]')?.content).toBe('#fbfbf7')
  expect(document.documentElement.style.backgroundColor).toBe('rgb(251, 251, 247)')
  expect(document.body.style.backgroundColor).toBe('rgb(251, 251, 247)')
  expect(document.documentElement.style.colorScheme).toBe('light')

  const dayMeta = document.querySelector<HTMLMetaElement>('meta[name="theme-color"]')
  mockReaderConfig.theme = 'scroll'
  await nextTick()
  const scrollMeta = document.querySelector<HTMLMetaElement>('meta[name="theme-color"]')
  expect(scrollMeta).not.toBe(dayMeta)
  expect(scrollMeta?.content).toBe('#EAE4DA')
  expect(document.documentElement.style.backgroundColor).toBe('rgb(234, 228, 218)')
  expect(document.body.style.backgroundColor).toBe('rgb(234, 228, 218)')
  expect(document.documentElement.style.colorScheme).toBe('light')

  mockReaderConfig.theme = 'night'
  await nextTick()
  expect(document.querySelector<HTMLMetaElement>('meta[name="theme-color"]')?.content).toBe('#1d2422')
  expect(document.documentElement.style.backgroundColor).toBe('rgb(29, 36, 34)')
  expect(document.body.style.backgroundColor).toBe('rgb(29, 36, 34)')
  expect(document.documentElement.style.colorScheme).toBe('dark')

  await router.push('/bookshelf')
  await nextTick()
  expect(document.querySelector<HTMLMetaElement>('meta[name="theme-color"]')?.content).toBe('#fcfbf8')
  expect(document.documentElement.style.backgroundColor).toBe('')
  expect(document.body.style.backgroundColor).toBe('')
  expect(document.documentElement.style.colorScheme).toBe('')
})

it('surfaces safe recovery failure reasons, in-flight button feedback, and transient resume retry', async () => {
  login('owner-a')
  await mount('/read')
  const account = { id: 'owner-a', username: 'owner-a', role: 'user', created_at: '' }
  let resolveRetry!: (response: Response) => void
  const f = vi.fn<typeof fetch>()
    .mockRejectedValueOnce(new TypeError('Load failed'))
    .mockResolvedValueOnce(new Response(null, { status: 503 }))
    .mockResolvedValueOnce(Response.json(account)) // missing X-YLReader-Session -> 502 invalid_session_receipt
    .mockImplementationOnce(() => new Promise<Response>(resolve => { resolveRetry = resolve }))
  vi.stubGlobal('fetch', f)
  try {
    // Trigger unknown state via pagehide, then manually retry through failure modes
    window.dispatchEvent(new Event('pagehide'))
    await tick(0)
    expect(sessionSnapshot().state).toBe('unknown')
    expect(host?.textContent).toContain('正在确认登录状态')

    const retryButton = () => host?.querySelector<HTMLButtonElement>('.session-recovery button')

    // 1. Network TypeError -> safe diagnostic alert without leaking raw error text
    retryButton()?.click()
    await tick(10)
    expect(host?.textContent).toContain('登录状态确认失败')
    expect(host?.querySelector('.session-recovery-error')?.textContent).toContain('无法连接服务器')
    expect(host?.textContent).not.toContain('Load failed')
    expect(retryButton()?.disabled).toBe(false)

    // 2. HTTP 503 -> service unavailable status
    retryButton()?.click()
    await tick(10)
    expect(host?.querySelector('.session-recovery-error')?.textContent).toContain('服务暂不可用（503）')

    // 3. Missing X-YLReader-Session header -> 502 invalid_session_receipt
    retryButton()?.click()
    await tick(10)
    expect(host?.querySelector('.session-recovery-error')?.textContent).toContain('会话响应头异常（502）')

    // 4. In-flight click disables button and shows 确认中…; recovery clears alert & mounts route
    retryButton()?.click()
    await vi.waitFor(() => {
      expect(retryButton()?.disabled).toBe(true)
      expect(retryButton()?.textContent).toBe('确认中…')
      expect(typeof resolveRetry).toBe('function')
    })
    resolveRetry(Response.json(account, { headers: { 'X-YLReader-Session': '11111111-1111-4111-8111-111111111111' } }))
    await tick(10)
    expect(sessionSnapshot().state).toBe('signed-in')
    expect(host?.querySelector('.session-recovery')).toBeNull()
    expect(host?.textContent).toContain('synthetic page')
  } finally { vi.unstubAllGlobals() }
})

it('auto-retries once after a transient transport error on visibility resume', async () => {
  vi.useFakeTimers()
  const account = { id: 'owner-a', username: 'owner-a', role: 'user', created_at: '' }
  const recovered = () => Response.json(account, { headers: { 'X-YLReader-Session': '11111111-1111-4111-8111-111111111111' } })
  const f = vi.fn<typeof fetch>()
    .mockResolvedValueOnce(recovered())
    .mockRejectedValueOnce(new TypeError('Load failed'))
    .mockResolvedValueOnce(recovered())
  vi.stubGlobal('fetch', f)
  try {
    login('owner-a')
    await mount('/read')
    await startSessionLifecycle()
    window.dispatchEvent(new Event('pagehide'))
    await nextTick()
    expect(sessionSnapshot().state).toBe('unknown')

    Object.defineProperty(document, 'visibilityState', { value: 'visible', configurable: true })
    document.dispatchEvent(new Event('visibilitychange'))
    await Promise.resolve()
    await Promise.resolve()
    await Promise.resolve()
    expect(sessionSnapshot().state).toBe('unknown')

    await vi.advanceTimersByTimeAsync(650)
    expect(sessionSnapshot().state).toBe('signed-in')
    expect(host?.textContent).toContain('synthetic page')
  } finally {
    vi.useRealTimers()
    vi.unstubAllGlobals()
  }
})
