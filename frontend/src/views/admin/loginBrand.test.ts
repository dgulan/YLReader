import manifestText from '../../../public/manifest.webmanifest?raw'
import indexHTML from '../../../index.html?raw'
import { createApp, h } from 'vue'
import { createPinia } from 'pinia'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { expect, it } from 'vitest'
import LoginView from './LoginView.vue'

it('renders the exact YLReader brand using the existing login form and installation identity', async () => {
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/login', component: LoginView }] })
  await router.push('/login?credentialsChanged=1')
  const host = document.createElement('div')
  document.body.append(host)
  const app = createApp({ render: () => h(RouterView) })
  app.use(createPinia()).use(router).mount(host)
  try {
    expect(host.querySelector('.login-intro .eyebrow')?.textContent).toBe('YLReader · 私人书房')
    expect(host.querySelectorAll('form')).toHaveLength(1)
    expect(host.querySelector('[role=status]')?.textContent).toContain('用户名和密码已更新')
    expect(host.querySelector('input[autocomplete="current-password"]')).not.toBeNull()
    const manifest = JSON.parse(manifestText)
    expect(manifest).toMatchObject({ name: 'YLReader', short_name: 'YLReader', start_url: '/bookshelf', scope: '/', icons: [{ src: '/icon.svg' }] })
    expect(manifest.id).toBeUndefined()
    expect(indexHTML).toContain('<title>YLReader</title>')
  } finally { app.unmount(); host.remove() }
})
