import 'fake-indexeddb/auto'
import { createPinia } from 'pinia'
import { createApp, h, nextTick } from 'vue'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { afterEach, expect, it, vi } from 'vitest'
import { getSession, setSession, type Model } from '@/api/client'
import { api } from '@/api/reader'
import LoginView from '@/views/admin/LoginView.vue'
import { useReaderConfig } from './readerConfig'
import { useUser } from './user'

const credentials = (id: string): Model<'TokensResponse'> => ({
  access_token: id, refresh_token: id + '-refresh', token_type: 'Bearer', expires_in: 900,
  user: { id, username: id, role: 'user', token_version: 1, created_at: '2026-11-12T00:00:00Z' },
})
const disposals: Array<() => void> = []
afterEach(() => { for (const dispose of disposals.splice(0).reverse()) dispose(); setSession(null) })
function deferred<T>() {
  let resolve!: (value: T) => void, reject!: (reason: unknown) => void
  const promise = new Promise<T>((ok, fail) => { resolve = ok; reject = fail })
  return { promise, resolve, reject }
}

it.each(['GET', 'PATCH'] as const)('CF-0288 aborts an owned %s and discards late results', async method => {
  const store = useReaderConfig(createPinia())
  disposals.push(() => store.$dispose())
  const old = deferred<Model<'Settings'>>()
  const fresh = deferred<Model<'Settings'>>()
  const read = vi.spyOn(api, 'settings')
  const write = vi.spyOn(api, 'patchSettings')
  read.mockImplementationOnce(() => method === 'GET' ? old.promise : Promise.resolve({}))
    .mockImplementationOnce(() => fresh.promise)
  if (method === 'PATCH') write.mockImplementationOnce(() => old.promise)
  setSession(credentials('a'))
  let pending = store.initialize('a')
  if (method === 'PATCH') {
    await pending
    store.setFont(26)
    await vi.waitFor(() => expect(write).toHaveBeenCalledTimes(1))
    pending = store.sync()
  }
  await vi.waitFor(() => expect(read).toHaveBeenCalledTimes(1))
  const signal = method === 'GET' ? read.mock.calls[0]![0]! : write.mock.calls[0]![1]!
  setSession(credentials('b'))
  const abortedOnReset = signal.aborted
  const loading = store.initialize('b')
  await vi.waitFor(() => expect(read).toHaveBeenCalledTimes(2))
  if (method === 'GET') old.resolve({ 'reader.theme': 'night' })
  else old.reject(new Error('old account only'))
  await pending
  expect(store.loading).toBe(true)
  expect(store.error).toBe('')
  fresh.resolve({ 'reader.theme': 'day' })
  await loading
  write.mockResolvedValueOnce({ 'reader.theme': 'green' })
  store.setTheme('green')
  await store.sync()
  expect(store.theme).toBe('green')
  expect(store.loading).toBe(false)
  expect(abortedOnReset).toBe(true)
})

it.each(['success', 'failure'] as const)('CF-0371 ignores late login %s at the real form', async outcome => {
  const first = deferred<Model<'TokensResponse'>>()
  const second = deferred<Model<'TokensResponse'>>()
  const login = vi.spyOn(api, 'login').mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise)
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { path: '/login', component: LoginView },
    { path: '/bookshelf', component: { render: () => h('p', 'bookshelf') } },
    { path: '/elsewhere', component: { render: () => h('p', 'elsewhere') } },
  ] })
  const pinia = createPinia()
  const root = document.createElement('div')
  document.body.append(root)
  setSession(null)
  await router.push('/login')
  const app = createApp({ render: () => h(RouterView) }).use(router).use(pinia)
  app.mount(root)
  disposals.push(() => { app.unmount(); root.remove(); useUser(pinia).$dispose() })
  const assign = async (label: string, value: string) => {
    const input = root.querySelector<HTMLInputElement>('input[aria-label="' + label + '"]')!
    input.value = value
    input.dispatchEvent(new Event('input', { bubbles: true }))
    await nextTick()
  }
  const submit = () => root.querySelector('form')!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
  await assign('用户名', 'a')
  await assign('密码', 'fixture')
  submit()
  await assign('用户名', 'b')
  submit()
  expect(login).toHaveBeenCalledTimes(2)
  second.resolve(credentials('b'))
  await vi.waitFor(() => expect(router.currentRoute.value.path).toBe('/bookshelf'))
  await router.push('/elsewhere')
  if (outcome === 'success') first.resolve(credentials('a'))
  else first.reject(new Error('late failure'))
  await first.promise.catch(() => undefined)
  await nextTick()
  await new Promise(resolve => setTimeout(resolve, 0))
  expect(getSession()?.access_token).toBe('b')
  expect(useUser(pinia).user?.id).toBe('b')
  expect(router.currentRoute.value.path).toBe('/elsewhere')
})

it.each(['logout', 'reset'] as const)('CF-0371 invalidates a pending login on %s', async reset => {
  setSession(null)
  const store = useUser(createPinia())
  disposals.push(() => store.$dispose())
  const result = deferred<Model<'TokensResponse'>>()
  vi.spyOn(api, 'login').mockReturnValue(result.promise)
  const login = store.login('old', 'fixture')
  if (reset === 'logout') await store.logout()
  else setSession(null)
  result.resolve(credentials('old'))
  await login
  expect(getSession()).toBeNull()
  expect(store.signedIn).toBe(false)
})
