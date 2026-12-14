import { createApp, h, nextTick, ref, type App } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { setSession } from '@/api/client'
import BookCover from './BookCover.vue'

let app: App | undefined
let host: HTMLDivElement | undefined

async function mountCover(url: string) {
  setSession({ access_token: 'cover-fixture', refresh_token: 'fixture-r', token_type: 'Bearer', expires_in: 600,
    user: { id: 'fixture-owner', username: 'reader', role: 'user', token_version: 1, created_at: '' } })
  const fetchCover = vi.fn(async () => new Response(new Blob(['image'], { type: 'image/png' }), { headers: { 'Content-Type': 'image/png' } }))
  vi.stubGlobal('fetch', fetchCover)
  const RealURL = URL
  const created = vi.fn().mockReturnValueOnce('blob:cover-a').mockReturnValueOnce('blob:cover-b')
  const revoke = vi.fn()
  vi.stubGlobal('URL', class extends RealURL {
    static createObjectURL = created
    static revokeObjectURL = revoke
  })
  vi.stubGlobal('IntersectionObserver', undefined)
  const base = ref('https://first-cover.fixture.invalid/chapter/')
  host = document.createElement('div')
  document.body.append(host)
  app = createApp({ render: () => h(BookCover, { title: '封面样书', bookId: 'fixture-book', url, base: base.value }) })
  app.mount(host)
  const image = () => host?.querySelector('img')?.getAttribute('src')
  await vi.waitFor(() => expect(image()).toBe('blob:cover-a'))
  return { base, fetchCover, revoke, image }
}

afterEach(() => {
  app?.unmount()
  host?.remove()
  app = undefined
  host = undefined
  setSession(null)
  vi.unstubAllGlobals()
})

describe('TestOPT15RelativeCoverContext', () => {
  it('drops_a_cached_relative_cover_when_base_changes', async () => {
    const { base, fetchCover, revoke, image } = await mountCover('cover.jpg')
    base.value = 'https://second-cover.fixture.invalid/new-chapter/'
    await nextTick()
    await vi.waitFor(() => expect(image(), 'OPT15_RELATIVE_COVER_BASE: old relative cover was reused').toBe('blob:cover-b'))
    expect(fetchCover).toHaveBeenCalledTimes(2)
    expect(revoke).toHaveBeenCalledWith('blob:cover-a')
  })
  it('refreshes_protocol_relative_cover_for_changed_scheme', async () => {
    const { base, fetchCover, image } = await mountCover('//cdn.fixture.invalid/cover.jpg')
    base.value = 'http://first-cover.fixture.invalid/chapter/'
    await nextTick()
    await vi.waitFor(() => expect(image(), 'OPT15_RELATIVE_COVER_BASE: old URL scheme persisted').toBe('blob:cover-b'))
    expect(fetchCover).toHaveBeenCalledTimes(2)
  })
  it('retains_an_absolute_cover_control', async () => {
    const { base, fetchCover, revoke, image } = await mountCover('https://cdn.fixture.invalid/cover.jpg')
    base.value = 'https://second-cover.fixture.invalid/elsewhere/'
    await nextTick()
    await Promise.resolve()
    expect(image()).toBe('blob:cover-a')
    expect(fetchCover).toHaveBeenCalledTimes(1)
    expect(revoke).not.toHaveBeenCalled()
  })
})
