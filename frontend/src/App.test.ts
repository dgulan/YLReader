import { createApp, defineComponent, h, nextTick, type App } from 'vue'
import { createPinia, disposePinia, type Pinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import AppShell from './App.vue'
import { setSession } from '@/api/client'
import { useUser } from '@/stores/user'

vi.mock('@/stores/readerConfig', () => ({
  useReaderConfig: () => ({ initialize: vi.fn().mockResolvedValue(undefined) }),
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
