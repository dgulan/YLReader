import { createApp, h, nextTick, type App, type VNode } from 'vue'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { api } from '@/api/reader'
import { setSession, type Model } from '@/api/client'
import BookshelfView from './BookshelfView.vue'

vi.mock('element-plus', async () => {
  const { h } = await import('vue')
  const names = ['ElButton', 'ElAlert', 'ElEmpty', 'ElPagination', 'ElTabs', 'ElTabPane', 'ElSkeleton', 'ElForm', 'ElFormItem', 'ElSelect', 'ElOption', 'ElTag', 'ElInput']
  return {
    ...Object.fromEntries(names.map(name => [name, (_: unknown, { slots }: { slots: { default?: () => VNode[] } }) => h('div', slots.default?.())])),
    ElDialog: () => null,
    ElMessageBox: { confirm: vi.fn() },
  }
})
let app: App | undefined
let host: HTMLDivElement | undefined
const progress = (chapter_index: number, chapter_ratio: number): Model<'Progress'> =>
  ({ book_id: 'fixture-book', chapter_index, char_offset: 0, chapter_ratio, version: 2 })

async function showShelf(total: number, position?: Model<'Progress'>, needsSource = false) {
  setSession({ access_token: 'fixture', refresh_token: 'fixture', token_type: 'Bearer', expires_in: 900,
    user: { id: 'fixture-owner', username: 'fixture', role: 'user', token_version: 1, created_at: '' } })
  const book: Model<'Book'> = { id: 'fixture-book', name: '阅读样书', author: '', book_type: 'local', status: 'unknown', total_chapters: total, version: 1, created_at: '', updated_at: '', progress: position, needs_source: needsSource }
  vi.spyOn(api, 'books').mockResolvedValue({ items: [book], total: 1, page: 1, page_size: 20 })
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { path: '/', component: BookshelfView },
    { path: '/reader/:bookId', component: { render: () => h('div') } },
  ] })
  await router.push('/')
  host = document.createElement('div')
  document.body.append(host)
  app = createApp({ render: () => h(RouterView) })
  app.use(router); app.mount(host)
  await nextTick()
  await vi.waitFor(() => expect(host?.querySelector('.book-card')).not.toBeNull())
  return { bar: host.querySelector<HTMLProgressElement>('progress.shelf-progress')!, label: host.querySelector('.book-meta')?.textContent?.trim(), title: host.querySelector('.book-meta span')?.getAttribute('title') }
}
afterEach(() => {
  app?.unmount(); host?.remove(); app = undefined; host = undefined
  setSession(null); vi.restoreAllMocks()
})
describe('TestOPT17ShelfFractionalProgress', () => {
  it('does_not_show_the_last_chapter_start_as_complete', async () => {
    const { bar, label } = await showShelf(10, progress(9, 0))
    expect(label).toContain('第 10 章')
    expect(bar.max).toBe(10)
    expect(bar.value, 'OPT17_SHELF_FRACTION: arriving at last chapter is not completion').toBe(9)
  })
  it('uses_intra_chapter_progress_for_single_chapter_books', async () => {
    const { bar, label } = await showShelf(1, progress(0, .25))
    expect(label).toContain('第 1 章')
    expect(bar.value, 'OPT17_SHELF_FRACTION: a quarter read is not completion').toBe(.25)
  })
  it('keeps_completed_books_full', async () => {
    const { bar } = await showShelf(10, progress(9, 1))
    expect(bar.value).toBe(10)
  })
  it('keeps_unread_books_at_zero', async () => {
    const { bar, label } = await showShelf(10)
    expect(label).not.toContain('第')
    expect(bar.value).toBe(0)
  })
})

describe('SHELF-UX-02 chapter metadata', () => {
  it('shows compact read chapter/total with the original full accessible title', async () => {
    const { bar, label, title } = await showShelf(644, progress(499, .25))
    expect(label).toBe('第 500 章 / 644')
    expect(title).toBe('第 500 章 / 共 644 章')
    expect(bar.max).toBe(644)
    expect(bar.value).toBe(499.25)
  })
  it('keeps unread total and zero progress without pretending it was read', async () => {
    const { bar, label, title } = await showShelf(1200)
    expect(label).toBe('共 1200 章')
    expect(title).toBeNull()
    expect(bar.max).toBe(1200)
    expect(bar.value).toBe(0)
  })
  it('retains the needs-source message ahead of progress labels', async () => {
    const { bar, label, title } = await showShelf(451, progress(0, .5), true)
    expect(label).toBe('需要重新选源')
    expect(title).toBeNull()
    expect(bar.max).toBe(451)
    expect(bar.value).toBe(.5)
  })
})
