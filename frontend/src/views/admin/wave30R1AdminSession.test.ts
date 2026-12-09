import { createApp, h, nextTick, type App, type VNode } from 'vue'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { ElMessageBox } from 'element-plus'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { setSession, type Model } from '@/api/client'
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
          onInput: (event: Event) => emit('update:modelValue', (event.target as HTMLInputElement).value),
        })
      },
    },
    ElPagination: wrap('div'),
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

function deferred<T = void>() {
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

const pageOf = (items: Model<'Source'>[]): Model<'SourcePage'> => ({
  items,
  total: items.length,
  page: 1,
  page_size: 100,
})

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
  return { router }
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

describe('AUD-W30-02 AdminView session boundary, stale list cleanup, and loading recovery', () => {
  it('clears stale source list and resets in-flight loading immediately on logout without accepting late responses', async () => {
    const staleLoad = deferred<Model<'SourcePage'>>()
    const sourcesSpy = vi.spyOn(api, 'sources')
      .mockResolvedValueOnce(pageOf([makeSource('a-1', '甲源一'), makeSource('a-2', '甲源二')]))
      .mockReturnValueOnce(staleLoad.promise)

    await mountAdmin()
    await vi.waitFor(() => expect(host.textContent).toContain('甲源一'))

    // Start in-flight refresh, then logout while request is pending
    buttonByText('刷新')!.click()
    await nextTick()
    expect(host.querySelector('ul.source-list')?.getAttribute('aria-busy')).toBe('true')

    setSession(null)
    await nextTick()

    // Old list MUST be cleared and loading MUST be reset to false immediately
    expect(host.querySelectorAll('.source-row')).toHaveLength(0)
    expect(host.textContent).not.toContain('甲源一')
    expect(host.querySelector('ul.source-list')?.getAttribute('aria-busy')).toBe('false')

    // Late response from old session MUST be ignored and loading MUST stay false
    staleLoad.resolve(pageOf([makeSource('a-late', '迟到旧源')]))
    await settle()
    expect(host.querySelectorAll('.source-row')).toHaveLength(0)
    expect(host.textContent).not.toContain('迟到旧源')
    expect(host.querySelector('ul.source-list')?.getAttribute('aria-busy')).toBe('false')
    expect(sourcesSpy).toHaveBeenCalledTimes(2)
  })

  it('isolates cross-account switch (owner-a -> owner-b), reloads owner-b list while old DELETE hangs, and never deletes owner-a IDs', async () => {
    const hungDeleteA = deferred<void>()
    const sourcesSpy = vi.spyOn(api, 'sources')
      .mockResolvedValueOnce(pageOf([makeSource('a-1', '账号甲源1'), makeSource('a-2', '账号甲源2')]))
      .mockResolvedValueOnce(pageOf([makeSource('b-1', '账号乙源1'), makeSource('b-2', '账号乙源2')]))
      .mockResolvedValueOnce(pageOf([makeSource('b-2', '账号乙源2')]))
    const deleteSpy = vi.spyOn(api, 'deleteSource')
      .mockReturnValueOnce(hungDeleteA.promise)
      .mockResolvedValueOnce(undefined)

    await mountAdmin()
    await vi.waitFor(() => expect(host.textContent).toContain('账号甲源1'))

    // owner-a selects and starts batch delete (a-1 hangs in flight)
    buttonByText('多选')!.click()
    await nextTick()
    buttonByText('全选本页')!.click()
    await nextTick()
    buttonByText('删除所选 (2)')!.click()
    await vi.waitFor(() => expect(deleteSpy).toHaveBeenCalledWith('a-1'))

    // Switch directly to owner-b while a-1 is STILL hung
    login('owner-b', 'b1')
    await vi.waitFor(() => expect(host.textContent).toContain('账号乙源1'))

    // Old owner-a rows are gone; loading & deleting are both recovered for owner-b
    expect(host.textContent).not.toContain('账号甲源1')
    expect(host.textContent).not.toContain('账号甲源2')
    expect(host.querySelector('ul.source-list')?.getAttribute('aria-busy')).toBe('false')
    expect(buttonByText('多选')?.disabled).toBe(false)

    // Old hung delete from owner-a resolves late -> MUST NOT send a-2 or pollute owner-b
    hungDeleteA.resolve()
    await settle()
    expect(deleteSpy.mock.calls).toEqual([['a-1']])
    expect(host.textContent).not.toContain('已删除 1 个书源')

    // owner-b operates on owner-b's own freshly loaded list -> deletes ONLY b-1
    buttonByText('多选')!.click()
    await nextTick()
    toggleCheckbox('选择 账号乙源1', true)
    await nextTick()
    buttonByText('删除所选 (1)')!.click()
    await vi.waitFor(() => expect(deleteSpy).toHaveBeenCalledTimes(2))
    expect(deleteSpy.mock.calls).toEqual([['a-1'], ['b-1']])
    await vi.waitFor(() => expect(host.textContent).toContain('已删除 1 个书源'))
    expect(sourcesSpy).toHaveBeenCalledTimes(3)
  })

  it('clears stale list and reloads cleanly on same-account new session without allowing stale IDs to be deleted', async () => {
    const staleLoad = deferred<Model<'SourcePage'>>()
    vi.spyOn(api, 'sources')
      .mockResolvedValueOnce(pageOf([makeSource('old-1', '旧会话源')]))
      .mockReturnValueOnce(staleLoad.promise)
      .mockResolvedValueOnce(pageOf([makeSource('new-1', '新会话源')]))
    const deleteSpy = vi.spyOn(api, 'deleteSource').mockResolvedValue(undefined)

    await mountAdmin()
    await vi.waitFor(() => expect(host.textContent).toContain('旧会话源'))

    buttonByText('刷新')!.click()
    await nextTick()
    // Same account re-login (new session identity) while refresh is pending
    login('owner-a', 's2')
    await vi.waitFor(() => expect(host.textContent).toContain('新会话源'))
    expect(host.textContent).not.toContain('旧会话源')
    expect(host.querySelector('ul.source-list')?.getAttribute('aria-busy')).toBe('false')

    // Late old-session load resolves -> ignored
    staleLoad.resolve(pageOf([makeSource('old-late', '迟到旧会话源')]))
    await settle()
    expect(host.textContent).toContain('新会话源')
    expect(host.textContent).not.toContain('迟到旧会话源')

    // Confirm cancel on fresh session list -> zero DELETEs
    vi.mocked(ElMessageBox.confirm).mockRejectedValueOnce('cancel')
    buttonByText('多选')!.click()
    await nextTick()
    toggleCheckbox('选择 新会话源', true)
    await nextTick()
    buttonByText('删除所选 (1)')!.click()
    await settle()
    expect(deleteSpy).not.toHaveBeenCalled()
  })
})
