import { createApp, h, nextTick, ref, type App } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { api } from '@/api/reader'
import { setSession, type Model } from '@/api/client'
import BookmarksPanel from './BookmarksPanel.vue'

let app: App | undefined
let host: HTMLDivElement | undefined
async function show(index: number, indices: ReadonlySet<number>) {
  setSession({ access_token: 'fixture', refresh_token: 'fixture', token_type: 'Bearer', expires_in: 900,
    user: { id: 'fixture-owner', username: 'fixture', role: 'user', token_version: 1, created_at: '' } })
  for (const key of ['showModal', 'close'] as const) if (!HTMLDialogElement.prototype[key]) {
    Object.defineProperty(HTMLDialogElement.prototype, key, { configurable: true, value(this: HTMLDialogElement) { this.open = key === 'showModal' } })
  }
  const mark: Model<'Bookmark'> = { id: 'bookmark', book_id: 'book', chapter_index: index, char_offset: 12, created_at: '' }
  vi.spyOn(api, 'bookmarks').mockResolvedValue([mark])
  const panel = ref<InstanceType<typeof BookmarksPanel>>()
  const navigate = vi.fn()
  host = document.createElement('div')
  document.body.append(host)
  // The parent passes the same index membership used by the existing reader navigator.
  const props = { ref: panel, bookId: 'book', total: 2, readableIndices: indices, onNavigate: navigate }
  app = createApp({ render: () => h(BookmarksPanel, props) })
  app.mount(host)
  await panel.value!.open()
  await nextTick()
  host.querySelector<HTMLButtonElement>('.virtual-list button')!.click()
  await nextTick()
  const jump = [...host.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent === '跳到书签位置')!
  return { jump, navigate, mark, page: host.textContent }
}
afterEach(() => { app?.unmount(); app = undefined; host?.remove(); host = undefined; setSession(null); vi.restoreAllMocks() })
describe('TestOPT17BookmarkSparseIndex', () => {
  it('allows_a_readable_chapter_named_by_the_actual_directory', async () => {
    const { jump, navigate, mark, page } = await show(10, new Set([0, 10]))
    expect(jump.disabled, 'OPT17_BOOKMARK_SPARSE: actual readable index must not be blocked by count').toBe(false)
    expect(page).not.toContain('此章节已不在当前目录')
    jump.click()
    expect(navigate).toHaveBeenCalledExactlyOnceWith(mark)
  })
  it('continues_to_block_unknown_out_of_range_chapters', async () => {
    const { jump, navigate, page } = await show(10, new Set([0, 5]))
    expect(jump.disabled).toBe(true)
    expect(page).toContain('此章节已不在当前目录')
    jump.click()
    expect(navigate).not.toHaveBeenCalled()
  })
  it('retains_the_ordinary_range_fallback_when_directory_membership_is_not_known', async () => {
    const { jump, navigate, mark } = await show(1, new Set())
    expect(jump.disabled).toBe(false)
    jump.click()
    expect(navigate).toHaveBeenCalledExactlyOnceWith(mark)
  })
})

it('double-clicks an available bookmark without changing the original invalid guard', async () => {
  const {navigate,mark} = await show(10,new Set([0,10]))
  host!.querySelector<HTMLButtonElement>('.virtual-list button')!.dispatchEvent(new MouseEvent('dblclick',{bubbles:true}))
  expect(navigate).toHaveBeenCalledExactlyOnceWith(mark)
})
it('keeps invalid bookmark double-click blocked', async () => {
  const {navigate} = await show(10,new Set([0,5]))
  host!.querySelector<HTMLButtonElement>('.virtual-list button')!.dispatchEvent(new MouseEvent('dblclick',{bubbles:true}))
  expect(navigate).not.toHaveBeenCalled()
  expect(host!.textContent).toContain('此章节已不在当前目录')
})
