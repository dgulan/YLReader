import 'fake-indexeddb/auto'
import { createApp, defineComponent, h, nextTick, type App, type VNode } from 'vue'
import { createPinia, disposePinia, type Pinia } from 'pinia'
import { createMemoryHistory, createRouter, onBeforeRouteLeave } from 'vue-router'
import { ElMessageBox } from 'element-plus'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError, getSession, setSession, type Model } from '@/api/client'
import { api } from '@/api/reader'
import AppShell from '@/App.vue'
import SourceEditorView from './SourceEditorView.vue'

vi.mock('element-plus', async () => {
  const { h } = await import('vue')
  const wrap = (tag: string) => (_: unknown, { attrs, slots }: { attrs: Record<string, unknown>; slots: { default?: () => VNode[] } }) =>
    h(tag, attrs, slots.default?.())
  return {
    ElAlert: (_: unknown, { attrs }: { attrs: Record<string, unknown> }) => h('div', { role: 'alert', ...attrs }, String(attrs.title ?? '')),
    ElButton: (_: unknown, { attrs, slots }: { attrs: Record<string, unknown>; slots: { default?: () => VNode[] } }) =>
      h('button', {
        type: attrs.nativeType === 'submit' ? 'submit' : 'button',
        disabled: Boolean(attrs.disabled || attrs.loading),
        ...attrs,
      }, slots.default?.()),
    ElInput: {
      props: ['modelValue', 'disabled', 'type'],
      emits: ['update:modelValue'],
      setup(props: { modelValue?: string; disabled?: boolean; type?: string }, { attrs, emit }: { attrs: Record<string, unknown>; emit: (e: 'update:modelValue', v: string) => void }) {
        return () => h(props.type === 'textarea' ? 'textarea' : 'input', {
          value: props.modelValue ?? '',
          disabled: Boolean(props.disabled),
          'aria-label': attrs['aria-label'],
          onInput: (event: Event) => emit('update:modelValue', (event.target as HTMLInputElement | HTMLTextAreaElement).value),
        })
      },
    },
    ElSwitch: {
      props: ['modelValue', 'disabled'],
      emits: ['update:modelValue'],
      setup(props: { modelValue?: boolean; disabled?: boolean }, { attrs, emit }: { attrs: Record<string, unknown>; emit: (e: 'update:modelValue', v: boolean) => void }) {
        return () => h('input', {
          type: 'checkbox',
          checked: Boolean(props.modelValue),
          disabled: Boolean(props.disabled),
          'aria-label': attrs['aria-label'],
          onChange: (event: Event) => emit('update:modelValue', (event.target as HTMLInputElement).checked),
        })
      },
    },
    ElForm: wrap('form'),
    ElFormItem: wrap('div'),
    ElSelect: wrap('select'),
    ElOption: wrap('option'),
    ElTableV2: wrap('div'),
    ElAutoResizer: wrap('div'),
    ElMessageBox: { confirm: vi.fn() },
  }
})

let app: App | undefined
let pinia: Pinia | undefined
let host: HTMLDivElement

function makeSession(userId: string, tokenSuffix: string): Model<'TokensResponse'> {
  return {
    access_token: `synthetic-access-${userId}-${tokenSuffix}`,
    refresh_token: `synthetic-refresh-${userId}-${tokenSuffix}`,
    token_type: 'Bearer',
    expires_in: 900,
    user: { id: userId, username: userId, display_name: `用户-${userId}`, role: 'user', token_version: 1, created_at: '' },
  }
}

function makeSource(id: string, secretMarker: string): Model<'Source'> {
  return {
    id,
    book_source_url: `https://${id}.fixture.invalid/source`,
    book_source_name: `合成书源-${id}`,
    book_source_group: '测试分组',
    book_source_type: 0,
    enabled: true,
    enabled_explore: true,
    weight: 1,
    version: 3,
    rules: { searchUrl: `https://${id}.fixture.invalid/search?k={{key}}`, marker: secretMarker },
    header: { 'X-Fixture-Token': secretMarker },
    created_at: '',
    updated_at: '',
  } as Model<'Source'>
}

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason: unknown) => void
  const promise = new Promise<T>((ok, fail) => { resolve = ok; reject = fail })
  return { promise, resolve, reject }
}

