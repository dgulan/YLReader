import { createApp, h, nextTick, type App, type VNode } from 'vue'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { ElMessageBox } from 'element-plus'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError, setSession, type Model } from '@/api/client'
import { api } from '@/api/reader'
import AdminView from './AdminView.vue'

vi.mock('element-plus', async () => {
  const { h } = await import('vue')
  const wrap = (tag: string) => (_: unknown, { attrs, slots }: { attrs: Record<string, unknown>; slots: { default?: () => VNode[] } }) =>
    h(tag, attrs, slots.default?.())
  return {
    ElAlert: (_: unknown, { attrs }: { attrs: Record<string, unknown> }) => h('div', { role: 'alert', 'data-alert-type': attrs.type, ...attrs }, String(attrs.title ?? '')),
    ElButton: (_: unknown, { attrs, slots }: { attrs: Record<string, unknown>; slots: { default?: () => VNode[] } }) =>
      h('button', {
        type: attrs.nativeType === 'submit' ? 'submit' : 'button',
        disabled: Boolean(attrs.disabled || attrs.loading),
        ...attrs,
      }, slots.default?.()),
    ElCheckbox: {
      props: ['modelValue', 'disabled'],
      emits: ['change'],
      setup(props: { modelValue?: boolean; disabled?: boolean }, { attrs, emit }: { attrs: Record<string, unknown>; emit: (e: 'change', v: boolean) => void }) {
        return () => h('input', {
          type: 'checkbox',
          checked: Boolean(props.modelValue),
          disabled: Boolean(props.disabled),
          'aria-label': attrs['aria-label'],
          onChange: (event: Event) => emit('change', (event.target as HTMLInputElement).checked),
        })
      },
    },
    ElSwitch: {
      props: ['modelValue', 'disabled', 'loading'],
      emits: ['change'],
      setup(props: { modelValue?: boolean; disabled?: boolean; loading?: boolean }, { attrs, emit }: { attrs: Record<string, unknown>; emit: (e: 'change', v: boolean) => void }) {
        return () => h('input', {
          type: 'checkbox',
          role: 'switch',
          checked: Boolean(props.modelValue),
          disabled: Boolean(props.disabled || props.loading),
          'aria-label': attrs['aria-label'],
          onChange: (event: Event) => emit('change', (event.target as HTMLInputElement).checked),
        })
      },
    },
    ElInput: {
      props: ['modelValue', 'disabled', 'type'],
      emits: ['update:modelValue', 'clear'],
      setup(props: { modelValue?: string; disabled?: boolean; type?: string }, { attrs, emit }: { attrs: Record<string, unknown>; emit: (e: 'update:modelValue' | 'clear', v?: string) => void }) {
        return () => h(props.type === 'textarea' ? 'textarea' : 'input', {
          value: props.modelValue ?? '',
          disabled: Boolean(props.disabled),
          'aria-label': attrs['aria-label'],
          onInput: (event: Event) => emit('update:modelValue', (event.target as HTMLInputElement | HTMLTextAreaElement).value),
        })
      },
    },
    ElPagination: {
      props: ['currentPage', 'disabled'],
      emits: ['update:currentPage', 'current-change'],
      setup(props: { currentPage: number; disabled?: boolean }, { emit }: { emit: (e: 'update:currentPage' | 'current-change', p: number) => void }) {
        return () => h('button', {
          id: 'sources-next-page',
          type: 'button',
          disabled: Boolean(props.disabled),
          onClick: () => {
            emit('update:currentPage', props.currentPage + 1)
            emit('current-change', props.currentPage + 1)
          },
        }, `page-${props.currentPage}`)
      },
    },
    ElForm: wrap('form'),
    ElFormItem: wrap('div'),
    ElSelect: wrap('select'),
    ElOption: wrap('option'),
    ElInputNumber: wrap('input'),
    ElMessageBox: { confirm: vi.fn() },
  }
})

let app: App | undefined
let host: HTMLDivElement

function login(id: string, suffix = '1') {
  setSession({
    access_token: `synthetic-a-${id}-${suffix}`,
    refresh_token: `synthetic-r-${id}-${suffix}`,
    token_type: 'Bearer',
    expires_in: 900,
    user: { id, username: id, role: 'user', token_version: 1, created_at: '' },
  })
}

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason: unknown) => void
  const promise = new Promise<T>((ok, fail) => { resolve = ok; reject = fail })
  return { promise, resolve, reject }
}

function makeSource(id: string, name: string): Model<'Source'> {
  return {
    id,
    book_source_url: `https://${id}.fixture.invalid`,
    book_source_name: name,
    book_source_group: '默认',
    book_source_type: 0,
    enabled: true,
    enabled_explore: true,
    weight: 1,
    version: 1,
    rules: {},
    header: {},
    created_at: '',
    updated_at: '',
  } as Model<'Source'>
}

const pageOf = (items: Model<'Source'>[], total = items.length, page = 1): Model<'SourcePage'> => ({
  items,
  total,
  page,
  page_size: 100,
})

