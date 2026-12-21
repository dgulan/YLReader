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
    ElAlert: (_: unknown, { attrs }: { attrs: Record<string, unknown> }) => h('div', { role: 'alert', ...attrs }, String(attrs.title ?? '')),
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
      props: ['modelValue', 'disabled'],
      emits: ['update:modelValue', 'clear'],
      setup(props: { modelValue?: string; disabled?: boolean }, { attrs, emit }: { attrs: Record<string, unknown>; emit: (e: 'update:modelValue' | 'clear', v?: string) => void }) {
        return () => h('input', {
          value: props.modelValue ?? '',
          disabled: Boolean(props.disabled),
          'aria-label': attrs['aria-label'],
          placeholder: attrs.placeholder,
          onInput: (event: Event) => emit('update:modelValue', (event.target as HTMLInputElement).value),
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
    access_token: `synthetic-access-${id}-${suffix}`,
    refresh_token: `synthetic-refresh-${id}-${suffix}`,
    token_type: 'Bearer',
    expires_in: 900,
    user: { id, username: id, role: 'user', token_version: 1, created_at: '' },
  })
}

function deferred<T = void>() {
  let resolve!: (value: T) => void
  let reject!: (reason: unknown) => void
  const promise = new Promise<T>((ok, fail) => { resolve = ok; reject = fail })
  return { promise, resolve, reject }
}

function makeSource(id: string, overrides: Partial<Model<'Source'>> = {}): Model<'Source'> {
  return {
    id,
    book_source_url: `https://${id}.fixture.invalid/source`,
    book_source_name: `书源 ${id}`,
    book_source_group: '常用分组',
    book_source_type: 0,
    enabled: true,
    enabled_explore: true,
    weight: 10,
    version: 1,
    rules: {},
    header: {},
    created_at: '',
    updated_at: '',
    ...overrides,
  } as Model<'Source'>
}

const sampleSources = (): Model<'Source'>[] => [
  makeSource('src-a', { book_source_name: '超长书源名称甲一二三四五六七八九十', book_source_group: '精选文学', enabled: true }),
  makeSource('src-b', { book_source_name: '书源乙', book_source_group: '备用节点', enabled: false }),
  makeSource('src-c', { book_source_name: '书源丙', book_source_group: '默认', enabled: true }),
  makeSource('src-local', { book_source_name: '本地虚拟源', book_source_type: 3, enabled: true }),
]

async function mountAdmin(items = sampleSources(), total = items.length) {
  const sourcesSpy = vi.spyOn(api, 'sources').mockResolvedValue({
    items,
    total,
    page: 1,
    page_size: 100,
  })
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
  await vi.waitFor(() => expect(host.querySelectorAll('.source-row')).toHaveLength(items.length))
  return { router, sourcesSpy }
}

const buttonByText = (text: string) =>
  [...host.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent?.trim() === text || b.textContent?.includes(text))

function toggleCheckbox(label: string, checked: boolean) {
  const box = host.querySelector<HTMLInputElement>(`input[type="checkbox"][aria-label="${label}"]`)
  expect(box).not.toBeNull()
  box!.checked = checked
  box!.dispatchEvent(new Event('change', { bubbles: true }))
}