async function settle() {
  await Promise.resolve()
  await new Promise(resolve => setTimeout(resolve, 0))
  await nextTick()
}

const LoginStub = defineComponent({
  name: 'LoginStub',
  setup() {
    return () => h('section', { 'data-testid': 'login-view' }, '登录界面')
  },
})

async function mountAppAt(initialPath: string, extraRoutes: Array<{ path: string; name: string; component: ReturnType<typeof defineComponent> }> = []) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/login', name: 'login', component: LoginStub },
      { path: '/bookshelf', name: 'bookshelf', component: { render: () => h('div', { 'data-testid': 'bookshelf-view' }, '书架') } },
      { path: '/admin', name: 'admin', component: { render: () => h('div', { 'data-testid': 'admin-view' }, '书源列表') } },
      { path: '/admin/sources/:sourceId', name: 'source-editor', component: SourceEditorView },
      ...extraRoutes,
    ],
  })
  router.beforeEach(to => {
    if (to.name !== 'login' && !getSession()) return { name: 'login', query: { redirect: to.fullPath } }
    if (to.name === 'login' && getSession()) return '/bookshelf'
  })
  await router.push(initialPath)
  await router.isReady()
  pinia = createPinia()
  app = createApp(AppShell)
  app.use(pinia)
  app.use(router)
  app.mount(host)
  await nextTick()
  return { router }
}

beforeEach(() => {
  host = document.createElement('div')
  document.body.append(host)
  setSession(makeSession('owner-a', 's1'))
  vi.spyOn(api, 'settings').mockResolvedValue({})
  vi.stubGlobal('fetch', vi.fn(async (url: string) => {
    if (url.endsWith('/auth/logout')) return new Response(null, { status: 204 })
    return Promise.reject(new Error(`unexpected synthetic fetch: ${url}`))
  }))
  vi.mocked(ElMessageBox.confirm).mockReset()
})

