import { createApp, h, type App, type Component } from 'vue'
import { createPinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { afterEach, expect, it, vi } from 'vitest'
import { setSession } from '@/api/client'
import { useUser } from '@/stores/user'
import AccountsView from './AccountsView.vue'
import SessionsView from './SessionsView.vue'

let app: App | undefined, host: HTMLDivElement | undefined
afterEach(() => {
  app?.unmount(); host?.remove(); app = undefined; host = undefined
  setSession(null); vi.restoreAllMocks(); vi.unstubAllGlobals()
})

async function mountPage(view: Component, withRouter: boolean) {
  const actor = { id: 'fixture-user', username: 'reader', role: 'user' as const, created_at: '' }
  setSession({ user: actor, access_token: 'fixture-session' })
  vi.stubGlobal('fetch', vi.fn(async () => Response.json([])))
  const pinia = createPinia()
  useUser(pinia).user = actor
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { path: '/', component: view }, { path: '/settings', component: { render: () => h('div') } },
  ] })
  app = createApp(view).use(pinia)
  const warnings = vi.spyOn(console, 'warn')
  if (withRouter) { await router.push('/'); app.use(router) }
  host = document.createElement('div'); document.body.append(host); app.mount(host)
  const link = host.querySelector<HTMLAnchorElement>('a.back-link')
  expect(link?.textContent).toBe('← 阅读设置')
  expect(link?.getAttribute('href')).toBe('/settings')
  // Observe whether the component intercepted the click, then prevent DOM navigation in jsdom.
  function click(init: MouseEventInit = {}) {
    let intercepted: boolean | undefined
    link!.addEventListener('click', e => { intercepted = e.defaultPrevented; e.preventDefault() }, { once: true })
    link!.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, ...init }))
    return intercepted
  }
  return { click, router, warnings }
}
it.each([['accounts', AccountsView], ['sessions', SessionsView]] as const)('%s uses SPA navigation for a normal click, but preserves modified clicks', async (_, view) => {
  const { click, router, warnings } = await mountPage(view, true)
  for (const init of [{ ctrlKey: true }, { metaKey: true }, { shiftKey: true }, { altKey: true }, { button: 1 }]) {
    expect(click(init)).toBe(false)
    expect(router.currentRoute.value.path).toBe('/')
  }
  expect(click()).toBe(true)
  await vi.waitFor(() => expect(router.currentRoute.value.path).toBe('/settings'))
  expect(warnings).not.toHaveBeenCalled()
})
it.each([['accounts', AccountsView], ['sessions', SessionsView]] as const)('%s preserves native href and emits no warning without a router', async (_, view) => {
  const { click, warnings } = await mountPage(view, false)
  expect(click()).toBe(false)
  expect(warnings).not.toHaveBeenCalled()
})
