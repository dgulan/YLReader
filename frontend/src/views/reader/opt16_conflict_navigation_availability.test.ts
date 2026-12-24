import 'fake-indexeddb/auto'
import { createApp, h, nextTick, type App } from 'vue'
import { createPinia } from 'pinia'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { api } from '@/api/reader'
import { setSession, type Model } from '@/api/client'
import { bookKey, db } from '@/db/chapters'
import ReaderView from './ReaderView.vue'

let app: App | undefined
let host: HTMLDivElement | undefined
const owner = 'conflict-fixture-owner', id = 'fixture-conflict-book', source = 'fixture-source'
const rows: Model<'Chapter'>[] = ['开头', '中段', '结尾'].map((title, at) => ({
  id: at + 1, title, chapter_index: at, sort_order: at, normalized_title: 'n:' + (at + 1),
  is_volume: false, is_overridden: false, word_count: 8, url: 'https://conflict.fixture.invalid/' + at,
}))

async function open(conflicted: boolean, holdNext?: Promise<void>, failNext = false) {
  for (const name of ['showModal', 'close'] as const) {
    if (!HTMLDialogElement.prototype[name]) Object.defineProperty(HTMLDialogElement.prototype, name, {
      configurable: true, value(this: HTMLDialogElement) { this.open = name === 'showModal' },
    })
  }
  await db.open()
  await Promise.all([db.books.clear(), db.chapters.clear(), db.positions.clear(), db.preferences.clear()])
  setSession({ access_token: 'fixture-a', refresh_token: 'fixture-r', token_type: 'Bearer', expires_in: 600,
    user: { id: owner, username: 'reader', role: 'user', token_version: 1, created_at: '' } })
  const key = bookKey(owner, id)
  const remote: Model<'Progress'> = { book_id: id, chapter_index: 1, char_offset: 0, chapter_ratio: 0, version: 3 }
  if (conflicted) await db.positions.put({ key, owner, base: { ...remote, version: 2 }, index: 1, offset: 0, dirty: true })
  vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unexpected fetch'))))
  vi.spyOn(api, 'settings').mockResolvedValue({})
  vi.spyOn(api, 'book').mockResolvedValue({
    id, name: '阅读样书', book_type: 'online', status: 'serializing', active_source_id: source, total_chapters: 3, version: 1,
  } as Model<'Book'>)
  vi.spyOn(api, 'chapters').mockResolvedValue({ book_id: id, source_id: source, total: 3, items: rows })
  vi.spyOn(api, 'progress').mockResolvedValue(remote)
  vi.spyOn(api, 'content').mockImplementation(async (_, index) => {
    if (index === 2 && holdNext) await holdNext
    if (index === 2 && failNext) throw new Error("synthetic chapter unavailable")
    return { chapter: rows[index]!, content: rows[index]!.title, cached: false, word_count: 2, source_id: source, is_overridden: false,
    prev_chapter_index: index > 0 ? index - 1 : undefined,
    next_chapter_index: index < 2 ? index + 1 : undefined,
    }
  })
  const apiSave = vi.spyOn(api, 'saveProgress')
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { path: '/bookshelf', name: 'bookshelf', component: { render: () => h('div') } },
    { path: '/reader/:bookId', name: 'reader', component: ReaderView },
  ] })
  await router.push('/reader/' + id)
  host = document.createElement('div')
  document.body.append(host)
  app = createApp({ render: () => h(RouterView) })
  app.use(createPinia()).use(router).mount(host)
  await vi.waitFor(() => expect(host?.querySelector('.reader-status')?.textContent).toContain(conflicted ? '进度有冲突' : '进度已同步'))
  await vi.waitFor(() => expect(host?.querySelector('.chapter-body')?.textContent).toBe('中段'))
  // Content is populated before restorePosition, animation frame and boot checkpoint complete.
  await vi.waitFor(() => expect(host?.querySelector<HTMLButtonElement>('.reader-settings-toggle')?.disabled).toBe(false))
  return { host, apiSave }
}
afterEach(() => {
  app?.unmount(); host?.remove(); app = undefined; host = undefined
  setSession(null); localStorage.removeItem('yreader.reader.tap_zone'); window.getSelection()?.removeAllRanges(); vi.unstubAllGlobals(); vi.restoreAllMocks()
})

