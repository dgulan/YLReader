import { createApp, h, nextTick, ref, type App, type VNode } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError, errorText, setSession } from '@/api/client'
import { api } from '@/api/reader'
import SourceSwitcher from '@/views/reader/SourceSwitcher.vue'

vi.mock('@/components/VirtualList.vue', () => ({
  default: {
    props: ['items'],
    setup(props: { items: unknown[] }, { slots }: { slots: { default?: (props: { item: unknown, index: number }) => VNode[] } }) {
      return () => h('div', props.items.map((item, index) => slots.default?.({ item, index }) ?? []).flat())
    },
  },
}))

const group = {
  source_id: 'source-1', source_name: '合成备用源', source_host: 'fixture.invalid', elapsed_ms: 0,
  items: [{
    source_id: 'source-1', book_url: 'https://fixture.invalid/read', toc_url: 'https://fixture.invalid/toc',
    name: '合成书名', author: null, latest_chapter: '第10章',
  }],
}
const failure = { source_id: 'source-2', code: 'fixture_error', message: '合成失败' }
const result = { keyword: '合成书名', groups: [group], failures: [failure], total: 1 }
const empty = { keyword: '合成书名', groups: [], total: 0 }
const groupEvent = { type: 'group', group }
const sendDone = (data: unknown) => ({ type: 'done', result: data })
const marker = 'SYNTHETIC_UNTRUSTED_PAYLOAD'
let mounted: App | undefined
let host: HTMLDivElement | undefined
let restoreDialog: (() => void) | undefined

function stream(status = 202) {
  let controller!: ReadableStreamDefaultController<Uint8Array>
  const cancel = vi.fn()
  const body = new ReadableStream<Uint8Array>({ start: c => { controller = c }, cancel })
  const response = new Response(body, { status, headers: { 'Content-Type': 'application/x-ndjson' } })
  vi.stubGlobal('fetch', vi.fn(async () => response))
  return {
    body, cancel,
    send(...events: unknown[]) {
      controller.enqueue(new TextEncoder().encode(events.map(event => JSON.stringify(event) + '\n').join('')))
    },
  }
}

