import 'fake-indexeddb/auto'
import { createApp, h, type App } from 'vue'
import { createPinia } from 'pinia'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { setSession, type Model } from '@/api/client'
import { api } from '@/api/reader'
import { bookKey, db } from '@/db/chapters'
import ReaderView from './ReaderView.vue'
import { useReaderConfig } from '@/stores/readerConfig'
import SettingsView from '@/views/admin/SettingsView.vue'

let app: App | undefined
let host: HTMLDivElement | undefined
const owner = 'r2-fixture-reader', bookId = 'r2-fixture-book', source = 'fixture-source'
const key = bookKey(owner, bookId)
const pos = (index: number, offset: number, version: number, ratio = 0): Model<'Progress'> =>
  ({ book_id: bookId, chapter_index: index, char_offset: offset, chapter_ratio: ratio, version })
const row = (index: number, order = index): Model<'Chapter'> => ({
  id: index + 1, chapter_index: index, is_volume: false, is_overridden: false, normalized_title: 'chapter',
  sort_order: order, title: '可读目录条目 ' + index, url: 'https://r2.fixture.invalid/' + index, word_count: 40,
})
const byLabel = (label: string) => [...host!.querySelectorAll<HTMLButtonElement>('button')].find(button => button.textContent?.trim() === label)
const visibleTitle = () => host!.querySelector('article[style]:not([style*="display: none"]) h1,article:not([style]) h1')?.textContent
async function setup(opts: {
  initial: Model<'Progress'>; indices?: number[]; reportedTotal?: number; adjusted?: Model<'Progress'>;
  draft?: { index: number; offset: number; base: Model<'Progress'> }; bookmark?: number;
  extras?: Model<'Chapter'>[]; tocOffline?: boolean; failIndex?: number; hold?: Promise<void>;
}) {
  for (const name of ['showModal', 'close'] as const) if (!HTMLDialogElement.prototype[name]) Object.defineProperty(HTMLDialogElement.prototype, name, {
    configurable: true, value(this: HTMLDialogElement) { this.open = name === 'showModal' },
  })
  if (!Range.prototype.getBoundingClientRect) Object.defineProperty(Range.prototype, 'getBoundingClientRect', {
    configurable: true, value: () => new DOMRect(0, 100, 1, 1),
  })
  await db.open()
  await Promise.all([db.books.clear(), db.chapters.clear(), db.positions.clear(), db.preferences.clear()])
  setSession({ access_token: 'fixture-a', refresh_token: 'fixture-r', token_type: 'Bearer', expires_in: 600,
    user: { id: owner, username: 'reader', role: 'user', token_version: 1, created_at: '' } })
  const draft = opts.draft ? { ...opts.draft, key, owner, dirty: true } : undefined
  if (draft) await db.positions.put(draft)
  const localPut = vi.spyOn(db.positions, 'put')
  const rows = (opts.indices ?? [0, 10]).map(i => row(i))
  const total = opts.reportedTotal ?? rows.length
  vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unexpected fetch'))))
  vi.spyOn(api, 'settings').mockResolvedValue({})
  vi.spyOn(api, 'book').mockImplementation(async id => ({ id, name: 'R2 样书', book_type: 'online',
    status: 'unknown', active_source_id: source, total_chapters: total, version: 1 } as Model<'Book'>))
  const chapterApi = vi.spyOn(api, 'chapters')
  if (opts.tocOffline) chapterApi.mockRejectedValue(new TypeError('synthetic TOC unavailable'))
  else chapterApi.mockImplementation(async id => ({ book_id: id, source_id: source, total, items: [...rows, ...(opts.extras ?? [])] }))
  const progress = vi.spyOn(api, 'progress').mockResolvedValueOnce(opts.initial).mockResolvedValue(opts.adjusted ?? opts.initial)
  const content = vi.spyOn(api, 'content').mockImplementation(async (requestedBook, requested) => {
    if (opts.hold && requestedBook === bookId && requested === 10) await opts.hold
    if (opts.failIndex === requested || !rows.some(c => c.chapter_index === requested)) throw new Error('夹具：没有正文')
    return { chapter: row(requested), source_id: source, content: '当前是有足够码点校验偏移的合成正文第 ' + requested + ' 章。', cached: false, word_count: 40, is_overridden: false }
  })
  const save = vi.spyOn(api, 'saveProgress').mockImplementation(async (_book, data, version) =>
    pos(data.chapter_index, data.char_offset ?? 0, version + 1, data.chapter_ratio ?? 0))
  vi.spyOn(api, 'bookmarks').mockResolvedValue([{ id: 'bookmark-r2', book_id: bookId, chapter_index: opts.bookmark ?? 10,
    char_offset: 4, chapter_title: '夹具书签', created_at: '' }])
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { path: '/bookshelf', name: 'bookshelf', component: { render: () => h('div', '夹具书架') } },
    { path: '/reader/:bookId', name: 'reader', component: ReaderView },
  ] })
  await router.push('/reader/' + bookId)
  host = document.createElement('div')
  document.body.append(host)
  app = createApp({ render: () => h(RouterView) })
  app.use(createPinia()).use(router).mount(host)
  return { localPut, content, progress, save, draft, router }
}