describe('TestOPT16ConflictNavigationAvailability', () => {
  it('shows_footer_chapter_actions_as_unavailable_during_conflict', async () => {
    const { host, apiSave } = await open(true)
    const buttons = [...host.querySelectorAll<HTMLButtonElement>('.reader-nav-button')]
    expect(buttons.map(b => b.disabled), 'OPT16_CONFLICT_NAV: footer offered unavailable actions').toEqual([true, true])
    expect(apiSave).not.toHaveBeenCalled()
  })
  it('preserves_browsing_open_directory_without_false_selection', async () => {
    const { host } = await open(true)
    const directory = host.querySelector<HTMLButtonElement>('[aria-controls="reader-directory"]')!
    directory.click()
    await nextTick()
    const dialog = host.querySelector<HTMLDialogElement>('#reader-directory')!
    expect(dialog.open).toBe(true)
    const choices = [...dialog.querySelectorAll<HTMLButtonElement>('.virtual-list button')]
    expect(choices.map(b => b.disabled), 'OPT16_CONFLICT_NAV: directory still permits unavailable navigation').toEqual([true, true, true])
    expect(dialog.querySelector('input[type="search"]')).not.toBeNull()
    expect(dialog.textContent).toContain('请先处理阅读进度冲突')
  })
  it('allows_normal_footer_navigation_control', async () => {
    const { host } = await open(false)
    await vi.waitFor(() => expect([...host.querySelectorAll<HTMLButtonElement>('.reader-nav-button')].map(b => b.disabled)).toEqual([false, false]))
  })
})