async function settle() {
  await Promise.resolve()
  await new Promise(resolve => setTimeout(resolve, 0))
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

describe('YL-CF-0293 AdminView batch source delete guards', () => {
  it('stops serial batch delete after unmount without sending remaining DELETEs', async () => {
    const first = deferred<void>()
    const del = vi.spyOn(api, 'deleteSource').mockReturnValueOnce(first.promise).mockResolvedValue(undefined)
    const { sourcesSpy } = await mountAdmin()

    buttonByText('多选')!.click()
    await nextTick()
    buttonByText('全选本页')!.click()
    await nextTick()
    buttonByText('删除所选 (3)')!.click()
    await vi.waitFor(() => expect(del).toHaveBeenCalledTimes(1))
    expect(del).toHaveBeenCalledWith('src-a')

    const loadsBeforeUnmount = sourcesSpy.mock.calls.length
    app!.unmount()
    app = undefined
    first.resolve()
    await settle()

    expect(del.mock.calls).toEqual([['src-a']])
    expect(sourcesSpy).toHaveBeenCalledTimes(loadsBeforeUnmount)
  })

  it('stops serial batch delete immediately on 401 unauthorized without continuing to remaining items', async () => {
    const del = vi.spyOn(api, 'deleteSource')
      .mockRejectedValueOnce(new ApiError(401, 'unauthorized', null))
      .mockResolvedValue(undefined)
    await mountAdmin()

    buttonByText('多选')!.click()
    await nextTick()
    buttonByText('全选本页')!.click()
    await nextTick()
    buttonByText('删除所选 (3)')!.click()
    await settle()

    expect(del.mock.calls).toEqual([['src-a']])
    expect(host.textContent).not.toContain('已删除 2 个书源')
    expect(host.querySelector('[role="alert"]')?.textContent ?? '').toContain('登录已失效')
  })

  it('stops serial batch delete on logout and on same-account rapid re-login via session generation', async () => {
    const first = deferred<void>()
    const del = vi.spyOn(api, 'deleteSource').mockReturnValueOnce(first.promise).mockResolvedValue(undefined)
    await mountAdmin()

    buttonByText('多选')!.click()
    await nextTick()
    buttonByText('全选本页')!.click()
    await nextTick()
    buttonByText('删除所选 (3)')!.click()
    await vi.waitFor(() => expect(del).toHaveBeenCalledTimes(1))

    // Logout followed by rapid re-login as the EXACT same user.id (new session generation).
    setSession(null)
    login('owner-a', 's2')
    first.resolve()
    await settle()

    expect(del.mock.calls).toEqual([['src-a']])
    expect(host.textContent).not.toContain('已删除 1 个书源')
  })

  it('stops batch delete on direct same-account session replacement and on account switch, while keeping valid delete/cancel/partial-failure/retry working', async () => {
    const first = deferred<void>()
    const del = vi.spyOn(api, 'deleteSource').mockReturnValueOnce(first.promise).mockResolvedValue(undefined)
    const { sourcesSpy } = await mountAdmin()

    buttonByText('多选')!.click()
    await nextTick()
    buttonByText('全选本页')!.click()
    await nextTick()
    buttonByText('删除所选 (3)')!.click()
    await vi.waitFor(() => expect(del).toHaveBeenCalledTimes(1))

    // Direct session replacement with same user.id (no intermediate null) clears old list & reloads fresh session list
    login('owner-a', 's3')
    first.resolve()
    await settle()
    expect(del.mock.calls).toEqual([['src-a']])
    await vi.waitFor(() => expect(host.querySelectorAll('.source-row')).toHaveLength(4))

    // Genuine cross-account switch (owner-a -> owner-b) also halts in-flight delete and loads owner-b list
    const second = deferred<void>()
    del.mockReturnValueOnce(second.promise)
    buttonByText('多选')!.click()
    await nextTick()
    buttonByText('全选本页')!.click()
    await nextTick()
    buttonByText('删除所选 (3)')!.click()
    await vi.waitFor(() => expect(del).toHaveBeenCalledTimes(2))
    login('owner-b', 'b1')
    second.resolve()
    await settle()
    expect(del).toHaveBeenCalledTimes(2)
    await vi.waitFor(() => expect(host.querySelectorAll('.source-row')).toHaveLength(4))

    // Cancel confirm on freshly loaded valid session list -> zero additional DELETE calls
    vi.mocked(ElMessageBox.confirm).mockRejectedValueOnce('cancel')
    buttonByText('多选')!.click()
    await nextTick()
    toggleCheckbox('选择 书源乙', true)
    await nextTick()
    buttonByText('删除所选 (1)')!.click()
    await settle()
    expect(del).toHaveBeenCalledTimes(2)

    // Partial failure in a valid session: A succeeds, B fails (500), C succeeds -> B stays selected for retry
    del.mockReset()
    del
      .mockResolvedValueOnce(undefined)
      .mockRejectedValueOnce(new ApiError(500, 'internal_error', null))
      .mockResolvedValueOnce(undefined)
      .mockResolvedValueOnce(undefined)
    sourcesSpy.mockResolvedValueOnce({
      items: [sampleSources()[1]!, sampleSources()[3]!],
      total: 2,
      page: 1,
      page_size: 100,
    }).mockResolvedValueOnce({
      items: [sampleSources()[3]!],
      total: 1,
      page: 1,
      page_size: 100,
    })

    buttonByText('全选本页')!.click()
    await nextTick()
    buttonByText('删除所选 (3)')!.click()
    await vi.waitFor(() => expect(del).toHaveBeenCalledTimes(3))
    await vi.waitFor(() => expect(host.textContent).toContain('已删除 2 个书源'))
    expect(host.textContent).toContain('1 个书源删除失败')
    expect(buttonByText('删除所选 (1)')).toBeDefined()

    // Retry failed item B
    buttonByText('删除所选 (1)')!.click()
    await vi.waitFor(() => expect(del).toHaveBeenCalledTimes(4))
    expect(del.mock.calls[3]).toEqual(['src-b'])
  })
})

describe('UX-REQ03-02 mobile source list layout semantics and safe selection flow', () => {
  it('displays enabled/disabled/builtin status, current-page selection scope/count, cancel control, and clears selection on refresh/filter/page', async () => {
    const items = sampleSources()
    await mountAdmin(items, 150)

    const rows = [...host.querySelectorAll('.source-row')]
    expect(rows[0]!.textContent).toContain('超长书源名称甲一二三四五六七八九十')
    expect(rows[0]!.textContent).toContain('已启用')
    expect(rows[0]!.querySelector('.source-name')?.getAttribute('title')).toContain('超长书源名称甲一二三四五六七八九十')
    expect(rows[1]!.textContent).toContain('已禁用')
    expect(rows[3]!.textContent).toContain('内置只读')

    // Enter selection mode
    buttonByText('多选')!.click()
    await nextTick()
    expect(host.querySelector('.selection-summary')?.textContent).toContain('已选 0 / 本页可选 3 个')
    expect(host.querySelector('.selection-summary')?.textContent).toContain('仅当前页')
    expect(buttonByText('删除所选 (0)')?.disabled).toBe(true)

    // Built-in virtual source cannot be selected
    const virtualBox = host.querySelector<HTMLInputElement>('input[type="checkbox"][aria-label="选择 本地虚拟源"]')
    expect(virtualBox?.disabled).toBe(true)

    // Select one, then cancel selection mode via explicit 取消选择 button
    toggleCheckbox('选择 书源乙', true)
    await nextTick()
    expect(host.querySelector('.selection-summary')?.textContent).toContain('已选 1 / 本页可选 3 个')
    expect(buttonByText('删除所选 (1)')?.disabled).toBe(false)
    buttonByText('取消选择')!.click()
    await nextTick()
    expect(host.querySelector('.selection-summary')).toBeNull()

    // Re-enter selection mode, select item, verify manual refresh clears selection safely
    buttonByText('多选')!.click()
    await nextTick()
    toggleCheckbox('选择 书源丙', true)
    await nextTick()
    expect(buttonByText('删除所选 (1)')?.disabled).toBe(false)
    buttonByText('刷新')!.click()
    await settle()
    expect(buttonByText('删除所选 (0)')?.disabled).toBe(true)

    // Select item, verify filter change clears selection
    toggleCheckbox('选择 书源丙', true)
    await nextTick()
    const filterInput = host.querySelector<HTMLInputElement>('input[aria-label="筛选书源"]')!
    filterInput.value = '书源丙'
    filterInput.dispatchEvent(new Event('input', { bubbles: true }))
    host.querySelector('form.source-filter')!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    await settle()
    expect(buttonByText('删除所选 (0)')?.disabled).toBe(true)

    // Select item, verify pagination clears selection
    toggleCheckbox('选择 书源丙', true)
    await nextTick()
    host.querySelector<HTMLButtonElement>('#sources-next-page')!.click()
    await settle()
    expect(buttonByText('删除所选 (0)')?.disabled).toBe(true)
  })
})
