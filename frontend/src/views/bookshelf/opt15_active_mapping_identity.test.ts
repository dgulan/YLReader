import 'fake-indexeddb/auto'
import { createApp, h, type App } from 'vue'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { setSession, type Model } from '@/api/client'
import { api } from '@/api/reader'
import BookEditorView from './BookEditorView.vue'

const activeURL = 'https://book-identity.fixture.invalid/active'
const pendingURL = 'https://book-identity.fixture.invalid/pending'
const pending = { id: 'm-pending', book_id: 'book-1', source_id: 'src-1', source_name: '测试书源', book_url: pendingURL, sync_status: 'pending', latest_chapter_title: '备用目录的章节' } as Model<'BookSourceMapping'>
const active = { ...pending, id: 'm-active', book_url: activeURL, sync_status: 'active', latest_chapter_title: '当前目录的章节' } as Model<'BookSourceMapping'>
let app: App | undefined
let host: HTMLDivElement | undefined

async function open(rows: Model<'BookSourceMapping'>[], patch: Partial<Model<'Book'>> = {}) {
  setSession({ access_token: 'synthetic-a', refresh_token: 'synthetic-r', token_type: 'Bearer', expires_in: 60,
    user: { id: 'fixture-owner', username: 'test', role: 'user', token_version: 1, created_at: '' } })
  vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unexpected synthetic fetch'))))
  const book = { id: 'book-1', name: '阅读清单', book_type: 'online', status: 'unknown', version: 1,
    active_source_id: 'src-1', active_book_url: activeURL, total_chapters: 2, ...patch } as Model<'Book'>
  vi.spyOn(api, 'book').mockResolvedValue(book)
  vi.spyOn(api, 'mappings').mockResolvedValue(rows)
  vi.spyOn(api, 'sources').mockResolvedValue({ items: [], page: 1, page_size: 100, total: 0 })
  host = document.createElement('div')
  document.body.append(host)
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/', component: { render: () => h(BookEditorView, { bookId: book.id }) } }],
  })
  await router.push('/')
  app = createApp({ render: () => h(RouterView) })
  app.use(router).mount(host)
  await vi.waitFor(() => expect(host?.querySelector('.overview-metadata')?.textContent).toContain('测试书源'))
  return host
}

afterEach(() => {
  app?.unmount()
  host?.remove()
  app = undefined
  host = undefined
  setSession(null)
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('TestOPT15BookEditorActiveMapping', () => {
  it('uses_the_matching_book_url', async () => {
    const view = await open([pending, active])
    const text = view.querySelector('.overview-metadata')?.textContent
    expect(text, 'OPT15_BOOK_MAPPING_IDENTITY: current chapter label').toContain('最新章节 · 当前目录的章节')
    expect(text).not.toContain('备用目录的章节')
    const edit = [...view.querySelectorAll('button')].find(node => node.textContent?.trim() === '编辑信息')
    expect(edit).toBeDefined()
    edit!.click()
    await vi.waitFor(() => expect(view.querySelectorAll('.mapping-row')).toHaveLength(2))
    const rows = view.querySelectorAll('.mapping-row')
    expect(rows[0]?.textContent, 'OPT15_BOOK_MAPPING_IDENTITY: pending activation').not.toContain('当前激活')
    expect(rows[1]?.textContent).toContain('当前激活')
    expect([...rows].every(row => row.querySelector('button')?.disabled)).toBe(true)
  })
  it('never_uses_a_different_url_for_a_known_active_url', async () => {
    const view = await open([pending])
    expect(view.querySelector('.overview-metadata')?.textContent, 'OPT15_BOOK_MAPPING_IDENTITY: unmatched URL').toContain('最新章节 · 暂无记录')
  })
  it('uses_unique_active_status_for_legacy_missing_url', async () => {
    const view = await open([pending, active], { active_book_url: undefined })
    expect(view.querySelector('.overview-metadata')?.textContent, 'OPT15_BOOK_MAPPING_IDENTITY: legacy active row').toContain('最新章节 · 当前目录的章节')
  })
  it('keeps_the_book_summary_authoritative', async () => {
    const view = await open([pending, active], { latest_chapter_title: '书籍摘要的章节' })
    expect(view.querySelector('.overview-metadata')?.textContent).toContain('最新章节 · 书籍摘要的章节')
  })
})