function keydown(key: string, init: KeyboardEventInit = {}, target: EventTarget = window) {
  const event = new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true, ...init })
  target.dispatchEvent(event)
  return event
}
it('keyboard and sole footer navigation use real chapter transitions', async () => {
  // jsdom does not implement Range layout; match the existing reader appearance fixture.
  if (!Range.prototype.getBoundingClientRect) Object.defineProperty(Range.prototype, 'getBoundingClientRect', {
    configurable: true, value: () => new DOMRect(0, 100, 1, 1),
  })
  const { host, apiSave } = await open(false)
  apiSave.mockImplementation(async (_, data, version) => ({ book_id: id, chapter_index: data.chapter_index,
    char_offset: data.char_offset ?? 0, chapter_ratio: data.chapter_ratio ?? 0, version: version + 1 }))
  const nav = host.querySelector<HTMLElement>('.reader-footer')!
  expect(host.querySelector('.chapter-end-nav')).toBeNull()
  expect(nav.querySelectorAll('button')).toHaveLength(2)
  expect(keydown('ArrowRight').defaultPrevented).toBe(true)
  await vi.waitFor(() => expect(host.querySelector('.chapter-body')?.textContent).toBe('结尾'))
  await vi.waitFor(() => expect(nav.querySelectorAll('button')[0]!.disabled).toBe(false))
  expect(nav.querySelectorAll('button')[1]!.disabled).toBe(true)
  expect(host.querySelector('.chapter-end')?.textContent).toBe('本章完 · 已是最后一章')
  expect(keydown('ArrowRight').defaultPrevented).toBe(false)
  nav.querySelectorAll('button')[0]!.click()
  await vi.waitFor(() => expect(host.querySelector('.chapter-body')?.textContent).toBe('中段'))
  await vi.waitFor(() => expect(nav.querySelectorAll('button')[0]!.disabled).toBe(false))
  expect(host.querySelector('.reader-header')?.getAttribute('style') ?? '').not.toContain('display: none')
  expect(keydown('ArrowLeft').defaultPrevented).toBe(true)
  await vi.waitFor(() => expect(host.querySelector('.chapter-body')?.textContent).toBe('开头'))
  await vi.waitFor(() => expect([...nav.querySelectorAll('button')].map(b => b.disabled)).toEqual([true, false]))
  expect(host.querySelector('.chapter-end')?.textContent).toBe('本章完')
})
it('scrolls within the chapter, avoids controls, modifiers and open dialogs', async () => {
  const { host } = await open(false)
  const v = host.querySelector<HTMLElement>('.reader-viewport')!
  const scrollBy = vi.fn()
  Object.defineProperties(v, { clientHeight: { value: 1000 }, scrollBy: { value: scrollBy } })
  expect(keydown(' ', {}, v).defaultPrevented).toBe(true)
  expect(keydown(' ', { shiftKey: true }, v).defaultPrevented).toBe(true)
  expect(scrollBy.mock.calls).toEqual([[{ top: 850, behavior: 'auto' }], [{ top: -850, behavior: 'auto' }]])
  const button = host.querySelector<HTMLButtonElement>('.reader-nav-button')!
  expect(keydown(' ', {}, button).defaultPrevented).toBe(false)
  expect(keydown('ArrowRight', { ctrlKey: true }, v).defaultPrevented).toBe(false)
  expect(keydown('ArrowRight', { metaKey: true }, v).defaultPrevented).toBe(false)
  expect(keydown('ArrowRight', { altKey: true }, v).defaultPrevented).toBe(false)
  const handled = vi.fn((event: Event) => event.preventDefault())
  v.addEventListener('keydown', handled, { once: true })
  keydown('ArrowRight', {}, v)
  expect(handled).toHaveBeenCalledTimes(1)
  const input = document.createElement('input'); host.append(input); input.focus()
  expect(keydown('ArrowRight', {}, input).defaultPrevented).toBe(false)
  const edit = document.createElement('div'); edit.setAttribute('contenteditable','true'); host.append(edit)
  expect(keydown(' ', {}, edit).defaultPrevented).toBe(false)
  host.querySelector<HTMLButtonElement>('[aria-controls="reader-directory"]')!.click()
  await nextTick()
  expect(keydown('ArrowRight', {}, v).defaultPrevented).toBe(false)
  expect(scrollBy).toHaveBeenCalledTimes(2)
  expect(host.querySelector('.chapter-body')?.textContent).toBe('中段')
})
it('declines keyboard and sole footer navigation in progress conflict', async () => {
  const { host, apiSave } = await open(true)
  expect(host.querySelector('.chapter-end-nav')).toBeNull()
  expect([...host.querySelectorAll<HTMLButtonElement>('.reader-nav-button')].map(b => b.disabled)).toEqual([true, true])
  expect(keydown('ArrowRight').defaultPrevented).toBe(false)
  expect(keydown(' ').defaultPrevented).toBe(false)
  expect(apiSave).not.toHaveBeenCalled()
})
it('closes settings on a body click without immersion, and handles Escape in priority order', async () => {
  const { host } = await open(false)
  const settings = host.querySelector<HTMLButtonElement>('.reader-settings-toggle')!
  const viewport = host.querySelector<HTMLElement>('.reader-viewport')!
  settings.click(); await nextTick()
  expect(host.querySelector('#reader-settings')).not.toBeNull()
  viewport.click(); await nextTick()
  expect(host.querySelector('#reader-settings')).toBeNull()
  expect(host.querySelector<HTMLElement>('.reader-header')!.style.display).not.toBe('none')
  settings.click(); await nextTick()
  expect(keydown('Escape').defaultPrevented).toBe(true)
  await nextTick(); expect(host.querySelector('#reader-settings')).toBeNull()
  viewport.click(); await nextTick()
  expect(host.querySelector<HTMLElement>('.reader-header')!.style.display).toBe('none')
  expect(keydown('Escape', {}, viewport).defaultPrevented).toBe(true)
  await nextTick(); expect(host.querySelector<HTMLElement>('.reader-header')!.style.display).not.toBe('none')
})

it('removes the window keyboard listener when the reader unmounts', async () => {
  await open(false)
  app!.unmount(); app = undefined
  expect(keydown('ArrowRight').defaultPrevented).toBe(false)
  expect(keydown(' ').defaultPrevented).toBe(false)
})

