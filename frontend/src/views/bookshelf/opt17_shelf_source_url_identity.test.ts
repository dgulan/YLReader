import { createApp, h, nextTick, type App, type VNode } from 'vue'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { api } from '@/api/reader'
import { setSession, type Model } from '@/api/client'
import BookshelfView from './BookshelfView.vue'

vi.mock('element-plus', async () => {
  const { h, defineComponent } = await import('vue')
  const names = ['ElAlert', 'ElEmpty', 'ElPagination', 'ElTabs', 'ElTabPane', 'ElSkeleton', 'ElForm', 'ElFormItem', 'ElSelect', 'ElOption', 'ElTag']
  return {
    ...Object.fromEntries(names.map(name => [name, (_: unknown, { slots }: { slots: { default?: () => VNode[] } }) => h('div', slots.default?.())])),
    ElButton: (_: unknown, { attrs, slots }: { attrs: Record<string, unknown>; slots: { default?: () => VNode[] } }) => h('button', attrs, slots.default?.()),
    ElInput: defineComponent({ props: ['modelValue'], emits: ['update:modelValue'], setup(props, { attrs, emit }) {
      return () => h('input', { 'aria-label': attrs['aria-label'], value: props.modelValue, onInput: (event: Event) => emit('update:modelValue', (event.target as HTMLInputElement).value) })
    } }),
    ElDialog: () => null,
    ElMessageBox: { confirm: vi.fn() },
  }
})
let app: App | undefined
let host: HTMLDivElement
const address = 'https://shelf.fixture.invalid/shared'
const shelfBook: Model<'Book'> = { id: 'saved', book_type: 'online', name: '书架已有书', author: '甲', status: 'unknown', total_chapters: 1, version: 1, created_at: '', updated_at: '', active_source_id: 'primary', active_book_url: address }
const item = (id: string, name: string, book_url = address, author = '乙'): Model<'SearchBook'> => ({ source_id: id, name, author, book_url })
beforeEach(() => {
  setSession({ access_token: 'fixture', refresh_token: 'fixture', token_type: 'Bearer', expires_in: 900, user: { id: 'fixture-owner', username: 'fixture', role: 'user', token_version: 1, created_at: '' } })
  host = document.createElement('div')
  document.body.append(host)
})
afterEach(() => { app?.unmount(); app = undefined; host?.remove(); setSession(null); vi.restoreAllMocks() })
async function open(items: Model<'SearchBook'>[], shelf: Model<'Book'>[] = [shelfBook]) {
  vi.spyOn(api, 'books').mockResolvedValue({ items: shelf, total: shelf.length, page: 1, page_size: 20 })
  const books = vi.spyOn(api, 'search').mockResolvedValue({ keyword: '样书', groups: items.map(i => ({ source_id: i.source_id, source_name: i.source_id, items: [i] })), failures: [], total: items.length })
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { path: '/', component: BookshelfView }, { path: '/reader/:bookId', component: { render: () => h('div') } },
  ] })
  await router.push('/')
  app = createApp({ render: () => h(RouterView) }); app.use(router); app.mount(host)
  await nextTick()
  const box = host.querySelector<HTMLInputElement>('input[aria-label="搜索书籍"]')!
  box.value = '样书'
  box.dispatchEvent(new Event('input', { bubbles: true }))
  box.closest('form')!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
  await vi.waitFor(() => expect(host.querySelectorAll('.search-result')).toHaveLength(items.length))
  expect(books).toHaveBeenCalledTimes(1)
}
const addAt = (row: number) => host.querySelectorAll<HTMLButtonElement>('.search-result button')[row]!
describe('TestOPT17ShelfSourceURLIdentity', () => {
  it('does_not_block_a_different_work_from_an_unrelated_source_using_the_same_url', async () => {
    await open([item('primary', '同源别名'), item('different', '另一部作品')])
    expect(addAt(0).textContent).toBe('已放入书架')
    expect(addAt(1).textContent, 'OPT17_SHELF_IDENTITY: URL equality alone does not identify another source').toBe('加入书架')
    expect(addAt(1).disabled).toBe(false)
  })
  it('scopes_the_confirmed_add_to_the_selected_source_and_url', async () => {
    const first = item('primary', '第一部作品'), second = item('different', '第二部作品')
    const submit = vi.spyOn(api, 'addBook').mockResolvedValueOnce({ ...shelfBook, name: first.name })
    await open([first, second], [])
    addAt(0).click()
    await vi.waitFor(() => expect(addAt(0).textContent).toBe('已放入书架'))
    expect(addAt(1).textContent, 'OPT17_SHELF_IDENTITY: a confirmed add must not relabel another work').toBe('加入书架')
    expect(submit).toHaveBeenCalledExactlyOnceWith(first, expect.any(AbortSignal))
  })
  it('still_recognizes_a_shelf_match_by_title_and_author', async () => {
    await open([item('different', shelfBook.name, 'https://outside.fixture.invalid/work', shelfBook.author)])
    expect(addAt(0).textContent).toBe('已放入书架')
  })
})
