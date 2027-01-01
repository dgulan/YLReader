import 'fake-indexeddb/auto'
import { createApp, h, nextTick } from 'vue'
import { createPinia } from 'pinia'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { api } from '@/api/reader'
import { setSession, type Model } from '@/api/client'
import { db } from '@/db/chapters'
import ReaderView from './ReaderView.vue'

const owner = 'reselect-owner'
const bookId = '24a2019e-5c4b-47af-8052-262be0cba5bf'
const sourceSudugu = 'b803cd3a-d795-4712-b7c4-6e186ff900f8'
const bookUrl = 'https://www.sudugu520.com/426/'

let app: ReturnType<typeof createApp> | undefined
let host: HTMLDivElement | undefined

afterEach(async () => {
  app?.unmount()
  app = undefined
  host?.remove()
  host = undefined
  setSession(null)
  vi.restoreAllMocks()
  await Promise.all([
    db.books.clear(),
    db.chapters.clear(),
    db.positions.clear(),
    db.preferences.clear(),
    db.preferenceProtections.clear(),
  ])
})

function prepareDOM() {
  Object.defineProperty(window, 'matchMedia', {
    configurable: true,
    value: () => ({ matches: false, addEventListener: vi.fn(), removeEventListener: vi.fn() }),
  })
  document.createRange = () => ({
    setStart: () => {},
    collapse: () => {},
    getBoundingClientRect: () => ({ top: 0 }),
  }) as unknown as Range
  for (const name of ['showModal', 'close'] as const) {
    Object.defineProperty(HTMLDialogElement.prototype, name, {
      configurable: true,
      writable: true,
      value(this: HTMLDialogElement) {
        const wasOpen = this.open
        this.open = name === 'showModal'
        if (name === 'close' && wasOpen) this.dispatchEvent(new Event('close'))
      },
    })
  }
  window.requestAnimationFrame = (cb: FrameRequestCallback) => { cb(0); return 1 }
}