it('opens toc and bookmarks with keyboard, shows ordinal progress and Enter jumps a single match', async () => {
  if (!Range.prototype.getBoundingClientRect) Object.defineProperty(Range.prototype,'getBoundingClientRect',{configurable:true,value:()=>new DOMRect(0,100,1,1)})
  vi.spyOn(api,'bookmarks').mockResolvedValue([])
  const {host,apiSave} = await open(false)
  apiSave.mockImplementation(async (_,data,version)=>({book_id:id, chapter_index:data.chapter_index,char_offset:data.char_offset??0,chapter_ratio:data.chapter_ratio??0,version:version+1}))
  const viewport = host.querySelector<HTMLElement>('.reader-viewport')!
  const input = document.createElement('input');host.append(input);input.focus()
  expect(keydown('t',{},input).defaultPrevented).toBe(false)
  expect(keydown('T',{},viewport).defaultPrevented).toBe(true)
  await nextTick()
  const dialog=host.querySelector<HTMLDialogElement>('#reader-directory')!
  expect(dialog.open).toBe(true); expect(dialog.textContent).toContain('第 2 / 3 章（67%）')
  expect(keydown('b',{},viewport).defaultPrevented).toBe(false)
  const search=dialog.querySelector<HTMLInputElement>('.toc-search')!
  keydown('Enter',{},search); expect(dialog.open).toBe(true)
  search.value='没有匹配'; search.dispatchEvent(new Event('input',{bubbles:true})); await nextTick()
  keydown('Enter',{},search); expect(dialog.open).toBe(true)
  search.value='结尾'; search.dispatchEvent(new Event('input',{bubbles:true})); await nextTick()
  expect(keydown('Enter',{isComposing:true},search).defaultPrevented).toBe(false)
  expect(keydown('Enter',{},search).defaultPrevented).toBe(true)
  await vi.waitFor(()=>expect(host.querySelector('.chapter-body')?.textContent).toBe('结尾'))
  await vi.waitFor(()=>expect(host.querySelector<HTMLButtonElement>('.reader-settings-toggle')?.disabled).toBe(false))
  expect(dialog.open).toBe(false)
  expect(keydown('B',{},viewport).defaultPrevented).toBe(true)
  await vi.waitFor(()=>expect(host.querySelector<HTMLDialogElement>('.bookmarks-dialog')?.open).toBe(true))
})
it('does not jump on Enter to a unique directory match while conflict is unresolved', async () => {
  const {host,apiSave}=await open(true)
  keydown('t')
  await nextTick()
  const dialog=host.querySelector<HTMLDialogElement>('#reader-directory')!
  const search=dialog.querySelector<HTMLInputElement>('.toc-search')!
  search.value='结尾'; search.dispatchEvent(new Event('input',{bubbles:true})); await nextTick()
  keydown('Enter',{},search); await nextTick()
  expect(dialog.open).toBe(true); expect(host.querySelector('.chapter-body')?.textContent).toBe('中段')
  expect(apiSave).not.toHaveBeenCalled()
})


function tapFixture(host: HTMLElement) {
  const viewport = host.querySelector<HTMLElement>('.reader-viewport')!
  const scrollBy = vi.fn()
  Object.defineProperties(viewport, { clientHeight: { value: 1000 }, scrollHeight: { value: 2000, configurable: true }, scrollBy: { value: scrollBy } })
  vi.spyOn(viewport, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 0, 375, 1000))
  const tap = async (x: number, y: number, target: Element = viewport) => {
    target.dispatchEvent(new MouseEvent('click', { bubbles: true, clientX: x, clientY: y }))
    await nextTick()
  }
  const immersive = () => !!host.querySelector('.reader-chapter-mark')
  const setting = (name: string) => host.querySelector<HTMLButtonElement>('button[aria-label="' + name + '"]')!
  const settings = host.querySelector<HTMLButtonElement>('.reader-settings-toggle')!
  return { viewport, scrollBy, tap, immersive, setting, settings }
}

