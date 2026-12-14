import 'fake-indexeddb/auto'
import { createApp, h, type App } from 'vue'
import { createPinia } from 'pinia'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { setSession, type Model } from '@/api/client'
import { api } from '@/api/reader'
import { db } from '@/db/chapters'
import { useReaderConfig } from '@/stores/readerConfig'
import SettingsView from './SettingsView.vue'

let app: App | undefined
let host: HTMLDivElement | undefined
const profile = { id: 'fixture-settings', username: 'reader', role: 'user', token_version: 1, created_at: '', updated_at: '' } as Model<'User'>

async function updateFont(failLocal: boolean, failCloud: boolean) {
  await db.open()
  await db.preferences.clear()
  setSession({ access_token: 'fixture-a', refresh_token: 'fixture-r', token_type: 'Bearer', expires_in: 600, user: profile })
  vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unexpected fetch'))))
  vi.spyOn(api, 'me').mockResolvedValue(profile)
  vi.spyOn(api, 'settings').mockResolvedValue({ 'reader.theme': 'day' })
  const remote = vi.spyOn(api, 'patchSettings')
  if (failCloud) remote.mockRejectedValue(new TypeError('offline'))
  else remote.mockResolvedValue({ 'reader.theme': 'day', 'reader.font_size': 26 })
  const pinia = createPinia()
  const store = useReaderConfig(pinia)
  await store.initialize(profile.id)
  if (failLocal) vi.spyOn(db.preferences, 'put').mockRejectedValue(new Error('simulated local quota'))
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { path: '/', component: SettingsView }, { path: '/settings/replace-rules', component: { render: () => h('div') } },
  ] })
  await router.push('/')
  host = document.createElement('div')
  document.body.append(host)
  app = createApp({ render: () => h(RouterView) })
  app.use(pinia).use(router).mount(host)
  store.setFont(26)
  await store.sync()
  await vi.waitFor(() => expect(host?.querySelector('[aria-label="阅读外观预览"] p[style]')).toBeTruthy())
  return { status: [...host.querySelectorAll('[role="status"]')].map(el => el.textContent).join(' '),
    current: store.fontSize, dirty: store.dirty, local: await db.preferences.get(profile.id) }
}
afterEach(() => {
  app?.unmount(); host?.remove(); app = undefined; host = undefined
  setSession(null); vi.unstubAllGlobals(); vi.restoreAllMocks()
})
describe('TestOPT16SettingsPersistenceStatus', () => {
  it('does_not_claim_local_save_when_both_paths_fail', async () => {
    const result = await updateFont(true, true)
    expect(result.status, 'OPT16_SETTINGS_PERSISTENCE: local save not confirmed').toContain('本机也未确认保存')
    expect(result.status).not.toContain('已保存在本机')
    expect(result.current).toBe(26)
    expect(result.dirty).toBe(true)
    expect(result.local?.values.fontSize).toBe(20)
  })
  it('shows_cloud_confirmation_when_only_local_cache_fails', async () => {
    const result = await updateFont(true, false)
    expect(result.status, 'OPT16_SETTINGS_PERSISTENCE: cloud save was confirmed').toContain('云端已同步，本机缓存不可用')
    expect(result.current).toBe(26)
    expect(result.dirty).toBe(false)
  })
  it('keeps_verified_offline_save_as_a_control', async () => {
    const result = await updateFont(false, true)
    expect(result.status).toContain('设置已保存在本机，等待同步')
    expect(result.local?.values.fontSize).toBe(26)
    expect(result.dirty).toBe(true)
  })
})
