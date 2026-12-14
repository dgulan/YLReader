import { createApp, h, nextTick, type App, type VNode } from 'vue'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { api } from '@/api/reader'
import { setSession, type Model } from '@/api/client'
import BookshelfView from './BookshelfView.vue'

vi.mock('element-plus', async () => {
  const { h } = await import('vue')
  const names = ['ElButton','ElAlert','ElEmpty','ElPagination','ElTabs','ElTabPane','ElSkeleton','ElForm','ElFormItem','ElSelect','ElOption','ElTag','ElInput']
  return { ...Object.fromEntries(names.map(name => [name,
    (_: unknown, { attrs, slots }: { attrs: Record<string, unknown>; slots: { default?: () => VNode[] } }) => h('div', attrs, slots.default?.()),
  ])), ElDialog: () => null, ElMessageBox: { confirm: vi.fn() } }
})
let app: App | undefined
let host: HTMLDivElement
const empty: Model<'BookPage'> = { items: [], total: 0, page: 1, page_size: 20 }
const count = () => host.querySelector('.count')?.textContent
const emptyState = () => host.querySelector('[description="书架还很安静。导入一本书，或去找书吧。"]')
async function open() {
  setSession({ access_token: 'fixture', refresh_token: 'fixture', token_type: 'Bearer', expires_in: 900, user: { id: 'fixture-owner', username: 'fixture', role: 'user', token_version: 1, created_at: '' } })
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/', component: BookshelfView }] })
  await router.push('/')
  host = document.createElement('div'); document.body.append(host)
  app = createApp({ render: () => h(RouterView) }); app.use(router); app.mount(host)
  await nextTick()
}
afterEach(() => { app?.unmount(); app = undefined; host?.remove(); setSession(null); vi.restoreAllMocks() })
describe('TestOPT17BookshelfUnavailableNotEmpty', () => {
  it('distinguishes_the_failed_initial_request_from_a_successful_empty_shelf', async () => {
    vi.spyOn(api, 'books').mockRejectedValueOnce(new Error('合成书架读取失败')).mockResolvedValueOnce(empty)
    await open()
    await vi.waitFor(() => expect(host.querySelector('[title="合成书架读取失败"]')).not.toBeNull())
    expect(count(), 'OPT17_SHELF_UNAVAILABLE: no data is not an empty shelf').toBe('藏书数量暂不可用')
    expect(emptyState()).toBeNull()
    host.querySelector('form')!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    await vi.waitFor(() => expect(emptyState()).not.toBeNull())
    expect(count()).toBe('0 本藏书')
    expect(host.querySelector('[title="合成书架读取失败"]')).toBeNull()
  })
  it('does_not_display_zero_while_the_first_request_is_pending', async () => {
    let finish!: (value: Model<'BookPage'>) => void
    vi.spyOn(api, 'books').mockReturnValueOnce(new Promise(resolve => { finish = resolve }))
    await open()
    const pendingCount = count()
    finish(empty)
    await vi.waitFor(() => expect(emptyState()).not.toBeNull())
    expect(pendingCount, 'OPT17_SHELF_UNAVAILABLE: a pending initial snapshot has no count').toBe('正在读取藏书…')
  })
  it('keeps_the_default_empty_guidance_when_an_empty_response_is_confirmed', async () => {
    vi.spyOn(api, 'books').mockResolvedValueOnce(empty)
    await open()
    await vi.waitFor(() => expect(emptyState()).not.toBeNull())
    expect(count()).toBe('0 本藏书')
  })
})