it('applies both tap zones, preserves default click and settings-close priority, and suppresses interactive/selection taps', async () => {
  const { host } = await open(false)
  const { viewport, scrollBy, tap, immersive, setting, settings } = tapFixture(host)
  await tap(180, 900); expect(immersive()).toBe(true)
  await tap(180, 900); expect(immersive()).toBe(false)
  settings.click(); await nextTick()
  expect(setting('点击翻屏 关闭').getAttribute('aria-pressed')).toBe('true')
  setting('点击翻屏 上下').click(); await nextTick()
  expect(setting('点击翻屏 上下').getAttribute('aria-pressed')).toBe('true')
  await tap(180, 900)
  expect(host.querySelector('#reader-settings')).toBeNull()
  expect(immersive()).toBe(false); expect(scrollBy).not.toHaveBeenCalled()
  await tap(180, 100); await tap(180, 900)
  expect(scrollBy.mock.calls).toEqual([[{ top: -850, behavior: 'auto' }], [{ top: 850, behavior: 'auto' }]])
  const label = document.createElement('label'); const span = document.createElement('span'); label.append(span); viewport.append(label)
  await tap(180, 900, span)
  const button = document.createElement('button'); viewport.append(button)
  await tap(180, 900, button)
  const range = document.createRange(); range.selectNodeContents(host.querySelector('.chapter-body')!)
  window.getSelection()!.removeAllRanges(); window.getSelection()!.addRange(range)
  expect(window.getSelection()!.isCollapsed).toBe(false)
  await tap(180, 900)
  expect(scrollBy).toHaveBeenCalledTimes(2)
  window.getSelection()!.removeAllRanges()
  await tap(180, 500); expect(immersive()).toBe(true)
  await tap(180, 500); expect(immersive()).toBe(false)
  settings.click(); await nextTick(); setting('点击翻屏 左右').click(); await nextTick()
  await tap(350, 500) // close settings instead of paging
  await tap(20, 500); await tap(350, 500)
  expect(scrollBy.mock.calls.slice(-2)).toEqual([[{ top: -850, behavior: 'auto' }], [{ top: 850, behavior: 'auto' }]])
  await tap(180, 500); expect(immersive()).toBe(true)
  expect(localStorage.getItem('yreader.reader.tap_zone')).toBe('horizontal')
})

it('ignores tap zone paging during unresolved progress conflict', async () => {
  localStorage.setItem('yreader.reader.tap_zone', 'vertical')
  const { host, apiSave } = await open(true)
  const { tap, scrollBy, immersive } = tapFixture(host)
  await tap(180, 900); await tap(180, 500)
  expect(scrollBy).not.toHaveBeenCalled(); expect(immersive()).toBe(false); expect(apiSave).not.toHaveBeenCalled()
})

it('ignores a tap while loading and the trailing synthetic click after a completed swipe', async () => {
  localStorage.setItem('yreader.reader.tap_zone', 'vertical')
  if (!Range.prototype.getBoundingClientRect) Object.defineProperty(Range.prototype, 'getBoundingClientRect', {
    configurable: true, value: () => new DOMRect(0, 100, 1, 1),
  })
  let release!: () => void
  const hold = new Promise<void>(resolve => { release = resolve })
  const { host, apiSave } = await open(false, hold)
  apiSave.mockImplementation(async (_, data, version) => ({ book_id: id, chapter_index: data.chapter_index,
    char_offset: data.char_offset ?? 0, chapter_ratio: data.chapter_ratio ?? 0, version: version + 1 }))
  const { viewport, tap, scrollBy, immersive, settings } = tapFixture(host)
  let now = Date.now()
  vi.spyOn(Date, 'now').mockImplementation(() => now)
  const touch = (name: string, prop: string, x: number) => {
    const event = new Event(name, { bubbles: true })
    Object.defineProperty(event, prop, { value: [{ clientX: x, clientY: 500 }] })
    viewport.dispatchEvent(event)
  }
  touch('touchstart', 'touches', 250); now += 100
  touch('touchend', 'changedTouches', 100)
  try {
    await vi.waitFor(() => expect(viewport.getAttribute('aria-busy')).toBe('true'))
    await tap(180, 900); expect(scrollBy).not.toHaveBeenCalled()
  } finally { release() }
  await vi.waitFor(() => expect(settings.disabled).toBe(false))
  await vi.waitFor(() => expect(host.querySelector('.chapter-body')?.textContent).toBe('结尾'))
  await tap(180, 500); expect(immersive()).toBe(false)
  await tap(180, 900); expect(scrollBy).not.toHaveBeenCalled()
  // A fresh tap is not suppressed by the previous swipe's bounded guard.
  touch('touchstart', 'touches', 180); now += 50; touch('touchend', 'changedTouches', 180)
  await tap(180, 900); expect(scrollBy).toHaveBeenCalledWith({ top: 850, behavior: 'auto' })
})