function close() { app?.unmount(); host?.remove(); app = undefined; host = undefined }
afterEach(() => { close(); setSession(null); localStorage.clear(); vi.unstubAllGlobals(); vi.restoreAllMocks() })

it('applies the locally saved 书卷 palette through ReaderView without syncing a new server enum', async () => {
  const initial = pos(0, 0, 3); const run = await setup({ initial })
  const patch = vi.spyOn(api, 'patchSettings').mockResolvedValue({ 'reader.theme': 'night' })
  await vi.waitFor(() => expect(visibleTitle()).toContain('0'))
  byLabel('设置')!.click()
  await vi.waitFor(() => expect(host!.querySelector('select[aria-label="阅读主题"]')).not.toBeNull())
  const select = host!.querySelector<HTMLSelectElement>('select[aria-label="阅读主题"]')!
  expect(select).not.toBeNull()
  expect([...select.options].map(o => o.textContent)).toEqual(['日间','夜间','羊皮纸','护眼','书卷'])
  select.value = 'scroll'; select.dispatchEvent(new Event('change'))
  await vi.waitFor(() => expect(host!.querySelector('.reader')?.getAttribute('data-theme')).toBe('scroll'))
  const view = host!.querySelector<HTMLElement>('.reader')!
  expect(view.style.getPropertyValue('--reader-bg')).toBe('#EAE4DA')
  expect(view.style.getPropertyValue('--reader-ink')).toBe('#313131')
  expect(visibleTitle()).toContain('0')
  expect(patch).not.toHaveBeenCalled()
  close()
  const again = await setup({ initial })
  vi.spyOn(api,'settings').mockRejectedValue(new TypeError('synthetic offline'))
  await vi.waitFor(() => expect(host!.querySelector('.reader')?.getAttribute('data-theme')).toBe('scroll'))
  expect(again.content.mock.calls[0]?.[1]).toBe(0)
  expect(run.content.mock.calls[0]?.[1]).toBe(0)
  const state = useReaderConfig()
  state.setTheme('invalid-theme')
  expect(state.theme).toBe('scroll')
  setSession({ access_token:'fixture-b',refresh_token:'fixture-br',token_type:'Bearer',expires_in:600,user:{id:'fixture-other',username:'other',role:'user',token_version:1,created_at:''} })
  await state.initialize('fixture-other')
  expect(state.theme).toBe('paper')
})

it('shows the matching palette in the actual settings preview while leaving other themes intact', async () => {
  await setup({initial:pos(0,0,3)})
  await vi.waitFor(() => expect(visibleTitle()).toContain('0'))
  const state = useReaderConfig()
  state.setTheme('scroll')
  const pinia = createPinia()
  const mount = document.createElement('div')
  document.body.append(mount)
  const preview = createApp(SettingsView)
  const router = createRouter({ history: createMemoryHistory(), routes: [{path:'/settings',component:SettingsView}] })
  await router.push('/settings')
  preview.use(pinia).use(router).mount(mount)
  await useReaderConfig(pinia).initialize(owner)
  try {
    await vi.waitFor(() => {
      const card = mount.querySelector<HTMLElement>('.appearance-preview')!
      expect(card.dataset.theme).toBe('scroll')
      expect(card.style.getPropertyValue('--reader-bg')).toBe('#EAE4DA')
      expect(card.style.getPropertyValue('--reader-ink')).toBe('#313131')
    })
  } finally { preview.unmount(); mount.remove() }
})
