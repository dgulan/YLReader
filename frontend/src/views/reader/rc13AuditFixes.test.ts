import 'fake-indexeddb/auto'
import { createApp, h, type App } from 'vue'
import { createPinia, disposePinia, type Pinia } from 'pinia'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { ApiError, setSession, type Model } from '@/api/client'
import { api } from '@/api/reader'
import { bookKey, chapterContext, contentRulesVersion, db, putChapter } from '@/db/chapters'
import ReaderView from './ReaderView.vue'
import SourceSwitcher from './SourceSwitcher.vue'

const owner = 'rc13-audit', id = 'audit-book', source = 'audit-source', key = bookKey(owner, id)
const mkChapter = (index: number, title: string, url: string): Model<'Chapter'> => ({
  id: index + 1,
  chapter_index: index,
  sort_order: index,
  title,
  normalized_title: title,
  url,
  word_count: 12,
  is_volume: false,
  is_overridden: false,
})
const base: Model<'Progress'> = { book_id: id, chapter_index: 0, char_offset: 0, chapter_ratio: 0, version: 3 }
const visible = vi.hoisted(() => ({ offset: 0 }))
vi.mock('./position', async original => ({ ...await original<typeof import('./position')>(), visibleOffset: () => visible.offset }))

let app: App | undefined, host: HTMLDivElement | undefined, pinia: Pinia | undefined
afterEach(() => {
  app?.unmount(); app = undefined
  if (pinia) disposePinia(pinia); pinia = undefined
  host?.remove(); host = undefined
  setSession(null)
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

function prepareDOM() {
  for (const name of ['showModal', 'close'] as const) {
    if (!HTMLDialogElement.prototype[name]) {
      Object.defineProperty(HTMLDialogElement.prototype, name, {
        configurable: true,
        value(this: HTMLDialogElement) { this.open = name === 'showModal' },
      })
    }
  }
  if (!Range.prototype.getBoundingClientRect) {
    Object.defineProperty(Range.prototype, 'getBoundingClientRect', {
      configurable: true,
      value: () => new DOMRect(0, 100, 1, 1),
    })
  }
}

async function mountReader(items: Model<'Chapter'>[], rules: Model<'ReplaceRule'>[] = []) {
  prepareDOM()
  visible.offset = 0
  setSession({ user: { id: owner, username: owner, role: 'user', created_at: '' } })
  vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unexpected fetch'))))
  vi.spyOn(api, 'settings').mockResolvedValue({})
  vi.spyOn(api, 'replaceRules').mockResolvedValue(rules)
  vi.spyOn(api, 'book').mockResolvedValue({
    id, name: '审计测试书', book_type: 'online', status: 'unknown',
    active_source_id: source, total_chapters: items.length, version: 1,
  } as Model<'Book'>)
  vi.spyOn(api, 'chapters').mockResolvedValue({ book_id: id, source_id: source, total: items.length, items })
  const content = vi.spyOn(api, 'content').mockImplementation(async (_book, n) => {
    const ch = items.find(c => c.chapter_index === n) ?? mkChapter(n, `第${n + 1}章`, `https://fixture.invalid/${n}`)
    return {
      chapter: ch,
      source_id: source,
      cached: false,
      is_overridden: false,
      word_count: 12,
      content: `正文-${ch.title}-足够用于偏移验证`,
      prev_chapter_index: n > 0 ? n - 1 : null,
      next_chapter_index: n + 1 < items.length ? n + 1 : null,
    }
  })
  vi.spyOn(api, 'progress').mockResolvedValue(base)
  const save = vi.spyOn(api, 'saveProgress').mockImplementation(async (_book, data, version) => ({ ...base, ...data, version: version + 1 }) as Model<'Progress'>)

  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/reader/:bookId', component: ReaderView },
      { path: '/bookshelf', component: { render: () => h('div') } },
    ],
  })
  await router.push('/reader/' + id)
  host = document.createElement('div'); document.body.append(host); pinia = createPinia()
  app = createApp({ render: () => h(RouterView) }); app.use(pinia).use(router).mount(host)
  return { save, content, router }
}

