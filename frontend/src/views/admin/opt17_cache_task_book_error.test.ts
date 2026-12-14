import 'fake-indexeddb/auto'
import { createApp, h, nextTick, type App } from 'vue'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError, setSession, type Model } from '@/api/client'
import { api } from '@/api/reader'
import { bookKey, db } from '@/db/chapters'
import CacheTaskView from './CacheTaskView.vue'

let app: App | undefined
let host: HTMLDivElement
const owner = 'cache-fixture-owner', id = 'cache-fixture-book'
beforeEach(async () => {
  await db.jobs.clear()
  setSession({ access_token: 'fixture', refresh_token: 'fixture', token_type: 'Bearer', expires_in: 900, user: { id: owner, username: 'fixture', role: 'user', token_version: 1, created_at: '' } })
  host = document.createElement('div')
  document.body.append(host)
})
afterEach(() => { app?.unmount(); app = undefined; host?.remove(); setSession(null); vi.restoreAllMocks() })
async function open(recovery = false) {
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { path: '/cache/:bookId', component: CacheTaskView },
    { path: '/bookshelf', component: { render: () => h('div') } },
  ] })
  await router.push('/cache/' + id + (recovery ? '?jobId=fixture-job' : ''))
  app = createApp({ render: () => h(RouterView) })
  app.use(router)
  app.mount(host)
  await nextTick()
}
describe('TestOPT17CacheTaskBookError', () => {
  it('shows_the_temporary_failure_instead_of_only_the_unavailable_book_header', async () => {
    vi.spyOn(api, 'book').mockRejectedValueOnce(new ApiError(503, 'temporarily_unavailable', null))
    await open()
    await vi.waitFor(() => expect(host.textContent).toContain('书籍已删除或当前不可用'))
    expect(host.querySelector('.el-alert__title')?.textContent, 'OPT17_CACHE_BOOK_ERROR: read failure must be visible').toContain('temporarily_unavailable')
    expect(host.textContent).not.toContain('提交后台缓存')
  })
  it('keeps_confirmed_task_recovery_when_the_book_read_fails', async () => {
    const job: Model<'Job'> = { id: 'fixture-job', type: 'full_cache', status: 'succeeded', progress: 100, created_at: '' }
    await db.jobs.put({ key: bookKey(owner, id), owner, bookId: id, job })
    vi.spyOn(api, 'book').mockRejectedValueOnce(new ApiError(404, 'not_found', null))
    const read = vi.spyOn(api, 'job').mockResolvedValueOnce(job)
    await open(true)
    await vi.waitFor(() => expect(host.querySelector('[role="status"]')?.textContent).toContain('已完成'))
    expect(read).toHaveBeenCalledExactlyOnceWith('fixture-job')
    expect(host.querySelector('.el-alert__title')?.textContent, 'OPT17_CACHE_BOOK_ERROR: recovery must not suppress book read failure').toContain('not_found')
    expect(host.textContent).not.toContain('提交后台缓存')
  })
  it('shows_no_load_alert_for_a_valid_local_book', async () => {
    vi.spyOn(api, 'book').mockResolvedValueOnce({ id, book_type: 'local', name: '本地样书', author: '', status: 'unknown', total_chapters: 1, version: 1, created_at: '', updated_at: '' })
    await open()
    await vi.waitFor(() => expect(host.textContent).toContain('本地书无需后台网络缓存'))
    expect(host.querySelector('.el-alert__title')).toBeNull()
  })
})
