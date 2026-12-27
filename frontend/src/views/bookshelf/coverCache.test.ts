import { createApp, h, nextTick, ref, type App, type Ref } from 'vue'
import { afterEach, expect, it, vi } from 'vitest'
import { setSession } from '@/api/client'
import BookCover from './BookCover.vue'
import { cachedBookCover, loadBookCover } from './coverCache'

const raw = 'https://covers.fixture.invalid/image'
const owner = 'cover-resource-fixture'
const session = (id = owner) => ({ user: { id, username: id, role: 'user' as const, created_at: '' } })
const apps: App[] = []
const hosts: HTMLElement[] = []
const finishers: Array<() => void> = []
function deferred<T>() {
  let resolve!: (v: T) => void
  return { promise: new Promise<T>(done => { resolve = done }), resolve }
}
function setup() {
  setSession(session())
  vi.stubGlobal('IntersectionObserver', undefined)
  let n = 0
  const make = vi.fn(() => 'blob:resource-' + ++n), revoke = vi.fn()
  const RealURL = URL
  vi.stubGlobal('URL', class extends RealURL {
    static createObjectURL = make
    static revokeObjectURL = revoke
  })
  return { make, revoke }
}
function coverResponse(size = 1) {
  const response = new Response(null, { headers: { 'Content-Type': 'image/png' } })
  // jsdom Blob is not undici's Blob; return the exact synthetic payload.
  response.blob = async () => new Blob([new Uint8Array(size)], { type: 'image/png' })
  return response
}
function mount(ids: Ref<string[]>) {
  const host = document.createElement('div')
  document.body.append(host); hosts.push(host)
  const app = createApp({ render: () => h('div', ids.value.map(id => h(BookCover, { key: id, bookId: id, title: id, url: raw }))) })
  app.mount(host); apps.push(app)
  return host
}
afterEach(async () => {
  for (const app of apps.splice(0)) app.unmount()
  setSession(null)
  for (const finish of finishers.splice(0)) finish()
  if (vi.isFakeTimers()) { await vi.runAllTimersAsync(); vi.useRealTimers() }
  for (const host of hosts.splice(0)) host.remove()
  vi.unstubAllGlobals(); vi.restoreAllMocks()
})

it('A04 aborts four hung fetch/body slots at 12s, renders the fifth, and backs off retries', async () => {
  const { make } = setup()
  vi.useFakeTimers()
  const signals = new Map<string, AbortSignal>()
  const fetcher = vi.fn(async (url: string, opts: RequestInit) => {
    const id = url.split('/').at(-2)!
    signals.set(id, opts.signal!)
    if (id === 'next') return coverResponse()
    // Two requests hang before headers, two during response.blob().
    if (id === 'hang0' || id === 'hang1') {
      const late = deferred<Response>()
      finishers.push(() => late.resolve(coverResponse()))
      return late.promise
    }
    const response = coverResponse(), late = deferred<Blob>()
    response.blob = () => late.promise
    finishers.push(() => late.resolve(new Blob(['late'])))
    return response
  })
  vi.stubGlobal('fetch', fetcher)
  const stalled = Array.from({ length: 4 }, (_, i) => loadBookCover(owner, 'hang' + i, raw, '', true))
  const settled = Promise.allSettled(stalled)
  const ids = ref(['next'])
  const host = mount(ids)
  await vi.advanceTimersByTimeAsync(1)
  expect(fetcher).toHaveBeenCalledTimes(4)
  await vi.advanceTimersByTimeAsync(11_998)
  expect(fetcher).toHaveBeenCalledTimes(4)
  await vi.advanceTimersByTimeAsync(2)
  expect(fetcher).toHaveBeenCalledTimes(5)
  expect([...signals.entries()].filter(([id, sig]) => id.startsWith('hang') && sig.aborted)).toHaveLength(4)
  expect((await settled).every(result => result.status === 'rejected')).toBe(true)
  expect(host.querySelector('img')?.getAttribute('src')).toBe('blob:resource-1')
  expect(make).toHaveBeenCalledTimes(1)
  await expect(loadBookCover(owner, 'hang0', raw, '', true)).rejects.toThrow()
  expect(fetcher).toHaveBeenCalledTimes(5)
  // Even uncooperative late settlements cannot create a URL.
  for (const finish of finishers.splice(0)) finish()
  await vi.advanceTimersByTimeAsync(15_000)
  expect(make).toHaveBeenCalledTimes(1)
  const retry = loadBookCover(owner, 'hang0', raw, '', true)
  void retry.catch(() => {})
  await vi.advanceTimersByTimeAsync(1)
  expect(fetcher).toHaveBeenCalledTimes(6)
})