describe('Discovery reselect -> ReaderView -> SourceSwitcher end-to-end recovery', () => {
  it('opens SourceSwitcher directly with preselected preview without showing no_matching_source error, then resumes reading after confirmation', async () => {
    prepareDOM()
    setSession({
      access_token: 'fixture-token',
      user: { id: owner, username: owner, role: 'user', created_at: '' },
    })

    let switched = false
    const orphanBook = {
      id: bookId,
      name: '从金刚功开始肉身成圣',
      author: '作者：不偷半日闲',
      book_type: 'online',
      status: 'unknown',
      active_source_id: null,
      active_book_url: null,
      needs_source: true,
      total_chapters: 650,
      version: 3,
    } as Model<'Book'>
    const activeBook = {
      ...orphanBook,
      active_source_id: sourceSudugu,
      active_book_url: bookUrl,
      needs_source: false,
      total_chapters: 1,
      version: 4,
    } as Model<'Book'>
    const chapter538 = {
      id: 538,
      sort_order: 0,
      chapter_index: 0,
      title: '第538章 动手',
      normalized_title: 'n:538:动手',
      url: 'https://www.sudugu520.com/426/538.html',
      is_volume: false,
      is_overridden: false,
      word_count: 1200,
    } as Model<'Chapter'>

    vi.spyOn(api, 'replaceRules').mockResolvedValue([])
    vi.spyOn(api, 'book').mockImplementation(async () => (switched ? activeBook : orphanBook))
    const chaptersSpy = vi.spyOn(api, 'chapters').mockImplementation(async (_id, _refresh, sourceId) => {
      if (!switched && !sourceId) throw new Error('must not fetch default chapters for needs_source reselect')
      return {
        book_id: bookId,
        source_id: sourceId ?? sourceSudugu,
        total: 1,
        items: [chapter538],
      } as Model<'ChapterList'>
    })
    vi.spyOn(api, 'progress').mockImplementation(async () => ({
      book_id: bookId,
      chapter_index: switched ? 0 : 537,
      char_offset: 0,
      chapter_title: '第538章 动手',
      normalized_title: 'n:538:动手',
      chapter_ratio: 0,
      progress_percent: 0,
      version: switched ? 503 : 502,
      updated_at: '2026-12-30T00:00:00Z',
    } as Model<'Progress'>))
    vi.spyOn(api, 'mappings').mockResolvedValue([{
      id: 'm-sudugu',
      book_id: bookId,
      source_id: sourceSudugu,
      source_name: '速读谷',
      source_host: 'www.sudugu520.com',
      book_url: bookUrl,
      latest_chapter_title: '第651章 现身',
      sync_status: 'pending',
    } as Model<'BookSourceMapping'>])
    const switchSpy = vi.spyOn(api, 'switchSource').mockImplementation(async (_id, data) => {
      if (!data.dry_run) switched = true
      return {
        book_id: bookId,
        source_id: sourceSudugu,
        chapter_index: 0,
        confidence: 1,
        strategy: 'exact',
        dry_run: data.dry_run,
      } as Model<'SwitchSourceResult'>
    })
    vi.spyOn(api, 'content').mockResolvedValue({
      chapter: chapter538,
      source_id: sourceSudugu,
      source_version: 1,
      cached: false,
      is_overridden: false,
      word_count: 16,
      content: '金刚功运转周天，正文恢复正常阅读。',
      next_chapter_index: null,
      prev_chapter_index: null,
    } as Model<'ChapterContent'>)

    const router = createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/bookshelf', component: { render: () => h('div') } },
        { path: '/reader/:bookId', component: ReaderView },
      ],
    })
    await router.push({
      path: `/reader/${bookId}`,
      query: { switch_source: sourceSudugu },
      state: { reselectBookUrl: bookUrl },
    })

    host = document.createElement('div')
    document.body.append(host)
    app = createApp({ render: () => h(RouterView) }).use(createPinia()).use(router)
    app.mount(host)

    // Switcher opens directly with dry_run preview, zero no_matching_source error.
    await vi.waitFor(() => expect(host?.textContent).toContain('确认切换并清除单章覆盖'))
    expect(host.textContent).not.toContain('no_matching_source')
    expect(host.textContent).not.toContain('请求失败')
    expect(router.currentRoute.value.query.switch_source).toBeUndefined()
    expect(chaptersSpy).toHaveBeenCalledWith(bookId, false, sourceSudugu, expect.any(AbortSignal))
    expect(switchSpy).toHaveBeenCalledTimes(1)
    expect(switchSpy.mock.calls[0]?.[1]).toEqual({
      source_id: sourceSudugu,
      book_url: bookUrl,
      dry_run: true,
    })

    // User confirms switch -> formal commit with expected_progress_version -> resumes reading body.
    const confirmBtn = [...host.querySelectorAll<HTMLButtonElement>('button')]
      .find(b => b.textContent?.includes('确认切换并清除单章覆盖'))!
    confirmBtn.click()

    await vi.waitFor(() => expect(host?.textContent).toContain('金刚功运转周天，正文恢复正常阅读。'))
    expect(switchSpy).toHaveBeenCalledTimes(2)
    expect(switchSpy.mock.calls[1]?.[1]).toEqual({
      source_id: sourceSudugu,
      book_url: bookUrl,
      dry_run: false,
      expected_progress_version: 502,
    })
    expect(host.querySelector('dialog.switch-dialog')?.hasAttribute('open')).toBe(false)
    await nextTick()
  })

  it('NEW-11 blocks automatic and manual source reselect while an unsynced dirty local draft exists, until explicitly discarded', async () => {
    prepareDOM()
    setSession({
      access_token: 'fixture-token',
      user: { id: owner, username: owner, role: 'user', created_at: '' },
    })

    const draftKey = `${owner}:${bookId}`
    await db.positions.put({
      key: draftKey,
      owner,
      base: {
        book_id: bookId,
        chapter_index: 537,
        char_offset: 0,
        chapter_title: '第538章 动手',
        normalized_title: 'n:538:动手',
        chapter_ratio: 0,
        progress_percent: 0,
        version: 502,
        updated_at: '2026-12-30T00:00:00Z',
      } as Model<'Progress'>,
      index: 538,
      offset: 25,
      dirty: true,
      writer: 'prior-tab',
      chapter: {
        sourceId: 'old-deleted-source',
        url: 'https://old.fixture.invalid/539',
        title: '第539章 未同步草稿',
        normalizedTitle: 'n:539:未同步草稿',
      },
    })

    const orphanBook = {
      id: bookId,
      name: '从金刚功开始肉身成圣',
      author: '作者：不偷半日闲',
      book_type: 'online',
      status: 'unknown',
      active_source_id: null,
      active_book_url: null,
      needs_source: true,
      total_chapters: 650,
      version: 3,
    } as Model<'Book'>

    vi.spyOn(api, 'replaceRules').mockResolvedValue([])
    vi.spyOn(api, 'book').mockResolvedValue(orphanBook)
    vi.spyOn(api, 'mappings').mockResolvedValue([{
      id: 'm-sudugu',
      book_id: bookId,
      source_id: sourceSudugu,
      source_name: '速读谷',
      source_host: 'www.sudugu520.com',
      book_url: bookUrl,
      sync_status: 'pending',
    } as Model<'BookSourceMapping'>])
    vi.spyOn(api, 'progress').mockResolvedValue({
      book_id: bookId,
      chapter_index: 537,
      char_offset: 0,
      chapter_title: '第538章 动手',
      normalized_title: 'n:538:动手',
      chapter_ratio: 0,
      progress_percent: 0,
      version: 502,
      updated_at: '2026-12-30T00:00:00Z',
    } as Model<'Progress'>)
    const chaptersSpy = vi.spyOn(api, 'chapters').mockResolvedValue({
      book_id: bookId,
      source_id: sourceSudugu,
      total: 1,
      items: [],
    } as Model<'ChapterList'>)
    const switchSpy = vi.spyOn(api, 'switchSource').mockResolvedValue({
      book_id: bookId,
      source_id: sourceSudugu,
      chapter_index: 0,
      confidence: 1,
      strategy: 'exact',
      dry_run: true,
    } as Model<'SwitchSourceResult'>)

    const router = createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/bookshelf', component: { render: () => h('div') } },
        { path: '/reader/:bookId', component: ReaderView },
      ],
    })
    await router.push({
      path: `/reader/${bookId}`,
      query: { switch_source: sourceSudugu },
      state: { reselectBookUrl: bookUrl },
    })

    host = document.createElement('div')
    document.body.append(host)
    app = createApp({ render: () => h(RouterView) }).use(createPinia()).use(router)
    app.mount(host)

    await vi.waitFor(() => expect(host?.textContent).toContain('未同步的离线阅读草稿'))
    expect(host.textContent).toContain('第 539 章')
    expect(host.textContent).toContain('偏移 25')
    expect(host.querySelector('dialog.switch-dialog')?.hasAttribute('open')).toBe(false)
    expect(switchSpy).not.toHaveBeenCalled()
    expect(chaptersSpy).not.toHaveBeenCalled()

    // Draft in IndexedDB remains preserved while blocked; manual "选择书源" button stays disabled.
    const keptDraft = await db.positions.get(draftKey)
    expect(keptDraft?.dirty).toBe(true)
    expect(keptDraft?.offset).toBe(25)
    const selectBtn = [...host.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent?.trim() === '选择书源')!
    expect(selectBtn.disabled).toBe(true)

    // Explicit user action discards the local draft and opens preselected preview (still no auto commit).
    const discardBtn = [...host.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent?.includes('放弃本机草稿并继续选源'))!
    discardBtn.click()
    await vi.waitFor(() => expect(host?.textContent).toContain('确认切换并清除单章覆盖'))
    expect(await db.positions.get(draftKey)).toBeUndefined()
    expect(switchSpy).toHaveBeenCalledTimes(1)
    expect(switchSpy.mock.calls[0]?.[1]).toEqual({
      source_id: sourceSudugu,
      book_url: bookUrl,
      dry_run: true,
    })
  })

  it('NEW-11-R1 refuses to delete a newer cross-tab dirty draft, displays the latest draft, and only deletes after re-confirming the newer draft', async () => {
    prepareDOM()
    setSession({
      access_token: 'fixture-token',
      user: { id: owner, username: owner, role: 'user', created_at: '' },
    })

    const draftKey = `${owner}:${bookId}`
    const baseProgress = {
      book_id: bookId,
      chapter_index: 537,
      char_offset: 0,
      chapter_title: '第538章 动手',
      normalized_title: 'n:538:动手',
      chapter_ratio: 0,
      progress_percent: 0,
      version: 502,
      updated_at: '2026-12-30T00:00:00Z',
    } as Model<'Progress'>
    await db.positions.put({
      key: draftKey,
      owner,
      base: baseProgress,
      index: 538,
      offset: 25,
      dirty: true,
      writer: 'prior-tab',
      chapter: {
        sourceId: 'old-deleted-source',
        url: 'https://old.fixture.invalid/539',
        title: '第539章 旧草稿',
        normalizedTitle: 'n:539:旧草稿',
      },
    })

    const orphanBook = {
      id: bookId,
      name: '从金刚功开始肉身成圣',
      author: '作者：不偷半日闲',
      book_type: 'online',
      status: 'unknown',
      active_source_id: null,
      active_book_url: null,
      needs_source: true,
      total_chapters: 650,
      version: 3,
    } as Model<'Book'>

    vi.spyOn(api, 'replaceRules').mockResolvedValue([])
    vi.spyOn(api, 'book').mockResolvedValue(orphanBook)
    vi.spyOn(api, 'mappings').mockResolvedValue([{
      id: 'm-sudugu',
      book_id: bookId,
      source_id: sourceSudugu,
      source_name: '速读谷',
      source_host: 'www.sudugu520.com',
      book_url: bookUrl,
      sync_status: 'pending',
    } as Model<'BookSourceMapping'>])
    vi.spyOn(api, 'progress').mockResolvedValue(baseProgress)
    vi.spyOn(api, 'chapters').mockResolvedValue({
      book_id: bookId,
      source_id: sourceSudugu,
      total: 1,
      items: [],
    } as Model<'ChapterList'>)
    const switchSpy = vi.spyOn(api, 'switchSource').mockResolvedValue({
      book_id: bookId,
      source_id: sourceSudugu,
      chapter_index: 0,
      confidence: 1,
      strategy: 'exact',
      dry_run: true,
    } as Model<'SwitchSourceResult'>)

    const router = createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/bookshelf', component: { render: () => h('div') } },
        { path: '/reader/:bookId', component: ReaderView },
      ],
    })
    await router.push({
      path: `/reader/${bookId}`,
      query: { switch_source: sourceSudugu },
      state: { reselectBookUrl: bookUrl },
    })

    host = document.createElement('div')
    document.body.append(host)
    app = createApp({ render: () => h(RouterView) }).use(createPinia()).use(router)
    app.mount(host)

    await vi.waitFor(() => expect(host?.textContent).toContain('偏移 25'))

    // Simulate another tab writing a newer dirty draft before Tab A clicks discard.
    await db.positions.put({
      key: draftKey,
      owner,
      base: baseProgress,
      index: 538,
      offset: 99,
      dirty: true,
      writer: 'newer-tab',
      chapter: {
        sourceId: 'old-deleted-source',
        url: 'https://old.fixture.invalid/539',
        title: '第539章 新草稿',
        normalizedTitle: 'n:539:新草稿',
      },
    })

    const discardBtn = () => [...host!.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent?.includes('放弃本机草稿并继续选源'))!
    discardBtn().click()

    // Newer draft MUST remain intact in IndexedDB, UI refreshes to show offset 99, switcher stays closed.
    await vi.waitFor(() => expect(host?.textContent).toContain('另一标签页已更新本机离线草稿'))
    expect(host.textContent).toContain('偏移 99')
    expect(host.querySelector('dialog.switch-dialog')?.hasAttribute('open')).toBe(false)
    expect(switchSpy).not.toHaveBeenCalled()
    const preserved = await db.positions.get(draftKey)
    expect(preserved?.writer).toBe('newer-tab')
    expect(preserved?.offset).toBe(99)
    expect(preserved?.dirty).toBe(true)

    // After reviewing the updated offset 99 draft, confirming a second time deletes exact match and opens preview.
    discardBtn().click()
    await vi.waitFor(() => expect(host?.textContent).toContain('确认切换并清除单章覆盖'))
    expect(await db.positions.get(draftKey)).toBeUndefined()
    expect(switchSpy).toHaveBeenCalledTimes(1)
  })

  it('NEW-11-R1 preserves an already-synced non-dirty cross-tab position record without deleting it', async () => {
    prepareDOM()
    setSession({
      access_token: 'fixture-token',
      user: { id: owner, username: owner, role: 'user', created_at: '' },
    })

    const draftKey = `${owner}:${bookId}`
    const baseProgress = {
      book_id: bookId,
      chapter_index: 537,
      char_offset: 0,
      chapter_title: '第538章 动手',
      normalized_title: 'n:538:动手',
      chapter_ratio: 0,
      progress_percent: 0,
      version: 502,
      updated_at: '2026-12-30T00:00:00Z',
    } as Model<'Progress'>
    await db.positions.put({
      key: draftKey,
      owner,
      base: baseProgress,
      index: 538,
      offset: 25,
      dirty: true,
      writer: 'prior-tab',
    })

    const orphanBook = {
      id: bookId,
      name: '从金刚功开始肉身成圣',
      author: '作者：不偷半日闲',
      book_type: 'online',
      status: 'unknown',
      active_source_id: null,
      active_book_url: null,
      needs_source: true,
      total_chapters: 650,
      version: 3,
    } as Model<'Book'>

    vi.spyOn(api, 'replaceRules').mockResolvedValue([])
    vi.spyOn(api, 'book').mockResolvedValue(orphanBook)
    vi.spyOn(api, 'mappings').mockResolvedValue([{
      id: 'm-sudugu',
      book_id: bookId,
      source_id: sourceSudugu,
      source_name: '速读谷',
      source_host: 'www.sudugu520.com',
      book_url: bookUrl,
      sync_status: 'pending',
    } as Model<'BookSourceMapping'>])
    vi.spyOn(api, 'progress').mockResolvedValue({ ...baseProgress, version: 503 } as Model<'Progress'>)
    vi.spyOn(api, 'chapters').mockResolvedValue({
      book_id: bookId,
      source_id: sourceSudugu,
      total: 1,
      items: [],
    } as Model<'ChapterList'>)
    vi.spyOn(api, 'switchSource').mockResolvedValue({
      book_id: bookId,
      source_id: sourceSudugu,
      chapter_index: 0,
      confidence: 1,
      strategy: 'exact',
      dry_run: true,
    } as Model<'SwitchSourceResult'>)

    const router = createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/bookshelf', component: { render: () => h('div') } },
        { path: '/reader/:bookId', component: ReaderView },
      ],
    })
    await router.push({
      path: `/reader/${bookId}`,
      query: { switch_source: sourceSudugu },
      state: { reselectBookUrl: bookUrl },
    })

    host = document.createElement('div')
    document.body.append(host)
    app = createApp({ render: () => h(RouterView) }).use(createPinia()).use(router)
    app.mount(host)

    await vi.waitFor(() => expect(host?.textContent).toContain('偏移 25'))

    // Another tab synced the position cleanly (dirty: false).
    await db.positions.put({
      key: draftKey,
      owner,
      base: { ...baseProgress, version: 503 },
      index: 538,
      offset: 40,
      dirty: false,
      writer: 'synced-tab',
    })

    const discardBtn = [...host.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent?.includes('放弃本机草稿并继续选源'))!
    discardBtn.click()

    await vi.waitFor(() => expect(host?.textContent).toContain('确认切换并清除单章覆盖'))
    const keptClean = await db.positions.get(draftKey)
    expect(keptClean?.dirty).toBe(false)
    expect(keptClean?.writer).toBe('synced-tab')
    expect(keptClean?.offset).toBe(40)
  })
})
