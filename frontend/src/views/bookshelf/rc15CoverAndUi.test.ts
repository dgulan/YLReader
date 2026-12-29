import { createApp, h, nextTick, ref, type App } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { setSession } from '@/api/client'
import BookCover from './BookCover.vue'
import { cachedBookCover, loadSearchCover } from './coverCache'
import { pickResultCover, searchCoverCandidateKey } from './searchResults'

let app: App | undefined, host: HTMLDivElement | undefined

afterEach(() => {
  app?.unmount(); app = undefined
  host?.remove(); host = undefined
  setSession(null)
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('RC.15 cover zero-flicker and fast search concurrency', () => {
  it('keeps online book cover cached and displayed without flicker when book.version bumps on new chapters', async () => {
    const owner = 'rc15-owner-revision'
    setSession({ user: { id: owner, username: owner, role: 'user', created_at: '' } })
    vi.stubGlobal('IntersectionObserver', class {
      constructor(private cb: IntersectionObserverCallback) {}
      observe() { this.cb([{ isIntersecting: true, boundingClientRect: { top: 0, bottom: 100, left: 0, right: 80 } } as IntersectionObserverEntry], this as unknown as IntersectionObserver) }
      disconnect() {}
    })
    const RealURL = URL
    let seq = 0
    vi.stubGlobal('URL', class extends RealURL {
      static createObjectURL() { return `blob:rc15-rev-${++seq}` }
      static revokeObjectURL() {}
    })
    const fetchSpy = vi.fn(async () => new Response(new Blob(['img-bytes']), { status: 200, headers: { 'Content-Type': 'image/png' } }))
    vi.stubGlobal('fetch', fetchSpy)

    const revision = ref(10)
    host = document.createElement('div'); document.body.append(host)
    app = createApp({
      render: () => h(BookCover, {
        title: '追更测试书',
        bookId: 'book-rev-1',
        shelfOwner: owner,
        revision: revision.value,
        url: 'https://cdn.fixture.invalid/cover-1.jpg',
        base: 'https://source.fixture.invalid/book/1',
      }),
    })
    app.mount(host)

    await vi.waitFor(() => expect(host!.querySelector('img')?.getAttribute('src')).toBe('blob:rc15-rev-1'))
    expect(fetchSpy).toHaveBeenCalledTimes(1)

    // Simulate checkUpdates bumping book.version without changing cover_url
    revision.value = 11
    await nextTick()
    expect(host!.querySelector('img')?.getAttribute('src')).toBe('blob:rc15-rev-1')
    expect(cachedBookCover(owner, 'book-rev-1', 'https://cdn.fixture.invalid/cover-1.jpg', '', 11)).toBe('blob:rc15-rev-1')
    expect(fetchSpy).toHaveBeenCalledTimes(1)
  })

  it('runs search covers at up to 8 concurrent requests while capping one slow CDN host to 3 slots', async () => {
    const owner = 'rc15-owner-search-conc'
    setSession({ user: { id: owner, username: owner, role: 'user', created_at: '' } })
    const RealURL = URL
    let seq = 0
    vi.stubGlobal('URL', class extends RealURL {
      static createObjectURL() { return `blob:rc15-search-${++seq}` }
      static revokeObjectURL() {}
    })

    const inFlightUrls: string[] = []
    const resolvers: Array<() => void> = []
    vi.stubGlobal('fetch', vi.fn((url: string) => {
      inFlightUrls.push(String(url))
      return new Promise<Response>(resolve => {
        resolvers.push(() => resolve(new Response(new Blob(['img']), { status: 200, headers: { 'Content-Type': 'image/png' } })))
      })
    }))

    // Queue 5 covers from slow.cdn plus 4 covers from fast1..fast4 CDNs
    const pending: Promise<string>[] = []
    for (let i = 0; i < 5; i++) {
      pending.push(loadSearchCover(owner, 'src-slow', `https://slow.cdn.invalid/cover-${i}.jpg`, '', true))
    }
    for (let i = 0; i < 4; i++) {
      pending.push(loadSearchCover(owner, `src-fast-${i}`, `https://fast${i}.cdn.invalid/cover.jpg`, '', true))
    }

    await vi.waitFor(() => expect(inFlightUrls.length).toBe(7))
    const slowCount = inFlightUrls.filter(u => u.includes('slow.cdn.invalid')).length
    const fastCount = inFlightUrls.filter(u => u.includes('fast')).length
    // Slow host is capped at 3 slots so all 4 fast-CDN covers start immediately!
    expect(slowCount).toBe(3)
    expect(fastCount).toBe(4)

    while (resolvers.length || pending.length) {
      const batch = resolvers.splice(0, resolvers.length)
      batch.forEach(done => done())
      await new Promise(r => setTimeout(r, 5))
      if (inFlightUrls.length === 9 && resolvers.length === 0) break
    }
    await Promise.all(pending)
    expect(inFlightUrls.length).toBe(9)
  })

  it('pickResultCover skips failed candidate covers and falls back to alternate source cover', () => {
    const v1 = { key: 's1', source: '源1', book: { source_id: 's1', book_url: 'https://a.invalid/1', name: '书', cover_url: 'https://bad.invalid/1.jpg' } } as never
    const v2 = { key: 's2', source: '源2', book: { source_id: 's2', book_url: 'https://b.invalid/2', name: '书', cover_url: 'https://good.invalid/2.jpg' } } as never
    const first = pickResultCover(v1, [v1, v2])
    expect(first.url).toBe('https://bad.invalid/1.jpg')
    const failed = new Set([searchCoverCandidateKey(first)])
    const fallback = pickResultCover(v1, [v1, v2], failed)
    expect(fallback.url).toBe('https://good.invalid/2.jpg')
    expect(fallback.sourceId).toBe('s2')
  })
})