it('A03 retains mounted covers, evicts completed unmounted LRU entries and clears every remaining URL on owner change', async () => {
  const { make, revoke } = setup()
  vi.useFakeTimers()
  const fetcher = vi.fn(async () => coverResponse())
  vi.stubGlobal('fetch', fetcher)
  const ids = ref<string[]>([])
  const host = mount(ids)
  // Keep one old image mounted throughout four pages (80 released), then
  // finish with 20 visible. Distinct 100 total; first 79 + last old batch
  // become unmounted over successive pages.
  for (let i = 0; i < 5; i++) {
    ids.value = i === 0 ? Array.from({ length: 20 }, (_, j) => 'book' + j)
      : ['book0', ...Array.from({ length: i === 4 ? 19 : 20 }, (_, j) => 'book' + (i * 20 + j))]
    await nextTick(); await vi.advanceTimersByTimeAsync(1)
    expect(host.querySelectorAll('img')).toHaveLength(ids.value.length)
  }
  // Release the original pinned card, replace it with the 100th distinct cover.
  expect(make).toHaveBeenCalledTimes(99)
  expect(revoke.mock.calls.flat()).not.toContain('blob:resource-1')
  ids.value = [...ids.value.slice(1), 'book99']
  await nextTick(); await vi.advanceTimersByTimeAsync(1)
  expect(make).toHaveBeenCalledTimes(100)
  const visible = [...host.querySelectorAll('img')].map(img => img.getAttribute('src'))
  expect(visible).toHaveLength(20)
  const evicted = revoke.mock.calls.flat()
  expect(evicted.length).toBeGreaterThanOrEqual(36)
  expect(evicted.some(url => visible.includes(url))).toBe(false)
  expect(new Set(evicted).size).toBe(evicted.length)
  expect(fetcher).toHaveBeenCalledTimes(100)
  setSession(null)
  await nextTick()
  expect(host.querySelectorAll('img')).toHaveLength(0)
  expect(new Set(revoke.mock.calls.flat()).size).toBe(100)
  expect(revoke).toHaveBeenCalledTimes(100)
})

it('A03 enforces byte cap and touches a warm hit before evicting least recently used covers', async () => {
  const { revoke } = setup()
  vi.useFakeTimers()
  vi.stubGlobal('fetch', vi.fn(async () => coverResponse(9 * 1024 * 1024)))
  for (let i = 0; i < 4; i++) {
    if (i === 3) expect(cachedBookCover(owner, 'bytes0', raw)).toBe('blob:resource-1')
    const result = loadBookCover(owner, 'bytes' + i, raw, '', true)
    await vi.advanceTimersByTimeAsync(1)
    await result
  }
  expect(revoke.mock.calls.flat()).toEqual(['blob:resource-2'])
  expect(cachedBookCover(owner, 'bytes1', raw)).toBeUndefined()
  expect(cachedBookCover(owner, 'bytes0', raw)).toBe('blob:resource-1')
})

it('P2-21 limits unreferenced failed cover entries and evicts oldest in retry window',async()=>{
 setup();vi.useFakeTimers();const fetcher=vi.fn(async()=>new Response(null,{status:404}));vi.stubGlobal('fetch',fetcher)
 async function load(id:string){const failure=expect(loadBookCover(owner,id,raw,'',true)).rejects.toThrow();await vi.advanceTimersByTimeAsync(1);await failure}
 try{for(let i=0;i<65;i++)await load('failure'+i);expect(fetcher).toHaveBeenCalledTimes(65);await load('failure64');expect(fetcher).toHaveBeenCalledTimes(65);await load('failure0');expect(fetcher).toHaveBeenCalledTimes(66)}
 finally{vi.useRealTimers()}
})
