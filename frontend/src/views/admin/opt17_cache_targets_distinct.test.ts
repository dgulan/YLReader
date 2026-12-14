import 'fake-indexeddb/auto'
import { createApp, h, nextTick, type App } from 'vue'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { setSession, type Model } from '@/api/client'
import { api } from '@/api/reader'
import { bookKey, db } from '@/db/chapters'
import CacheTaskView from './CacheTaskView.vue'

vi.mock('element-plus', async importOriginal => {
  const original = await importOriginal<typeof import('element-plus')>()
  const { defineComponent, h } = await import('vue')
  return { ...original, ElSelectV2: defineComponent({
    props: ['options', 'modelValue'],
    setup(props) { return () => h('select', { 'aria-label': '缓存书源', value: props.modelValue },
      (props.options as { value: string; label: string }[]).map(option => h('option', { value: option.value }, option.label))) },
  }) }
})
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
function mapping(source: string, address: string, title: string): Model<'BookSourceMapping'> {
  return { id: source + '-' + address, book_id: id, source_id: source, source_name: title, sync_status: 'pending', book_url: 'https://cache.fixture.invalid/' + address }
}
async function choices(mappings: Model<'BookSourceMapping'>[]) {
  vi.spyOn(api, 'book').mockResolvedValue({ id, name: '可缓存在线书', author: '', status: 'unknown', book_type: 'online', active_source_id: 'one', total_chapters: 8, version: 1, created_at: '', updated_at: '' })
  vi.spyOn(api, 'mappings').mockResolvedValueOnce(mappings)
  const toc = vi.spyOn(api, 'chapters').mockResolvedValue({ book_id: id, source_id: 'one', total: 8, items: [] })
  await open()
  await vi.waitFor(() => expect(host.textContent).toContain('目标目录 8 章'))
  expect(toc).toHaveBeenCalledExactlyOnceWith(id, false, 'one')
  return [...host.querySelectorAll<HTMLOptionElement>('select[aria-label="缓存书源"] option')].map(o => ({ id: o.value, label: o.textContent }))
}
describe('TestOPT17CacheTargetsDistinct', () => {
  it('offers_one_cache_choice_for_multiple_book_urls_of_one_source', async () => {
    expect(await choices([mapping('one', 'a', '源一'), mapping('one', 'b', '源一备用址'), mapping('two', 'c', '源二')]), 'OPT17_CACHE_TARGET_DISTINCT: separate addresses are not separate backend targets')
      .toEqual([{ id: 'one', label: '源一' }, { id: 'two', label: '源二' }])
  })
  it('retains_separately_addressable_sources', async () => {
    expect(await choices([mapping('one', 'same', '源一'), mapping('two', 'same', '源二')]))
      .toEqual([{ id: 'one', label: '源一' }, { id: 'two', label: '源二' }])
  })
})