afterEach(() => {
  app?.unmount()
  app = undefined
  if (pinia) {
    disposePinia(pinia)
    pinia = undefined
  }
  host.remove()
  setSession(null)
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('CF-0291 SourceEditorView leave guard and App unauthenticated unmount', () => {
  it('unmounts SourceEditorView and navigates to /login on logout despite dirty draft and cancel dialog, while preserving signed-in dirty guard and token refresh', async () => {
    const secret = 'SYNTHETIC_HEADER_PLACEHOLDER_01'
    vi.spyOn(api, 'source').mockResolvedValue(makeSource('src-1', secret))
    const confirmMock = vi.mocked(ElMessageBox.confirm).mockRejectedValue('cancel')

    const { router } = await mountAppAt('/admin/sources/src-1')
    const nameInput = () => host.querySelector<HTMLInputElement>('[aria-label="书源名称"]')
    const headerInput = () => host.querySelector<HTMLTextAreaElement>('[aria-label="请求头 JSON"]')
    await vi.waitFor(() => expect(headerInput()?.value).toContain(secret))

    // Edit draft so component is dirty
    nameInput()!.value = '已编辑草稿名称'
    nameInput()!.dispatchEvent(new Event('input', { bubbles: true }))
    await nextTick()

    // Normal same-user token refresh must keep the dirty draft intact and leave guard active
    setSession(makeSession('owner-a', 'refreshed'))
    await settle()
    expect(router.currentRoute.value.name).toBe('source-editor')
    expect(nameInput()?.value).toBe('已编辑草稿名称')

    // Signed-in navigation with dirty draft + cancel must still block leaving
    await router.push('/admin')
    expect(confirmMock).toHaveBeenCalledTimes(1)
    expect(router.currentRoute.value.name).toBe('source-editor')
    expect(nameInput()?.value).toBe('已编辑草稿名称')

    // Clicking Logout in App shell must bypass confirmLeave and deterministically land on /login
    const logoutBtn = [...host.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent?.trim() === '退出')
    expect(logoutBtn).not.toBeUndefined()
    logoutBtn!.click()

    await vi.waitFor(() => expect(router.currentRoute.value.name).toBe('login'))
    await settle()
    expect(getSession()).toBeNull()
    expect(host.querySelector('[data-testid="login-view"]')).not.toBeNull()
    expect(host.querySelector('[aria-label="请求头 JSON"]')).toBeNull()
    expect(host.innerHTML).not.toContain(secret)
    expect(confirmMock).toHaveBeenCalledTimes(1)
  })

  it('unmounts SourceEditorView on 401 during busy save and ignores late save result, while preserving signed-in busy blocking', async () => {
    const secret = 'SYNTHETIC_HEADER_PLACEHOLDER_02'
    const pendingSave = deferred<Model<'Source'>>()
    vi.spyOn(api, 'source').mockResolvedValue(makeSource('src-2', secret))
    vi.spyOn(api, 'updateSource').mockReturnValue(pendingSave.promise)
    const confirmMock = vi.mocked(ElMessageBox.confirm).mockRejectedValue('cancel')

    const { router } = await mountAppAt('/admin/sources/src-2')
    const nameInput = () => host.querySelector<HTMLInputElement>('[aria-label="书源名称"]')
    const headerInput = () => host.querySelector<HTMLTextAreaElement>('[aria-label="请求头 JSON"]')
    await vi.waitFor(() => expect(headerInput()?.value).toContain(secret))

    nameInput()!.value = '保存中草稿'
    nameInput()!.dispatchEvent(new Event('input', { bubbles: true }))
    await nextTick()

    // Trigger save -> busy becomes true
    host.querySelector('form')!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    await nextTick()

    // While signed in and busy, route leave must remain blocked
    await router.push('/admin')
    expect(router.currentRoute.value.name).toBe('source-editor')
    expect(confirmMock).not.toHaveBeenCalled()

    // Simulate 401 clearing session while save is still busy
    setSession(null)
    await vi.waitFor(() => expect(router.currentRoute.value.name).toBe('login'))
    await settle()
    expect(host.querySelector('[data-testid="login-view"]')).not.toBeNull()
    expect(host.querySelector('[aria-label="请求头 JSON"]')).toBeNull()
    expect(host.innerHTML).not.toContain(secret)

    // Late save settlement (even resolving or rejecting with 401) must never restore old view
    pendingSave.reject(new ApiError(401, 'unauthorized', null))
    await settle()
    expect(router.currentRoute.value.name).toBe('login')
    expect(host.querySelector('[data-testid="login-view"]')).not.toBeNull()
    expect(host.innerHTML).not.toContain(secret)
  })

  it('deterministically unmounts a protected view in App.vue and reaches /login even if a leave guard aborts the first replace', async () => {
    let blockedOnce = false
    const GuardedProtectedView = defineComponent({
      name: 'GuardedProtectedView',
      setup() {
        onBeforeRouteLeave(() => {
          if (!blockedOnce) {
            blockedOnce = true
            return false
          }
          return true
        })
        return () => h('section', { 'data-testid': 'protected-secret' }, 'SYNTHETIC_PROTECTED_RESIDUAL_03')
      },
    })

    const { router } = await mountAppAt('/protected-guard', [
      { path: '/protected-guard', name: 'protected-guard', component: GuardedProtectedView },
    ])
    expect(host.querySelector('[data-testid="protected-secret"]')).not.toBeNull()

    setSession(null)
    await vi.waitFor(() => expect(router.currentRoute.value.name).toBe('login'))
    await settle()
    expect(host.querySelector('[data-testid="login-view"]')).not.toBeNull()
    expect(host.querySelector('[data-testid="protected-secret"]')).toBeNull()
    expect(host.innerHTML).not.toContain('SYNTHETIC_PROTECTED_RESIDUAL_03')
  })
})
