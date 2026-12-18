import 'fake-indexeddb/auto'
import { createApp, h, nextTick, type App } from 'vue'
import { createPinia } from 'pinia'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { api } from '@/api/reader'
import { setSession, type Model } from '@/api/client'
import { bookKey, db } from '@/db/chapters'
import ReaderView from './ReaderView.vue'

let app: App | undefined
let host: HTMLDivElement | undefined
const owner = 'conflict-fixture-owner', id = 'fixture-conflict-book', source = 'fixture-source'
const rows: Model<'Chapter'>[] = ['开头', '中段', '结尾'].map((title, at) => ({
  id: at + 1, title, chapter_index: at, sort_order: at, normalized_title: 'n:' + (at + 1),
  is_volume: false, is_overridden: false, word_count: 8, url: 'https://conflict.fixture.invalid/' + at,
}))

async function open(conflicted: boolean) {
  for (const name of ['showModal', 'close'] as const) {
    if (!HTMLDialogElement.prototype[name]) Object.defineProperty(HTMLDialogElement.prototype, name, {
      configurable: true, value(this: HTMLDialogElement) { this.open = name === 'showModal' },
    })
  }
  await db.open()
  await Promise.all([db.books.clear(), db.chapters.clear(), db.positions.clear(), db.preferences.clear()])
  setSession({ access_token: 'fixture-a', refresh_token: 'fixture-r', token_type: 'Bearer', expires_in: 600,
    user: { id: owner, username: 'reader', role: 'user', token_version: 1, created_at: '' } })
  const key = bookKey(owner, id)
  const remote: Model<'Progress'> = { book_id: id, chapter_index: 1, char_offset: 0, chapter_ratio: 0, version: 3 }
  if (conflicted) await db.positions.put({ key, owner, base: { ...remote, version: 2 }, index: 1, offset: 0, dirty: true })
  vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unexpected fetch'))))
  vi.spyOn(api, 'settings').mockResolvedValue({})
  vi.spyOn(api, 'book').mockResolvedValue({
    id, name: '阅读样书', book_type: 'online', status: 'serializing', active_source_id: source, total_chapters: 3, version: 1,
  } as Model<'Book'>)
  vi.spyOn(api, 'chapters').mockResolvedValue({ book_id: id, source_id: source, total: 3, items: rows })
  vi.spyOn(api, 'progress').mockResolvedValue(remote)
  vi.spyOn(api, 'content').mockImplementation(async (_, index) => ({
    chapter: rows[index]!, content: rows[index]!.title, cached: false, word_count: 2, source_id: source, is_overridden: false,
    prev_chapter_index: index > 0 ? index - 1 : undefined,
    next_chapter_index: index < 2 ? index + 1 : undefined,
  }))
  const apiSave = vi.spyOn(api, 'saveProgress')
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { path: '/bookshelf', name: 'bookshelf', component: { render: () => h('div') } },
    { path: '/reader/:bookId', name: 'reader', component: ReaderView },
  ] })
  await router.push('/reader/' + id)
  host = document.createElement('div')
  document.body.append(host)
  app = createApp({ render: () => h(RouterView) })
  app.use(createPinia()).use(router).mount(host)
  await vi.waitFor(() => expect(host?.querySelector('.reader-status')?.textContent).toContain(conflicted ? '进度有冲突' : '进度已同步'))
  await vi.waitFor(() => expect(host?.querySelector('.chapter-body')?.textContent).toBe('中段'))
  return { host, apiSave }
}
afterEach(() => {
  app?.unmount(); host?.remove(); app = undefined; host = undefined
  setSession(null); vi.unstubAllGlobals(); vi.restoreAllMocks()
})

describe('TestOPT16ConflictNavigationAvailability', () => {
  it('shows_footer_chapter_actions_as_unavailable_during_conflict', async () => {
    const { host, apiSave } = await open(true)
    const buttons = [...host.querySelectorAll<HTMLButtonElement>('.reader-nav-button')]
    expect(buttons.map(b => b.disabled), 'OPT16_CONFLICT_NAV: footer offered unavailable actions').toEqual([true, true])
    expect(apiSave).not.toHaveBeenCalled()
  })
  it('preserves_browsing_open_directory_without_false_selection', async () => {
    const { host } = await open(true)
    const directory = host.querySelector<HTMLButtonElement>('[aria-controls="reader-directory"]')!
    directory.click()
    await nextTick()
    const dialog = host.querySelector<HTMLDialogElement>('#reader-directory')!
    expect(dialog.open).toBe(true)
    const choices = [...dialog.querySelectorAll<HTMLButtonElement>('.virtual-list button')]
    expect(choices.map(b => b.disabled), 'OPT16_CONFLICT_NAV: directory still permits unavailable navigation').toEqual([true, true, true])
    expect(dialog.querySelector('input[type="search"]')).not.toBeNull()
    expect(dialog.textContent).toContain('请先处理阅读进度冲突')
  })
  it('allows_normal_footer_navigation_control', async () => {
    const { host } = await open(false)
    await vi.waitFor(() => expect([...host.querySelectorAll<HTMLButtonElement>('.reader-nav-button')].map(b => b.disabled)).toEqual([false, false]))
  })
})
