import { createApp, h, nextTick, type App, type VNode } from 'vue'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { setSession, type Model } from '@/api/client'
import { api } from '@/api/reader'
import BookCover from './BookCover.vue'
import BookshelfView from './BookshelfView.vue'
import { pickResultCover } from './searchResults'

vi.mock('element-plus', async () => {
  const { h, defineComponent } = await import('vue')
  const names = ['ElEmpty', 'ElPagination', 'ElTabs', 'ElTabPane', 'ElSkeleton', 'ElForm', 'ElFormItem', 'ElSelect', 'ElOption', 'ElTag']
  return {
    ...Object.fromEntries(names.map(name => [name, (_: unknown, { slots }: { slots: { default?: () => VNode[] } }) => h('div', slots.default?.())])),
    ElButton: (_: unknown, { attrs, slots }: { attrs: Record<string, unknown>; slots: { default?: () => VNode[] } }) => h('button', attrs, slots.default?.()),
    ElAlert: defineComponent({
      props: { title: String, closable: Boolean },
      emits: ['close'],
      setup(props, { emit }) {
        return () => h('div', { title: props.title }, [
          props.title,
          props.closable ? h('button', { class: 'fixture-close-notice', onClick: () => emit('close') }, 'close') : null,
        ])
      },
    }),
    ElInput: defineComponent({
      props: ['modelValue'],
      emits: ['update:modelValue'],
      setup(props, { attrs, emit }) {
        return () => h('input', {
          'aria-label': attrs['aria-label'],
          value: props.modelValue,
          onInput: (e: Event) => emit('update:modelValue', (e.target as HTMLInputElement).value),
        })
      },
    }),
    ElDialog: () => null,
    ElMessageBox: { confirm: vi.fn() },
  }
})

let app: App | undefined
let host: HTMLDivElement | undefined