describe('P1-01: offline draft chapter identity under TOC reorder', () => {
  it('relocates uniquely when TOC reorders A,B,C -> A,C,B while server progress version stays unchanged', async () => {
    await Promise.all([db.books.clear(), db.chapters.clear(), db.positions.clear(), db.preferences.clear()])
    // Device A offline draft was on chapter B (index 1, url /b) while server remained on A (index 0, version 3)
    await db.positions.put({
      key,
      owner,
      base,
      index: 1,
      offset: 6,
      dirty: true,
      writer: 'offline-tab',
      chapter: { sourceId: source, url: 'https://fixture.invalid/b', title: 'B章', normalizedTitle: 'B章' },
    })
    // Device B refreshed TOC to A, C, B; version of progress on A stayed 3
    const reordered = [
      mkChapter(0, 'A章', 'https://fixture.invalid/a'),
      mkChapter(1, 'C章', 'https://fixture.invalid/c'),
      mkChapter(2, 'B章', 'https://fixture.invalid/b'),
    ]
    const { save } = await mountReader(reordered)
    await vi.waitFor(() => expect(host!.textContent).toContain('正文-B章'))
    await vi.waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(save.mock.calls[0]![1]).toMatchObject({ chapter_index: 2, char_offset: 6 })
  })

  it('pauses auto-sync when TOC reorder removes the draft chapter URL instead of syncing onto wrong chapter', async () => {
    await Promise.all([db.books.clear(), db.chapters.clear(), db.positions.clear(), db.preferences.clear()])
    await db.positions.put({
      key,
      owner,
      base,
      index: 1,
      offset: 6,
      dirty: true,
      writer: 'offline-tab',
      chapter: { sourceId: source, url: 'https://fixture.invalid/removed-b', title: 'B章', normalizedTitle: 'B章' },
    })
    const reordered = [
      mkChapter(0, 'A章', 'https://fixture.invalid/a'),
      mkChapter(1, 'C章', 'https://fixture.invalid/c'),
      mkChapter(2, 'D章', 'https://fixture.invalid/d'),
    ]
    const { save } = await mountReader(reordered)
    await vi.waitFor(() => expect(host!.textContent).toContain('已暂停自动同步'))
    expect(save).not.toHaveBeenCalled()
    expect(host!.textContent).not.toContain('正文-C章')
  })
})

describe('P2-03: cross-device replace-rule change invalidates cached content online while keeping offline cache', () => {
  const ruleV1: Model<'ReplaceRule'> = {
    id: 'rule-1', name: '净化1', group_name: '默认', pattern: '广告1', replacement: '',
    scope: 'content', is_enabled: true, order_index: 0, created_at: '', updated_at: '',
  }
  const ruleV2: Model<'ReplaceRule'> = {
    ...ruleV1, pattern: '广告2',
  }

  it('bypasses stale local cached chapter when online replace rules fingerprint changed', async () => {
    await Promise.all([db.books.clear(), db.chapters.clear(), db.positions.clear(), db.preferences.clear()])
    const items = [mkChapter(0, 'A章', 'https://fixture.invalid/a')]
    const book = {
      id, name: '审计测试书', book_type: 'online', status: 'unknown',
      active_source_id: source, total_chapters: 1, version: 1,
    } as Model<'Book'>
    const v1 = contentRulesVersion([ruleV1])
    await db.books.put({ key, owner, book, toc: { book_id: id, source_id: source, total: 1, items }, rulesVersion: v1 })
    await putChapter(owner, id, 0, chapterContext(book, v1), {
      chapter: items[0]!, source_id: source, cached: false, is_overridden: false,
      word_count: 6, content: '旧规则正文', prev_chapter_index: null, next_chapter_index: null,
    })

    const { content } = await mountReader(items, [ruleV2])
    await vi.waitFor(() => expect(host!.textContent).toContain('正文-A章'))
    expect(content).toHaveBeenCalledTimes(1)
  })

  it('reuses locally cached chapter when offline using cached rulesVersion', async () => {
    await Promise.all([db.books.clear(), db.chapters.clear(), db.positions.clear(), db.preferences.clear()])
    prepareDOM()
    visible.offset = 0
    setSession({ user: { id: owner, username: owner, role: 'user', created_at: '' } })
    const items = [mkChapter(0, 'A章', 'https://fixture.invalid/a')]
    const book = {
      id, name: '审计测试书', book_type: 'online', status: 'unknown',
      active_source_id: source, total_chapters: 1, version: 1,
    } as Model<'Book'>
    const v1 = contentRulesVersion([ruleV1])
    await db.books.put({ key, owner, book, toc: { book_id: id, source_id: source, total: 1, items }, rulesVersion: v1 })
    await db.positions.put({ key, owner, base, index: 0, offset: 0, dirty: false })
    await putChapter(owner, id, 0, chapterContext(book, v1), {
      chapter: items[0]!, source_id: source, cached: false, is_overridden: false,
      word_count: 6, content: '离线缓存正文', prev_chapter_index: null, next_chapter_index: null,
    })

    vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new TypeError('offline'))))
    vi.spyOn(api, 'settings').mockRejectedValue(new TypeError('offline'))
    vi.spyOn(api, 'book').mockRejectedValue(new TypeError('offline'))
    vi.spyOn(api, 'chapters').mockRejectedValue(new TypeError('offline'))
    vi.spyOn(api, 'progress').mockRejectedValue(new TypeError('offline'))
    vi.spyOn(api, 'replaceRules').mockRejectedValue(new TypeError('offline'))
    vi.spyOn(api, 'content').mockRejectedValue(new TypeError('offline'))

    const router = createRouter({
      history: createMemoryHistory(),
      routes: [{ path: '/reader/:bookId', component: ReaderView }],
    })
    await router.push('/reader/' + id)
    host = document.createElement('div'); document.body.append(host); pinia = createPinia()
    app = createApp({ render: () => h(RouterView) }); app.use(pinia).use(router).mount(host)
    await vi.waitFor(() => expect(host!.textContent).toContain('离线缓存正文'))
  })
})