it('shows one inert title and inline percentage, and reveals the sole footer only at the bottom', async () => {
  const { host } = await open(false)
  const { viewport, tap } = tapFixture(host)
  const footer = host.querySelector<HTMLElement>('.reader-footer')!
  const mark = () => host.querySelector<HTMLElement>('.reader-chapter-mark')
  const percent = () => mark()?.querySelector('.reader-chapter-mark-percent')?.textContent
  async function scrollTo(top: number) {
    viewport.scrollTop = top; viewport.dispatchEvent(new Event('scroll')); await nextTick()
  }
  expect(mark()).toBeNull()
  await scrollTo(500)
  await tap(180, 500)
  expect(mark()?.getAttribute('aria-hidden')).toBe('true')
  expect(mark()?.querySelector('.reader-chapter-mark-title')?.textContent).toBe('中段')
  expect(percent()).toBe('· 50%')
  expect(host.querySelector('.reader-immersive-progress')).toBeNull()
  expect(host.querySelector('.chapter-end-nav')).toBeNull()
  expect(footer.style.display).toBe('none')
  await scrollTo(976)
  expect(footer.style.display).not.toBe('none')
  await scrollTo(1000)
  expect(percent()).toBe('· 100%')
  expect(footer.querySelector('[role=progressbar]')?.getAttribute('aria-valuenow')).toBe('100')
  await scrollTo(900)
  expect(footer.style.display).toBe('none')
  await tap(180, 500)
  expect(mark()).toBeNull()
  expect(footer.style.display).not.toBe('none')
})

it.each(['long', 'short', 'error'])('auto-shown footer navigates safely, hides during loading and resets for %s', async mode => {
  if (!Range.prototype.getBoundingClientRect) Object.defineProperty(Range.prototype, 'getBoundingClientRect', {
    configurable: true, value: () => new DOMRect(0, 100, 1, 1),
  })
  let release!: () => void
  const hold = new Promise<void>(resolve => { release = resolve })
  const { host, apiSave } = await open(false, hold, mode === 'error')
  apiSave.mockImplementation(async (_, data, version) => ({ book_id: id, chapter_index: data.chapter_index,
    char_offset: data.char_offset ?? 0, chapter_ratio: data.chapter_ratio ?? 0, version: version + 1 }))
  const { viewport, tap, settings } = tapFixture(host)
  const footer = host.querySelector<HTMLElement>('.reader-footer')!
  const buttons = () => [...footer.querySelectorAll<HTMLButtonElement>('button')]
  const percent = () => host.querySelector('.reader-chapter-mark-percent')
  let scrollHeight = 2000
  Object.defineProperty(viewport, 'scrollHeight', { configurable: true, get: () => scrollHeight })
  await tap(180, 500)
  viewport.scrollTop = 1000; viewport.dispatchEvent(new Event('scroll')); await nextTick()
  expect(footer.style.display).not.toBe('none')
  expect(buttons().map(b => b.disabled)).toEqual([false, false])
  buttons()[1]!.click()
  try {
    await vi.waitFor(() => expect(viewport.getAttribute('aria-busy')).toBe('true'))
    expect(footer.style.display).toBe('none')
    expect(percent()).toBeNull()
    expect(buttons().map(b => b.disabled)).toEqual([true, true])
    if (mode === 'short') scrollHeight = 1000 // geometry of the incoming short chapter, before restore
  } finally { release() }
  await vi.waitFor(() => expect(viewport.getAttribute('aria-busy')).toBe('false'))
  if (mode === 'error') {
    expect(host.querySelector('.reader-state[role=alert]')).not.toBeNull()
    expect(percent()).toBeNull()
    expect(footer.style.display).toBe('none')
    return
  }
  await vi.waitFor(() => expect(host.querySelector('.chapter-body')?.textContent).toBe('结尾'))
  expect(viewport.scrollTop).toBe(0)
  expect(host.querySelector('.chapter-end')?.textContent).toBe('本章完 · 已是最后一章')
  if (mode === 'long') {
    expect(footer.style.display).toBe('none')
    expect(percent()?.textContent).toBe('· 0%')
    scrollHeight = 1000
    viewport.dispatchEvent(new Event('scroll')); await nextTick()
  } // Short incoming content shows the footer immediately, without a scroll event.
  expect(footer.style.display).not.toBe('none')
  expect(percent()?.textContent).toBe('· 100%')
  expect(buttons().map(b => b.disabled)).toEqual([false, true])
  buttons()[0]!.click()
  await vi.waitFor(() => expect(host.querySelector('.chapter-body')?.textContent).toBe('中段'))
  await vi.waitFor(() => expect(settings.disabled).toBe(false))
  expect(footer.style.display).not.toBe('none')
  expect(buttons().map(b => b.disabled)).toEqual([false, false])
})