afterEach(() => {
  app?.unmount()
  app = undefined
  host?.remove()
  host = undefined
  setSession(null)
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('search cover proxy and compact bookshelf/search layout', () => {
  it('falls back to another matching variant cover when current variant has no cover_url', () => {
    const v1 = { key: 'k1', source: '源甲', book: { source_id: 's1', name: '我，枪神！', book_url: 'https://a.example/1', cover_url: '' } as Model<'SearchBook'> }
    const v2 = { key: 'k2', source: '源乙', book: { source_id: 's2', name: '我，枪神！', book_url: 'https://b.example/2', cover_url: 'http://img.b.example/cover.jpg' } as Model<'SearchBook'> }
    expect(pickResultCover(v1, [v1, v2])).toEqual({
      sourceId: 's2',
      url: 'http://img.b.example/cover.jpg',
      base: 'https://b.example/2',
    })
    expect(pickResultCover(v2, [v1, v2])).toEqual({
      sourceId: 's2',
      url: 'http://img.b.example/cover.jpg',
      base: 'https://b.example/2',
    })
  })

  it('proxies search result covers via /api/v1/search/cover with session auth and revokes on logout', async () => {
    setSession({
      access_token: 'search-cover-token',
      refresh_token: 'r',
      token_type: 'Bearer',
      expires_in: 600,
      user: { id: 'search-owner', username: 'reader', role: 'user', token_version: 1, created_at: '' },
    })
    vi.stubGlobal('IntersectionObserver', undefined)
    const RealURL = URL
    const revoke = vi.fn()
    vi.stubGlobal('URL', class extends RealURL {
      static createObjectURL() { return 'blob:search-cover-1' }
      static revokeObjectURL = revoke
    })
    const fetcher = vi.fn(async (_url: string, _init?: RequestInit) => new Response(new Blob(['img'], { type: 'image/jpeg' }), { headers: { 'Content-Type': 'image/jpeg' } }))
    vi.stubGlobal('fetch', fetcher)

    host = document.createElement('div')
    document.body.append(host)
    app = createApp({
      render: () => h(BookCover, {
        title: '我，枪神！',
        sourceId: 'src-42',
        url: 'http://legacy-http.example/cover.jpg',
        base: 'https://book.example/detail/1',
      }),
    })
    app.mount(host)

    await vi.waitFor(() => expect(host!.querySelector('img.book-cover-img')?.getAttribute('src')).toBe('blob:search-cover-1'))
    const [reqURL, init] = fetcher.mock.calls[0]!
    expect(reqURL).toBe('/api/v1/search/cover?source_id=src-42&url=http%3A%2F%2Flegacy-http.example%2Fcover.jpg&book_url=https%3A%2F%2Fbook.example%2Fdetail%2F1')
    expect(new Headers(init?.headers).get('X-YLReader-Session')).toBe('search-cover-token')

    setSession(null)
    await vi.waitFor(() => expect(host!.querySelector('img.book-cover-img')).toBeNull())
    expect(revoke).toHaveBeenCalledWith('blob:search-cover-1')
  })

  it('places discovery-add beside title, uses fallback variant cover, and keeps compact search header containers', async () => {
    setSession({
      access_token: 'layout-token',
      user: { id: 'layout-owner', username: 'reader', role: 'user', created_at: '' },
    })
    vi.stubGlobal('IntersectionObserver', undefined)
    const RealURL = URL
    vi.stubGlobal('URL', class extends RealURL {
      static createObjectURL() { return 'blob:fallback-cover' }
      static revokeObjectURL() {}
    })
    const fetcher = vi.fn(async (_url: string, _init?: RequestInit) => new Response(new Blob(['img'], { type: 'image/png' }), { headers: { 'Content-Type': 'image/png' } }))
    vi.stubGlobal('fetch', fetcher)

    vi.spyOn(api, 'books').mockResolvedValue({
      items: [{
        id: 'shelf-1',
        name: '书架样例',
        author: '作者',
        book_type: 'local',
        status: 'unknown',
        total_chapters: 10,
        version: 1,
        created_at: '',
        updated_at: '',
      } as Model<'Book'>],
      total: 1,
      page: 1,
      page_size: 20,
    })
    vi.spyOn(api, 'search').mockResolvedValue({
      keyword: '枪神',
      total: 2,
      groups: [
        {
          source_id: 'src-a',
          source_name: '无图主源',
          items: [{ source_id: 'src-a', name: '我，枪神！', author: '如水意', latest_chapter: '第746章', intro: '简介', book_url: 'https://a.example/1', cover_url: '' }],
        },
        {
          source_id: 'src-b',
          source_name: '有图备用源',
          items: [{ source_id: 'src-b', name: '我，枪神！', author: '如水意', book_url: 'https://b.example/2', cover_url: 'http://img.b.example/gun.jpg' }],
        },
      ],
      failures: [{ source_id: 'src-c', code: 'source_timeout', message: 'timeout' }],
    })

    const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/', component: BookshelfView }] })
    await router.push('/')
    host = document.createElement('div')
    document.body.append(host)
    app = createApp({ render: () => h(RouterView) })
    app.use(router)
    app.mount(host)
    await nextTick()

    // Compact shelf card menu capsule remains plain ellipsis text.
    await vi.waitFor(() => expect(host!.querySelector('.book-menu summary')?.textContent?.trim()).toBe('⋯'))

    const input = host.querySelector<HTMLInputElement>('input[aria-label="搜索书籍"]')!
    input.value = '枪神'
    input.dispatchEvent(new Event('input', { bubbles: true }))
    host.querySelector('.discovery-search-row')!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))

    await vi.waitFor(() => expect(host!.querySelectorAll('.search-result')).toHaveLength(1))
    const titleRow = host.querySelector('.search-result .search-title-row')!
    expect(titleRow.querySelector('h3')?.textContent).toBe('我，枪神！')
    expect(titleRow.querySelector('.discovery-add')?.textContent).toBe('加入书架')
    expect(host.querySelector('.search-status-bar .failure-details')).not.toBeNull()
    expect(host.querySelector('.result-filters-panel .result-filters')).not.toBeNull()

    await vi.waitFor(() => expect(fetcher.mock.calls.some(([url]) => String(url).includes('/api/v1/search/cover?source_id=src-b'))).toBe(true))
  })
})