beforeEach(()=>setSession({access_token:'fixture-device',user:{id:'fixture-owner',username:'fixture-owner',role:'user',created_at:''}}))
afterEach(() => {
  mounted?.unmount()
  mounted = undefined
  restoreDialog?.()
  restoreDialog = undefined
  host?.remove()
  host = undefined
  setSession(null)
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

describe('AUD-W31-02 search event integrity', () => {
  const invalidFrames = [
    ['null group item', { type: 'group', group: { ...group, items: [null] } }],
    ['invalid book name', { type: 'group', group: { ...group, items: [{ ...group.items[0], name: { marker } }] } }],
    ['invalid optional author used by SourceSwitcher', { type: 'group', group: { ...group, items: [{ ...group.items[0], author: { marker } }] } }],
    ['null done group', sendDone({ ...result, groups: [null] })],
    ['invalid book URL in done', sendDone({ ...result, groups: [{ ...group, items: [{ ...group.items[0], book_url: { marker } }] }] })],
    ['invalid done failure member', sendDone({ ...empty, failures: [{ ...failure, message: { marker } }] })],
    ['fractional done total', sendDone({ ...result, total: 1.5 })],
    ['inconsistent done total', sendDone({ ...result, total: 0 })],
    ['negative probe', { type: 'probe', searched: -1 }],
    ['fractional probe', { type: 'probe', searched: 1.5 }],
  ] as const

  it.each(invalidFrames)('rejects %s before callbacks or successful completion', async (_label, invalid) => {
    const { body, cancel, send } = stream()
    const onGroup = vi.fn(), onProbe = vi.fn()
    const outcome = api.search(result.keyword, undefined, onGroup, onProbe).catch((error: unknown) => error)
    send(groupEvent)
    await vi.waitFor(() => expect(onGroup.mock.calls).toEqual([[group]]))
    send(invalid, sendDone(result))

    const error = await outcome
    expect(error).toBeInstanceOf(ApiError)
    expect(error).toMatchObject({ status: 202, code: 'invalid_stream_event', data: null })
    expect(errorText(error)).not.toContain(marker)
    expect(String(error)).not.toContain(marker)
    expect(onGroup.mock.calls).toEqual([[group]])
    expect(onProbe).not.toHaveBeenCalled()
    expect(cancel).toHaveBeenCalledOnce()
    expect(body.locked).toBe(false)
  })

  it('delivers valid consumer fields, a zero probe, a compatibility done without failures and an authoritative empty result', async () => {
    const { cancel, body, send } = stream()
    const onGroup = vi.fn(), onProbe = vi.fn()
    const outcome = api.search(result.keyword, undefined, onGroup, onProbe)
    send(groupEvent, { type: 'probe', searched: 0 }, sendDone(empty))
    await expect(outcome).resolves.toEqual(empty)
    expect(onGroup.mock.calls).toEqual([[group]])
    expect(onProbe.mock.calls).toEqual([[0]])
    expect(cancel).toHaveBeenCalledOnce()
    expect(body.locked).toBe(false)
  })

  it('retains valid JSON fallback responses and rejects malformed successful fallback results', async () => {
    const fetcher = vi.fn()
      .mockResolvedValueOnce(new Response(JSON.stringify(result), { headers: { 'Content-Type': 'application/json' } }))
      .mockResolvedValueOnce(new Response(JSON.stringify(empty), { headers: { 'Content-Type': 'application/json' } }))
      .mockResolvedValueOnce(new Response(JSON.stringify({ ...result, groups: [null] }), { headers: { 'Content-Type': 'application/json' } }))
    vi.stubGlobal('fetch', fetcher)
    const onGroup = vi.fn()
    await expect(api.search(result.keyword, undefined, onGroup)).resolves.toEqual(result)
    await expect(api.search(result.keyword, undefined, onGroup)).resolves.toEqual(empty)
    await expect(api.search(result.keyword, undefined, onGroup)).rejects.toMatchObject({ status: 200, code: 'invalid_stream_event', data: null })
    expect(onGroup).not.toHaveBeenCalled()
  })

  it('cancels from the group callback and does not interpret queued done as success', async () => {
    const { cancel, body, send } = stream()
    const abort = new AbortController()
    const onGroup = vi.fn(() => abort.abort())
    const outcome = api.search(result.keyword, abort.signal, onGroup)
    send(groupEvent, sendDone(result))
    await expect(outcome).rejects.toMatchObject({ name: 'AbortError' })
    expect(onGroup.mock.calls).toHaveLength(1)
    expect(cancel).toHaveBeenCalledOnce()
    expect(body.locked).toBe(false)
  })

  it('keeps SourceSwitcher partial rows and shows an error when a done failure member is invalid', async () => {
    setSession({
      access_token: 'fixture-access', refresh_token: 'fixture-refresh', token_type: 'Bearer', expires_in: 900,
      user: { id: 'fixture-owner', username: 'fixture-owner', role: 'user', display_name: '', created_at: '', token_version: 1 },
    })
    vi.spyOn(api, 'mappings').mockResolvedValue([])
    vi.spyOn(api, 'progress').mockResolvedValue({ version: 1 } as Awaited<ReturnType<typeof api.progress>>)
    const { body, send } = stream()
    const dialog = HTMLDialogElement.prototype
    const modal = Object.getOwnPropertyDescriptor(dialog, 'showModal')
    const close = Object.getOwnPropertyDescriptor(dialog, 'close')
    Object.defineProperty(dialog, 'showModal', { configurable: true, value(this: HTMLDialogElement) { this.open = true } })
    Object.defineProperty(dialog, 'close', { configurable: true, value(this: HTMLDialogElement) { this.open = false } })
    restoreDialog = () => {
      if (modal) Object.defineProperty(dialog, 'showModal', modal); else Reflect.deleteProperty(dialog, 'showModal')
      if (close) Object.defineProperty(dialog, 'close', close); else Reflect.deleteProperty(dialog, 'close')
    }
    const view = ref<{ open: () => Promise<void> }>()
    const element = document.createElement('div')
    host = element
    document.body.append(element)
    mounted = createApp({ render: () => h(SourceSwitcher, { ref: view, bookId: 'fixture-book', bookName: result.keyword }) })
    mounted.mount(element)
    await view.value!.open()
    await nextTick()
    const refresh = [...element.querySelectorAll('button')].find(btn => btn.textContent?.trim() === '刷新书源')
    expect(refresh).toBeDefined()
    refresh!.click()
    send(groupEvent, { type: 'probe', searched: 1 })
    await vi.waitFor(() => expect(element.textContent).toContain('合成备用源'))
    send(sendDone({ ...empty, failures: [null] }))
    await vi.waitFor(() => expect(body.locked).toBe(false))
    await nextTick()
    expect(element.textContent).toContain('合成备用源')
    expect(element.querySelector('.scan-complete')).toBeNull()
    expect(element.textContent).not.toContain('1 个书源搜索失败')
  })
})