describe('P2-02: SourceSwitcher sends expected_progress_version and handles server 409 progress_conflict', () => {
  it('passes preview progress version to switchSource and prompts re-preview on 409 progress_conflict', async () => {
    prepareDOM()
    setSession({ user: { id: owner, username: owner, role: 'user', created_at: '' } })
    vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unexpected fetch'))))
    vi.spyOn(api, 'mappings').mockResolvedValue([
      { id: 'm1', book_id: id, source_id: source, source_name: '源1', book_url: 'https://a.invalid/1', sync_status: 'active' } as Model<'BookSourceMapping'>,
      { id: 'm2', book_id: id, source_id: 'target-src', source_name: '源2', book_url: 'https://b.invalid/2', sync_status: 'pending' } as Model<'BookSourceMapping'>,
    ])
    vi.spyOn(api, 'progress').mockResolvedValue({ ...base, version: 7 })
    vi.spyOn(api, 'chapters').mockResolvedValue({ book_id: id, source_id: 'target-src', total: 10, items: [] })
    const sw = vi.spyOn(api, 'switchSource')
      .mockResolvedValueOnce({ book_id: id, source_id: 'target-src', strategy: 'exact', confidence: 1, chapter_index: 2, chapter_ratio: 0, dry_run: true, total_chapters: 10, chapter_title: '第二章' })
      .mockRejectedValueOnce(new ApiError(409, 'progress_conflict', null))

    let exposed: { open(): Promise<void> } | undefined
    host = document.createElement('div'); document.body.append(host)
    app = createApp({
      render: () => h(SourceSwitcher, {
        ref: (el: unknown) => { exposed = el as { open(): Promise<void> } },
        bookId: id,
        activeSource: source,
        activeBookUrl: 'https://a.invalid/1',
      }),
    })
    app.mount(host)
    await exposed!.open()
    await vi.waitFor(() => expect(host!.textContent).toContain('源2'))

    const row = [...host!.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent?.includes('源2'))!
    row.click()
    await vi.waitFor(() => expect(host!.textContent).toContain('确认切换并清除单章覆盖'))

    const confirmBtn = [...host!.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent?.trim() === '确认切换并清除单章覆盖')!
    confirmBtn.click()
    await vi.waitFor(() => expect(sw).toHaveBeenCalledTimes(2))
    expect(sw.mock.calls[1]![1]).toMatchObject({
      source_id: 'target-src',
      book_url: 'https://b.invalid/2',
      dry_run: false,
      expected_progress_version: 7,
    })
    await vi.waitFor(() => expect(host!.textContent).toContain('阅读进度已更新，请关闭后重新预览'))
  })
})
