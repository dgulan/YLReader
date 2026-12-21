import { createApp, h, nextTick, ref, type App } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { api } from '@/api/reader'
import { setSession, type Model } from '@/api/client'
import SourceSwitcher from './SourceSwitcher.vue'

let app: App | undefined
let host: HTMLDivElement | undefined
function result(id: string, elapsed_ms: number, paths: string[]): Model<'SearchGroup'> {
  return { source_id: id, source_name: id, elapsed_ms,
    items: paths.map(path => ({ name: '合成读本', source_id: id, book_url: 'https://' + id + '.fixture.invalid/' + path })) }
}
async function counts(groups: Model<'SearchGroup'>[]) {
  setSession({ access_token: 'fixture', refresh_token: 'fixture', token_type: 'Bearer', expires_in: 900, user: { id: 'fixture-owner', username: 'fixture', role: 'user', token_version: 1, created_at: '' } })
  for (const key of ['showModal', 'close'] as const) {
    if (!HTMLDialogElement.prototype[key]) Object.defineProperty(HTMLDialogElement.prototype, key, { configurable: true, value() {} })
    vi.spyOn(HTMLDialogElement.prototype, key).mockImplementation(function (this: HTMLDialogElement) { this.open = key === 'showModal' })
  }
  vi.spyOn(api, 'mappings').mockResolvedValue([])
  vi.spyOn(api, 'progress').mockResolvedValue({ book_id: 'book', chapter_index: 0, char_offset: 0, chapter_ratio: 0, version: 2 })
  vi.spyOn(api, 'search').mockResolvedValue({ keyword: '合成读本', groups, failures: [], total: groups.flatMap(g => g.items).length })
  const view = ref<InstanceType<typeof SourceSwitcher>>()
  host = document.createElement('div'); document.body.append(host)
  app = createApp({ render: () => h(SourceSwitcher, { ref: view, bookId: 'book', bookName: '合成读本' }) })
  app.mount(host)
  await view.value!.open()
  const refresh = [...host.querySelectorAll<HTMLButtonElement>('button')].find(button => button.textContent?.trim() === '刷新书源')
  expect(refresh).toBeDefined(); refresh!.click()
  await nextTick()
  await vi.waitFor(() => expect(host?.querySelectorAll('[data-row]')).toHaveLength(groups.flatMap(g => g.items).length))
  return host.querySelector('.source-counts')?.textContent
}
afterEach(() => { app?.unmount(); host?.remove(); app = undefined; host = undefined; setSession(null); vi.restoreAllMocks() })
describe('TestOPT17DistinctSourceLatency', () => {
  it('counts_fast_source_with_two_candidates_once', async () => {
    expect(await counts([result('fast', 300, ['a', 'b']), result('slow', 1700, ['a'])]), 'OPT17_SOURCE_COUNTS: fast and total use source units')
      .toBe('快 1 · 慢 1 · 共 2 源（3 候选）')
  })
  it('counts_slow_source_with_two_candidates_once', async () => {
    expect(await counts([result('fast', 300, ['a']), result('slow', 1500, ['a', 'b'])]), 'OPT17_SOURCE_COUNTS: slow and total use source units')
      .toBe('快 1 · 慢 1 · 共 2 源（3 候选）')
  })
  it('retains_one_candidate_per_source_and_threshold', async () => {
    expect(await counts([result('fast', 1499, ['a']), result('slow', 1500, ['a'])]))
      .toBe('快 1 · 慢 1 · 共 2 源')
  })
})