const alerts = () => [...host.querySelectorAll<HTMLElement>('[role="alert"]')].map(el => el.textContent?.trim() ?? '')
const buttonByText = (text: string) =>
  [...host.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent?.trim() === text)

async function settle() {
  await Promise.resolve()
  await new Promise(resolve => setTimeout(resolve, 0))
  await nextTick()
}

async function mountAdmin() {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/admin', component: AdminView },
      { path: '/admin/sources/:sourceId', component: { render: () => h('div', 'editor') } },
    ],
  })
  await router.push('/admin')
  app = createApp({ render: () => h(RouterView) })
  app.use(router)
  app.mount(host)
  await nextTick()
}

beforeEach(() => {
  host = document.createElement('div')
  document.body.append(host)
  login('owner-a', 's1')
  vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unconfigured synthetic fetch'))))
  vi.mocked(ElMessageBox.confirm).mockResolvedValue('confirm' as Awaited<ReturnType<typeof ElMessageBox.confirm>>)
})

afterEach(() => {
  app?.unmount()
  app = undefined
  host.remove()
  setSession(null)
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('CF-0294 AdminView independent listError lifecycle', () => {
  it('clears the list error alert in DOM once refresh, filter, or pagination reload succeeds', async () => {
    const s1 = makeSource('s1', '健康书源甲')
    const s2 = makeSource('s2', '分页书源乙')
    const sourcesSpy = vi.spyOn(api, 'sources')
      // 1. initial load fails -> 2. refresh succeeds
      .mockRejectedValueOnce(new ApiError(502, 'source_request_failed', null))
      .mockResolvedValueOnce(pageOf([s1], 320, 1))
      // 3. filter fails -> 4. filter succeeds
      .mockRejectedValueOnce(new ApiError(500, 'internal_error', null))
      .mockResolvedValueOnce(pageOf([s1], 320, 1))
      // 5. pagination fails -> 6. pagination succeeds
      .mockRejectedValueOnce(new ApiError(500, 'internal_error', null))
      .mockResolvedValueOnce(pageOf([s2], 320, 3))

    await mountAdmin()
    await vi.waitFor(() => expect(alerts()).toContain('书源请求失败，请稍后重试'))

    // Refresh succeeds -> list populated and error alert disappears from DOM
    buttonByText('刷新')!.click()
    await vi.waitFor(() => expect(host.textContent).toContain('健康书源甲'))
    expect(alerts()).toEqual([])

    // Filter fails then succeeds
    const filterInput = host.querySelector<HTMLInputElement>('[aria-label="筛选书源"]')!
    filterInput.value = '健康'
    filterInput.dispatchEvent(new Event('input', { bubbles: true }))
    host.querySelector<HTMLFormElement>('form.source-filter')!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    await vi.waitFor(() => expect(alerts()).toContain('请求失败（internal_error）'))

    host.querySelector<HTMLFormElement>('form.source-filter')!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    await vi.waitFor(() => expect(alerts()).toEqual([]))

    // Pagination fails then succeeds
    host.querySelector<HTMLButtonElement>('#sources-next-page')!.click()
    await vi.waitFor(() => expect(alerts()).toContain('请求失败（internal_error）'))

    host.querySelector<HTMLButtonElement>('#sources-next-page')!.click()
    await vi.waitFor(() => expect(host.textContent).toContain('分页书源乙'))
    expect(alerts()).toEqual([])
    expect(sourcesSpy).toHaveBeenCalledTimes(6)
  })

  it('keeps listError isolated from import error and toggle manageError', async () => {
    const s1 = makeSource('s1', '独立错误测试源')
    vi.spyOn(api, 'sources')
      .mockResolvedValueOnce(pageOf([s1]))
      .mockRejectedValueOnce(new ApiError(502, 'source_request_failed', null))
      .mockResolvedValueOnce(pageOf([s1]))
      .mockResolvedValueOnce(pageOf([s1]))
    vi.spyOn(api, 'updateSource').mockRejectedValueOnce(new ApiError(500, 'toggle_failed', null))

    await mountAdmin()
    await vi.waitFor(() => expect(host.textContent).toContain('独立错误测试源'))

    // Trigger an import validation error via useSourceImport
    const importBox = host.querySelector<HTMLTextAreaElement>('[aria-label="书源 JSON"]')!
    importBox.value = '{bad json'
    importBox.dispatchEvent(new Event('input', { bubbles: true }))
    await nextTick()
    buttonByText('预检')!.click()
    await vi.waitFor(() => expect(alerts()).toContain('JSON 格式不正确，请检查文件内容'))

    // List load failure must display listError WITHOUT overwriting import error
    buttonByText('刷新')!.click()
    await vi.waitFor(() => expect(alerts()).toContain('书源请求失败，请稍后重试'))
    expect(alerts()).toContain('JSON 格式不正确，请检查文件内容')

    // Subsequent successful list load clears listError ONLY, keeping import error intact
    buttonByText('刷新')!.click()
    await vi.waitFor(() => expect(alerts()).not.toContain('书源请求失败，请稍后重试'))
    expect(alerts()).toContain('JSON 格式不正确，请检查文件内容')

    // Toggle failure sets manageError and triggers reload(); successful reload must NOT wipe manageError
    const toggle = host.querySelector<HTMLInputElement>('input[role="switch"][aria-label="启用 独立错误测试源"]')!
    toggle.checked = false
    toggle.dispatchEvent(new Event('change', { bubbles: true }))
    await vi.waitFor(() => expect(alerts()).toContain('请求失败（toggle_failed）'))
    expect(alerts()).toContain('JSON 格式不正确，请检查文件内容')
  })

  it('ignores stale late list failures/successes and clears listError on session switch or unmount', async () => {
    const staleLoad = deferred<Model<'SourcePage'>>()
    const freshLoad = deferred<Model<'SourcePage'>>()
    const unmountedLoad = deferred<Model<'SourcePage'>>()
    const sFresh = makeSource('s-fresh', '最新书源')
    const sUserB = makeSource('s-b', '账号B书源')

    vi.spyOn(api, 'sources')
      .mockRejectedValueOnce(new ApiError(502, 'source_request_failed', null))
      .mockReturnValueOnce(staleLoad.promise)
      .mockReturnValueOnce(freshLoad.promise)
      .mockRejectedValueOnce(new ApiError(500, 'current_list_err', null))
      .mockResolvedValueOnce(pageOf([sUserB]))
      .mockReturnValueOnce(unmountedLoad.promise)

    await mountAdmin()
    await vi.waitFor(() => expect(alerts()).toContain('书源请求失败，请稍后重试'))

    // Start stale refresh #1, then supersede with refresh #2
    buttonByText('刷新')!.click()
    await nextTick()
    buttonByText('刷新')!.click()
    await nextTick()

    freshLoad.resolve(pageOf([sFresh]))
    await vi.waitFor(() => expect(host.textContent).toContain('最新书源'))
    expect(alerts()).toEqual([])

    // Stale refresh #1 rejects late -> must NOT resurrect an error alert
    staleLoad.reject(new ApiError(500, 'stale_err', null))
    await settle()
    expect(alerts()).toEqual([])

    // Trigger a real list error, then switch session -> old listError clears and new session loads
    buttonByText('刷新')!.click()
    await vi.waitFor(() => expect(alerts()).toContain('请求失败（current_list_err）'))

    login('owner-b', 's2')
    await vi.waitFor(() => expect(host.textContent).toContain('账号B书源'))
    expect(alerts()).toEqual([])

    // Start one more load and unmount before it rejects -> no residual error or crash
    buttonByText('刷新')!.click()
    await nextTick()
    app?.unmount()
    app = undefined
    unmountedLoad.reject(new ApiError(500, 'after_unmount', null))
    await settle()
  })
})

it('puts the source list first and toggles import without recreating its draft input', async () => {
  vi.spyOn(api, 'sources').mockResolvedValue(pageOf([makeSource('mobile', '手机书源')]))
  await mountAdmin(); await settle()
  expect(host.querySelector('main > section h2')?.textContent).toContain('书源列表')
  const input = host.querySelector<HTMLTextAreaElement>('[aria-label="书源 JSON"]')!
  const box = host.querySelector<HTMLElement>('#source-import-body')!
  const toggle = host.querySelector<HTMLButtonElement>('[aria-controls="source-import-body"]')!
  expect(input).not.toBeNull(); expect(box.style.display).toBe('none'); expect(toggle.getAttribute('aria-expanded')).toBe('false')
  toggle.click(); await nextTick(); expect(box.style.display).not.toBe('none'); expect(toggle.getAttribute('aria-expanded')).toBe('true')
  input.value = '[{"bookSourceName":"合成"}]'; input.dispatchEvent(new Event('input', { bubbles: true })); await nextTick()
  toggle.click(); await nextTick(); expect(box.style.display).toBe('none')
  toggle.click(); await nextTick(); expect(host.querySelector('[aria-label="书源 JSON"]')).toBe(input); expect(input.value).toContain('合成')
})
it('automatically expands the import panel when a new import error arrives while collapsed', async () => {
  vi.spyOn(api, 'sources').mockResolvedValue(pageOf([])); await mountAdmin(); await settle()
  const box = host.querySelector<HTMLElement>('#source-import-body')!
  expect(box.style.display).toBe('none')
  const input = host.querySelector<HTMLTextAreaElement>('[aria-label="书源 JSON"]')!
  input.value = '{bad json'; input.dispatchEvent(new Event('input', { bubbles: true })); await nextTick()
  buttonByText('预检')!.click(); await vi.waitFor(() => expect(box.style.display).not.toBe('none'))
  expect(host.querySelector('[aria-controls="source-import-body"]')?.getAttribute('aria-expanded')).toBe('true')
})
