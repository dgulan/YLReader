import { createApp, h, nextTick, ref, type App } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError, setSession, type Model } from '@/api/client'
import { api } from '@/api/reader'
import SourceSwitcher from './SourceSwitcher.vue'

let app: App | undefined
let host: HTMLDivElement

function login(id: string, suffix = '1') {
  setSession({
    access_token: `synthetic-a-${id}-${suffix}`,
    refresh_token: `synthetic-r-${id}-${suffix}`,
    token_type: 'Bearer',
    expires_in: 900,
    user: { id, username: id, role: 'user', token_version: 1, created_at: '' },
  })
}

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason: unknown) => void
  const promise = new Promise<T>((ok, fail) => { resolve = ok; reject = fail })
  return { promise, resolve, reject }
}

const buttonByText = (text: string) =>
  [...host.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent?.trim() === text)

async function settle() {
  await Promise.resolve()
  await new Promise(resolve => setTimeout(resolve, 0))
  await nextTick()
}

beforeEach(() => {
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
  login('owner-a', 's1')
  host = document.createElement('div')
  document.body.append(host)
  vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unconfigured synthetic fetch'))))
})

afterEach(() => {
  app?.unmount()
  app = undefined
  host.remove()
  setSession(null)
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

function mountSwitcher(props: Record<string, unknown> = {}) {
  const child = ref<InstanceType<typeof SourceSwitcher>>()
  const switched = vi.fn()
  app = createApp({
    render: () => h(SourceSwitcher, {
      bookId: 'book-r1',
      activeSource: 'src-active',
      activeBookUrl: 'https://active.fixture.invalid/book/main',
      bookName: '沧海长歌',
      bookAuthor: '作者甲',
      onSwitched: switched,
      ref: child,
      ...props,
    }),
  })
  app.mount(host)
  return { child, switched }
}

describe('AUD-W30-01 SourceSwitcher multi-URL identity and explicit book_url contract', () => {
  it('passes explicit frozen book_url on both dry_run preview and commit, checks progress version, and surfaces 409/422 errors without emitting switched', async () => {
    vi.spyOn(api, 'mappings').mockResolvedValue([
      {
        id: 'm-active',
        book_id: 'book-r1',
        source_id: 'src-active',
        source_name: '当前主源',
        book_url: 'https://active.fixture.invalid/book/main',
        sync_status: 'active',
      } as Model<'BookSourceMapping'>,
      {
        id: 'm-single',
        book_id: 'book-r1',
        source_id: 'src-single',
        source_name: '单址备源',
        source_host: 'single.fixture.invalid',
        book_url: 'https://single.fixture.invalid/book/42',
        sync_status: 'pending',
      } as Model<'BookSourceMapping'>,
    ])
    const progressSpy = vi.spyOn(api, 'progress').mockResolvedValue({ version: 5 } as Model<'Progress'>)
    const chaptersSpy = vi.spyOn(api, 'chapters').mockResolvedValue({} as Model<'ChapterList'>)
    const switchSpy = vi.spyOn(api, 'switchSource')
      .mockResolvedValueOnce({ source_id: 'src-single', chapter_index: 3, confidence: 0.9, strategy: 'exact', dry_run: true } as Model<'SwitchSourceResult'>)
      .mockRejectedValueOnce(new ApiError(422, 'relocation_failed', null))
      .mockResolvedValueOnce({ source_id: 'src-single', chapter_index: 3, confidence: 0.9, strategy: 'exact', dry_run: true } as Model<'SwitchSourceResult'>)
      .mockResolvedValueOnce({ source_id: 'src-single', chapter_index: 3, confidence: 0.9, strategy: 'exact', dry_run: false } as Model<'SwitchSourceResult'>)

    const { child, switched } = mountSwitcher()
    await child.value!.open()
    await nextTick()

    const singleRow = [...host.querySelectorAll<HTMLButtonElement>('button[data-row]')].find(r => r.textContent?.includes('单址备源'))!
    singleRow.click()
    await vi.waitFor(() => expect(buttonByText('确认切换并清除单章覆盖')).toBeDefined())

    expect(chaptersSpy).toHaveBeenCalledWith('book-r1', false, 'src-single', expect.any(AbortSignal))
    expect(switchSpy.mock.calls[0]![1]).toEqual({
      source_id: 'src-single',
      book_url: 'https://single.fixture.invalid/book/42',
      dry_run: true,
    })

    // Version changed before commit -> refuses commit and clears preview
    progressSpy.mockResolvedValueOnce({ version: 6 } as Model<'Progress'>)
    buttonByText('确认切换并清除单章覆盖')!.click()
    await vi.waitFor(() => expect(host.querySelector('[role="alert"]')?.textContent ?? '').toContain('阅读进度已更新'))
    expect(switchSpy).toHaveBeenCalledTimes(1)
    expect(switched).not.toHaveBeenCalled()

    // Preview 422 failure -> surfaced cleanly
    singleRow.click()
    await vi.waitFor(() => expect(host.querySelector('[role="alert"]')?.textContent ?? '').toContain('目标源目录为空或无法定位'))
    expect(switchSpy.mock.calls[1]![1]).toEqual({
      source_id: 'src-single',
      book_url: 'https://single.fixture.invalid/book/42',
      dry_run: true,
    })

    // Clean preview + commit -> exact frozen book_url passed on BOTH calls, commit executes once
    singleRow.click()
    await vi.waitFor(() => expect(buttonByText('确认切换并清除单章覆盖')).toBeDefined())
    progressSpy.mockResolvedValueOnce({ version: 5 } as Model<'Progress'>)
    buttonByText('确认切换并清除单章覆盖')!.click()
    await vi.waitFor(() => expect(switched).toHaveBeenCalledTimes(1))
    expect(switchSpy.mock.calls[3]![1]).toEqual({
      source_id: 'src-single',
      book_url: 'https://single.fixture.invalid/book/42',
      dry_run: false,
      expected_progress_version: 5,
    })
  })

  it('distinguishes same-source multi-URL bound mappings safely without exposing credentials/query tokens and blocks ambiguous preview/commit', async () => {
    vi.spyOn(api, 'mappings').mockResolvedValue([
      {
        id: 'm-dup-a',
        book_id: 'book-r1',
        source_id: 'src-dup',
        source_name: '双址同源',
        source_host: 'dup.fixture.invalid',
        book_url: 'https://user:secretpass@dup.fixture.invalid/book/alpha?token=tok123#fragA',
        latest_chapter_title: '第10章 甲版',
        sync_status: 'pending',
      } as Model<'BookSourceMapping'>,
      {
        id: 'm-dup-b',
        book_id: 'book-r1',
        source_id: 'src-dup',
        source_name: '双址同源',
        source_host: 'dup.fixture.invalid',
        book_url: 'https://dup.fixture.invalid/book/beta?auth=secret456',
        latest_chapter_title: '第12章 乙版',
        sync_status: 'pending',
      } as Model<'BookSourceMapping'>,
    ])
    vi.spyOn(api, 'progress').mockResolvedValue({ version: 2 } as Model<'Progress'>)
    const addSpy = vi.spyOn(api, 'addMapping')
    const chaptersSpy = vi.spyOn(api, 'chapters')
    const switchSpy = vi.spyOn(api, 'switchSource')

    const { child } = mountSwitcher({ activeSource: undefined, activeBookUrl: undefined })
    await child.value!.open()
    await nextTick()

    const rows = [...host.querySelectorAll<HTMLButtonElement>('button[data-row]')]
    expect(rows).toHaveLength(2)

    // Both A and B visibly distinguished by safe path hints; ZERO credentials/query/hash leaked!
    expect(rows[0]!.textContent).toContain('/book/alpha')
    expect(rows[1]!.textContent).toContain('/book/beta')
    expect(host.textContent).not.toContain('secretpass')
    expect(host.textContent).not.toContain('tok123')
    expect(host.textContent).not.toContain('secret456')
    expect(host.textContent).not.toContain('fragA')

    // Count distinguishes unique source vs candidate rows
    expect(host.querySelector('.source-counts')?.textContent).toContain('共 1 源（2 候选）')

    // Explicit restriction explanation shown and ambiguous multi-URL rows disabled (cannot fall back to wrong default mapping)
    expect(host.textContent).toContain('同源多址受限')
    expect(rows[0]!.disabled).toBe(true)
    expect(rows[1]!.disabled).toBe(true)
    rows[1]!.click()
    await settle()
    expect(addSpy).not.toHaveBeenCalled()
    expect(chaptersSpy).not.toHaveBeenCalled()
    expect(switchSpy).not.toHaveBeenCalled()
  })

  it('never lets a different URL of activeSource masquerade as activeMapping and blocks unbound same-source multi-URL without stray addMapping', async () => {
    vi.spyOn(api, 'mappings').mockResolvedValue([
      {
        id: 'm-other-url',
        book_id: 'book-r1',
        source_id: 'src-active',
        source_name: '同源另一书址',
        source_host: 'active.fixture.invalid',
        book_url: 'https://active.fixture.invalid/book/other-edition',
        sync_status: 'pending',
      } as Model<'BookSourceMapping'>,
    ])
    vi.spyOn(api, 'source').mockResolvedValue({
      id: 'src-active',
      book_source_name: '真实主源名',
      book_source_url: 'https://active.fixture.invalid',
    } as Model<'Source'>)
    vi.spyOn(api, 'progress').mockResolvedValue({ version: 2 } as Model<'Progress'>)
    const addSpy = vi.spyOn(api, 'addMapping')
    const switchSpy = vi.spyOn(api, 'switchSource')

    let streamCtrl!: ReadableStreamDefaultController<Uint8Array>
    const body = new ReadableStream<Uint8Array>({ start(c) { streamCtrl = c } })
    vi.stubGlobal('fetch', vi.fn(async () => new Response(body, { status: 200, headers: { 'Content-Type': 'application/x-ndjson' } })))

    const { child } = mountSwitcher()
    await child.value!.open()
    await nextTick()

    const initialRows = [...host.querySelectorAll<HTMLButtonElement>('button[data-row]')]
    expect(initialRows).toHaveLength(2)
    // Row 0 is the exact activeBookUrl; Row 1 (other-edition) MUST NOT masquerade as current source!
    expect(initialRows[0]!.textContent).toContain('当前源')
    expect(initialRows[0]!.textContent).toContain('/book/main')
    expect(initialRows[1]!.textContent).not.toContain('当前源')
    expect(initialRows[1]!.textContent).toContain('/book/other-edition')
    expect(initialRows[1]!.disabled).toBe(true)

    // Streaming search finds two distinct URLs for unbound source 'src-multi' -> zero auto addMapping, both restricted
    buttonByText('刷新书源')!.click()
    await vi.waitFor(() => expect(streamCtrl).toBeDefined())
    const groupMulti = {
      source_id: 'src-multi',
      source_name: '搜索多址源',
      source_host: 'multi.fixture.invalid',
      elapsed_ms: 200,
      items: [
        { source_id: 'src-multi', book_url: 'https://multi.fixture.invalid/read/v1', name: '沧海长歌', author: '作者甲', latest_chapter: '第5章' },
        { source_id: 'src-multi', book_url: 'https://multi.fixture.invalid/read/v2', name: '沧海长歌', author: '作者甲', latest_chapter: '第8章' },
      ],
    }
    const enc = new TextEncoder()
    streamCtrl.enqueue(enc.encode(JSON.stringify({ type: 'group', group: groupMulti }) + '\n'))
    streamCtrl.enqueue(enc.encode(JSON.stringify({ type: 'done', result: { keyword: '沧海长歌', total: 2, groups: [groupMulti], failures: [] } }) + '\n'))
    streamCtrl.close()

    await vi.waitFor(() => expect(host.textContent).toContain('/read/v2'))
    expect(addSpy).not.toHaveBeenCalled()
    const multiRows = [...host.querySelectorAll<HTMLButtonElement>('button[data-row]')].filter(r => r.textContent?.includes('搜索多址源'))
    expect(multiRows).toHaveLength(2)
    expect(multiRows[0]!.disabled).toBe(true)
    expect(multiRows[1]!.disabled).toBe(true)
    multiRows[1]!.click()
    await settle()
    expect(addSpy).not.toHaveBeenCalled()
    expect(switchSpy).not.toHaveBeenCalled()
  })

  it('blocks missing book_url on unbound candidate and aborts pending dry_run on close/session change', async () => {
    vi.spyOn(api, 'mappings').mockResolvedValue([
      {
        id: 'm-blank',
        book_id: 'book-r1',
        source_id: 'src-blank',
        source_name: '缺址源',
        book_url: '',
        sync_status: 'pending',
      } as Model<'BookSourceMapping'>,
      {
        id: 'm-ok',
        book_id: 'book-r1',
        source_id: 'src-ok',
        source_name: '正常源',
        book_url: 'https://ok.fixture.invalid/book/1',
        sync_status: 'pending',
      } as Model<'BookSourceMapping'>,
    ])
    vi.spyOn(api, 'progress').mockResolvedValue({ version: 2 } as Model<'Progress'>)
    const pendingSwitch = deferred<Model<'SwitchSourceResult'>>()
    vi.spyOn(api, 'chapters').mockResolvedValue({} as Model<'ChapterList'>)
    const switchSpy = vi.spyOn(api, 'switchSource').mockReturnValueOnce(pendingSwitch.promise)

    const { child } = mountSwitcher({ activeSource: undefined, activeBookUrl: undefined })
    await child.value!.open()
    await nextTick()

    const blankRow = [...host.querySelectorAll<HTMLButtonElement>('button[data-row]')].find(r => r.textContent?.includes('缺址源'))!
    expect(blankRow.disabled).toBe(true)
    blankRow.click()
    await settle()
    expect(switchSpy).not.toHaveBeenCalled()

    const okRow = [...host.querySelectorAll<HTMLButtonElement>('button[data-row]')].find(r => r.textContent?.includes('正常源'))!
    okRow.click()
    await vi.waitFor(() => expect(switchSpy).toHaveBeenCalledTimes(1))
    // Session change closes dialog & discards late dry_run
    login('owner-b', 'b1')
    await nextTick()
    expect(host.querySelector('dialog')!.open).toBe(false)
    pendingSwitch.resolve({ source_id: 'src-ok', chapter_index: 1, confidence: 1, strategy: 'exact', dry_run: true } as Model<'SwitchSourceResult'>)
    await settle()
    expect(buttonByText('确认切换并清除单章覆盖')).toBeUndefined()
  })
})
