import { createApp, h, nextTick, ref, type App } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { api } from '@/api/reader'
import { setSession, type Model } from '@/api/client'
import SourceSwitcher from './SourceSwitcher.vue'

let app: App | undefined
let host: HTMLDivElement | undefined
async function open(currentTitle: string, newerTitle: string, decoyTitle: string) {
  setSession({ access_token: 'fixture-a', refresh_token: 'fixture-r', token_type: 'Bearer', expires_in: 600,
    user: { id: 'fixture-owner', username: 'reader', role: 'user', token_version: 1, created_at: '' } })
  vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unexpected fetch'))))
  for (const name of ['showModal', 'close'] as const) {
    if (!HTMLDialogElement.prototype[name]) Object.defineProperty(HTMLDialogElement.prototype, name, { configurable: true, value() {} })
    vi.spyOn(HTMLDialogElement.prototype, name).mockImplementation(function (this: HTMLDialogElement) { this.open = name === 'showModal' })
  }
  const row = (id: string, name: string, title: string, total: number, status: 'active' | 'pending') =>
    ({ id, book_id: 'fixture-book', source_id: id, source_name: name, book_url: 'https://switch-ranking.fixture.invalid/' + id,
      sync_status: status, latest_chapter_title: title, total_chapters: total } as Model<'BookSourceMapping'>)
  vi.spyOn(api, 'mappings').mockResolvedValue([
    row('active', '现用源', currentTitle, 20, 'active'),
    row('newer', '候选源', newerTitle, 40, 'pending'),
    row('decoy', '干扰源', decoyTitle, 30, 'pending'),
  ])
  vi.spyOn(api, 'progress').mockResolvedValue({ book_id: 'fixture-book', chapter_index: 0, chapter_ratio: 0, char_offset: 0, version: 1 })
  const view = ref<InstanceType<typeof SourceSwitcher>>()
  host = document.createElement('div')
  document.body.append(host)
  app = createApp({ render: () => h(SourceSwitcher, {
    ref: view, bookId: 'fixture-book', bookName: '阅读样书', activeSource: 'active',
    activeBookUrl: 'https://switch-ranking.fixture.invalid/active',
  }) })
  app.mount(host)
  await view.value!.open()
  await nextTick()
  const latest = [...host.querySelectorAll('button')].find(b => b.textContent?.trim() === '最新')
  expect(latest).toBeDefined()
  latest!.click()
  await nextTick()
  return {
    first: host.querySelector('.source-name')?.textContent,
    newest: host.querySelector('.newest')?.closest('.source-primary')?.querySelector('.source-name')?.textContent,
    chapter: host.querySelector('.source-chapter')?.textContent,
  }
}
afterEach(() => {
  app?.unmount(); host?.remove(); app = undefined; host = undefined
  setSession(null); vi.unstubAllGlobals(); vi.restoreAllMocks()
})
describe('TestOPT17SourceSwitcherPaddedTitles', () => {
  it('ranks_a_numbered_title_with_leading_indentation', async () => {
    const padded = '　 第99章 回信'
    expect(await open('第50章', padded, '第70章 雨'), 'OPT17_PADDED_LATEST: chapter indentation is presentation only').toEqual({
      first: '候选源', newest: '候选源', chapter: padded,
    })
  })
  it('does_not_treat_topic_prose_as_an_episode', async () => {
    expect(await open('第50章', '第65話：重逢', '　 第999话题 不应参与排名')).toEqual({
      first: '候选源', newest: '候选源', chapter: '第65話：重逢',
    })
  })
  it('preserves_fallback_to_count_for_unnumbered_titles', async () => {
    expect(await open('序', '　尾声', '杂篇')).toEqual({
      first: '候选源', newest: '候选源', chapter: '　尾声',
    })
  })
})
