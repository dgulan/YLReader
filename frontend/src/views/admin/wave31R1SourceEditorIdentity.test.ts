import 'fake-indexeddb/auto'
import { createApp, nextTick, type App, type VNode } from 'vue'
import { createPinia, disposePinia, type Pinia } from 'pinia'
import router from '@/router'
import { ElMessageBox } from 'element-plus'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError, setSession, type Model } from '@/api/client'
import { api } from '@/api/reader'
import AppShell from '@/App.vue'

vi.mock('element-plus', async () => {
  const { h } = await import('vue')
  const wrap = (tag: string) => (_: unknown, { attrs, slots }: { attrs: Record<string, unknown>; slots: { default?: () => VNode[] } }) =>
    h(tag, attrs, slots.default?.())
  return {
    ElAlert: (_: unknown, { attrs }: { attrs: Record<string, unknown> }) => h('div', { role: 'alert', ...attrs }, String(attrs.title ?? '')),
    ElButton: (_: unknown, { attrs, slots }: { attrs: Record<string, unknown>; slots: { default?: () => VNode[] } }) =>
      h('button', {
        ...attrs,
        type: attrs.nativeType === 'submit' ? 'submit' : 'button',
        disabled: Boolean(attrs.disabled || attrs.loading),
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
    ElForm: (_: unknown, { attrs, slots }: { attrs: Record<string, unknown>; slots: { default?: () => VNode[] } }) =>
      h('form', { ...attrs, disabled: attrs.disabled ? '' : undefined }, slots.default?.()),
    ElFormItem: wrap('div'),
    ElSelect: {
      props: ['modelValue'], emits: ['update:modelValue'],
      setup(props: {modelValue?: string}, {attrs, slots, emit}: {attrs: Record<string, unknown>; slots: {default?: () => VNode[]}; emit: (e: 'update:modelValue', v: string) => void}) {
        return () => h('select',{...attrs,value:props.modelValue,onChange:(event:Event)=>emit('update:modelValue',(event.target as HTMLSelectElement).value)},slots.default?.())
      },
    },
    ElOption: wrap('option'),
    ElTableV2: wrap('div'),
    ElAutoResizer: (_: unknown, { slots }: { slots: { default?: (size: { height: number; width: number }) => VNode[] } }) =>
      h('div', slots.default?.({ height: 300, width: 800 })),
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

vi.mock('./AdminView.vue', () => ({ default: { render: () => '书源列表' } }))

async function mountAppAt(initialPath: string) {
  await router.push(initialPath)
  await router.isReady()
  pinia = createPinia()
  app = createApp(AppShell)
  app.use(pinia)
  app.use(router)
  app.mount(host)
  await nextTick()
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

afterEach(async () => {
  app?.unmount()
  app = undefined
  if (pinia) {
    disposePinia(pinia)
    pinia = undefined
  }
  await router.push('/admin')
  host.remove()
  setSession(null)
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

const sourcePath = '/admin/sources/src-1'
const freshPath = '/admin/sources/src-2'
const oldMarker = 'SYNTHETIC_OWNER_A_HEADER'
const newMarker = 'SYNTHETIC_NEW_OWNER_HEADER'
const field = (label: string) => host.querySelector<HTMLInputElement | HTMLTextAreaElement>(`[aria-label="${label}"]`)
const button = (label: string) => [...host.querySelectorAll('button')].find(el => el.textContent?.trim() === label)!
function fill(label: string, value: string) {
  const el = field(label)!
  el.value = value
  el.dispatchEvent(new Event('input', { bubbles: true }))
}
function submit() {
  host.querySelector('form')!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
}
function debugResult(marker: string): Model<'DebugResult'> {
  return { trace_id: 'fixture', total_elapsed_ms: 1, result_preview: marker, steps: [] }
}
const fillDebug = () => {
  fill('调试规则', 'SYNTHETIC_RULE_A')
  fill('输入样本', 'SYNTHETIC_INPUT_A')
  fill('调试 URL', 'https://old.fixture.invalid/debug')
}
const waitForOld = () => vi.waitFor(() => expect(field('请求头 JSON')?.value).toContain(oldMarker))
async function expectListWithoutOldState() {
  await settle()
  expect(host.textContent?.includes('合成书源-src-1')).toBe(false)
  expect(host.textContent?.includes('SYNTHETIC_DEBUG_A')).toBe(false)
  for (const [label, value] of [
    ['请求头 JSON', oldMarker], ['书源名称', 'SYNTHETIC_DRAFT_A'],
    ['调试规则', 'SYNTHETIC_RULE_A'], ['输入样本', 'SYNTHETIC_INPUT_A'],
    ['调试 URL', 'https://old.fixture.invalid/debug'],
  ]) {
    expect(field(label)?.value.includes(value)).not.toBe(true)
  }
  await vi.waitFor(() => expect(router.currentRoute.value.name).toBe('admin'))
}
async function openFresh() {
  await router.push(freshPath)
  await vi.waitFor(() => expect(field('请求头 JSON')?.value).toContain(newMarker))
  expect(field('书源名称')?.disabled).toBe(false)
  for (const label of ['调试规则', '输入样本', '调试 URL']) expect(field(label)?.value).toBe('')
}

describe('AUD-W31-01 mounted editor session boundaries', () => {
  it('isolates loaded drafts, headers, debug state and a late delete confirmation on direct account switch', async () => {
    const source = vi.spyOn(api, 'source').mockImplementation(async id => makeSource(id, id === 'src-1' ? oldMarker : newMarker))
    const save = vi.spyOn(api, 'updateSource').mockResolvedValue(makeSource('src-1', oldMarker))
    const remove = vi.spyOn(api, 'deleteSource').mockResolvedValue(undefined)
    const debug = vi.spyOn(api, 'debugSource').mockResolvedValue(debugResult('SYNTHETIC_DEBUG_A'))
    const confirm = deferred<Awaited<ReturnType<typeof ElMessageBox.confirm>>>()
    vi.mocked(ElMessageBox.confirm).mockReturnValueOnce(confirm.promise).mockRejectedValue('cancel')
    await mountAppAt(sourcePath)
    await waitForOld()
    fill('书源名称', 'SYNTHETIC_DRAFT_A')
    fillDebug()
    await nextTick()
    button('运行调试').click()
    await vi.waitFor(() => expect(host.textContent).toContain('SYNTHETIC_DEBUG_A'))
    button('删除书源').click()
    expect(ElMessageBox.confirm).toHaveBeenCalledTimes(1)

    setSession(makeSession('owner-b', 's1'))
    // Exercise the rendered editor before Vue has applied the session event to the DOM.
    submit()
    button('运行调试').click()
    button('删除书源').click()
    confirm.resolve('confirm' as Awaited<ReturnType<typeof ElMessageBox.confirm>>)
    await settle()
    expect.soft(save).not.toHaveBeenCalled()
    expect.soft(remove).not.toHaveBeenCalled()
    expect.soft(debug).toHaveBeenCalledTimes(1)
    await expectListWithoutOldState()
    expect(source.mock.calls).toEqual([['src-1']])
    await openFresh()
    expect(source.mock.calls).toEqual([['src-1'], ['src-2']])
  })

  it('clears busy state and ignores late save and debug results after a direct account switch', async () => {
    vi.spyOn(api, 'source').mockImplementation(async id => makeSource(id, id === 'src-1' ? oldMarker : newMarker))
    const oldSave = deferred<Model<'Source'>>()
    const oldDebug = deferred<Model<'DebugResult'>>()
    const save = vi.spyOn(api, 'updateSource').mockReturnValueOnce(oldSave.promise).mockResolvedValue(makeSource('src-2', newMarker))
    const debug = vi.spyOn(api, 'debugSource').mockReturnValue(oldDebug.promise)
    await mountAppAt(sourcePath)
    await waitForOld()
    fill('书源名称', 'SYNTHETIC_DRAFT_A')
    fillDebug()
    await nextTick()
    button('运行调试').click()
    submit()
    await nextTick()
    expect(save).toHaveBeenCalledTimes(1)
    expect(debug).toHaveBeenCalledTimes(1)
    expect(host.querySelector('form')?.hasAttribute('disabled')).toBe(true)
    await router.push('/admin')
    expect(router.currentRoute.value.name).toBe('source-editor')

    setSession(makeSession('owner-b', 's1'))
    await expectListWithoutOldState()
    await openFresh()
    oldSave.resolve(makeSource('src-1', oldMarker))
    oldDebug.resolve(debugResult('SYNTHETIC_DEBUG_A'))
    await settle()
    expect(field('请求头 JSON')?.value).toContain(newMarker)
    expect(host.textContent).not.toContain('SYNTHETIC_DEBUG_A')
    expect(host.textContent).not.toContain('书源已保存')
    expect(host.querySelector('form')?.hasAttribute('disabled')).toBe(false)
    submit()
    expect(save.mock.calls.map(([id]) => id)).toEqual(['src-1', 'src-2'])
  })

  it('drops the old in-flight load on direct switch without loading the previous route for the new owner', async () => {
    const pending = deferred<Model<'Source'>>()
    const source = vi.spyOn(api, 'source').mockReturnValueOnce(pending.promise)
      .mockImplementation(async id => makeSource(id, newMarker))
    await mountAppAt(sourcePath)
    expect(source.mock.calls).toEqual([['src-1']])
    setSession(makeSession('owner-b', 's1'))
    await expectListWithoutOldState()
    pending.resolve(makeSource('src-1', oldMarker))
    await settle()
    expect(source.mock.calls).toEqual([['src-1']])
    await openFresh()
  })

  it.each(['owner-a', 'owner-b'])('handles rapid logout and relogin as %s before any Vue render', async owner => {
    vi.spyOn(api, 'source').mockResolvedValue(makeSource('src-1', oldMarker))
    const save = vi.spyOn(api, 'updateSource').mockResolvedValue(makeSource('src-1', oldMarker))
    await mountAppAt(sourcePath)
    await waitForOld()
    fill('书源名称', 'SYNTHETIC_DRAFT_A')
    fillDebug()
    await nextTick()
    setSession(null)
    setSession(makeSession(owner, 'new-login'))
    submit()
    await expectListWithoutOldState()
    expect(save).not.toHaveBeenCalled()
  })

  it('keeps same-account refresh drafts and respects a canceled signed-in route leave', async () => {
    vi.spyOn(api, 'source').mockResolvedValue(makeSource('src-1', oldMarker))
    vi.mocked(ElMessageBox.confirm).mockRejectedValue('cancel')
    await mountAppAt(sourcePath)
    await waitForOld()
    fill('书源名称', 'SYNTHETIC_DRAFT_A')
    fillDebug()
    setSession(makeSession('owner-a', 's1'))
    await router.push('/admin')
    expect(router.currentRoute.value.name).toBe('source-editor')
    expect(ElMessageBox.confirm).toHaveBeenCalledTimes(1)
    expect(field('书源名称')?.value).toBe('SYNTHETIC_DRAFT_A')
    expect(field('请求头 JSON')?.value).toContain(oldMarker)
    expect(field('调试规则')?.value).toBe('SYNTHETIC_RULE_A')
  })
})

it('formats both draft objects without losing literals and refuses invalid drafts atomically', async () => {
  vi.spyOn(api,'source').mockResolvedValue(makeSource('src-1',oldMarker))
  await mountAppAt(sourcePath); await waitForOld()
  const compact = '{"content":{"content":"h1@text"},"unknown":9007199254740993,"literal":"a,b:{x}"}'
  fill('解析规则 JSON',compact); fill('请求头 JSON',''); await nextTick()
  button('格式化 JSON').click(); await nextTick()
  expect(field('解析规则 JSON')?.value).toContain('\n  "content": {')
  expect(field('解析规则 JSON')?.value).toContain('9007199254740993')
  expect(field('解析规则 JSON')?.value).toContain('"a,b:{x}"')
  expect(field('请求头 JSON')?.value).toBe('{}')
  expect(host.textContent).toContain('当前有未保存修改')
  fill('解析规则 JSON',compact); fill('请求头 JSON','{bad'); await nextTick()
  button('格式化 JSON').click(); await nextTick()
  expect(field('解析规则 JSON')?.value).toBe(compact)
  expect(field('请求头 JSON')?.value).toBe('{bad')
  expect(host.textContent).toContain('请求头 JSON格式无效')
  fill('解析规则 JSON','[]'); fill('请求头 JSON','{"X":"v"}'); await nextTick()
  button('格式化 JSON').click(); await nextTick()
  expect(field('解析规则 JSON')?.value).toBe('[]')
  expect(field('请求头 JSON')?.value).toBe('{"X":"v"}')
  expect(host.textContent).toContain('解析规则 JSON格式无效')
})
it('fills selected draft expressions while preserving manual rules when absent or invalid', async () => {
  vi.spyOn(api,'source').mockResolvedValue(makeSource('src-1',oldMarker))
  await mountAppAt(sourcePath); await waitForOld()
  fill('解析规则 JSON',JSON.stringify({content:{content:'article@text'},book_info:{name:'h1@text'},toc:{chapterName:'a@text'},search:{bookList:'li'}}))
  await nextTick(); button('填入当前规则').click(); await nextTick()
  expect(field('调试规则')?.value).toBe('article@text')
  const kind = host.querySelector<HTMLSelectElement>('select[aria-label="规则类型"]')!
  expect(kind.querySelector('option[value="book_info"]')?.getAttribute('label')).toBe('详情 (book_info)')
  kind.value='book_info'; kind.dispatchEvent(new Event('change',{bubbles:true})); await nextTick()
  button('填入当前规则').click(); await nextTick(); expect(field('调试规则')?.value).toBe('h1@text')
  kind.value='toc'; kind.dispatchEvent(new Event('change',{bubbles:true})); await nextTick()
  button('填入当前规则').click(); await nextTick(); expect(field('调试规则')?.value).toBe('a@text')
  kind.value='explore'; kind.dispatchEvent(new Event('change',{bubbles:true})); await nextTick()
  button('填入当前规则').click(); await nextTick(); expect(field('调试规则')?.value).toBe('a@text')
  expect(host.textContent).toContain('当前草稿没有对应主规则')
  fill('解析规则 JSON','{'); await nextTick(); button('填入当前规则').click(); await nextTick()
  expect(field('调试规则')?.value).toBe('a@text')
  expect(host.textContent).toContain('保留已输入的调试规则')
})

it('P1-3 preserves remotely disabled source when resolving conflict with a name-only draft',async()=>{
 const initial=makeSource('src-1',oldMarker)
 const source=vi.spyOn(api,'source').mockResolvedValue(initial)
 const update=vi.spyOn(api,'updateSource').mockRejectedValueOnce(new ApiError(409,'conflict',null)).mockResolvedValue({...initial,enabled:false,version:5,book_source_name:'本地新名称'})
 await mountAppAt(sourcePath);await waitForOld();fill('书源名称','本地新名称');await nextTick();submit()
 await vi.waitFor(()=>expect(host.textContent).toContain('同步最新版本号'))
 source.mockResolvedValue({...initial,enabled:false,version:4});button('同步最新版本号（保留草稿）').click()
 await vi.waitFor(()=>expect(host.textContent).toContain('v4'))
 expect((field('启用书源') as HTMLInputElement).checked).toBe(false)
 submit();await vi.waitFor(()=>expect(update).toHaveBeenCalledTimes(2))
 expect(update.mock.calls[1]![1]).toEqual({version:4,book_source_name:'本地新名称'})
})
it('P2-15 resets debugging inputs when switching source in the same session',async()=>{
 vi.spyOn(api,'source').mockImplementation(async id=>makeSource(id,id==='src-1'?oldMarker:newMarker))
 await mountAppAt(sourcePath);await waitForOld();fillDebug();await nextTick();await router.push(freshPath)
 await vi.waitFor(()=>expect(field('请求头 JSON')?.value).toContain(newMarker))
 for(const label of ['调试规则','输入样本','调试 URL'])expect(field(label)?.value).toBe('')
})
