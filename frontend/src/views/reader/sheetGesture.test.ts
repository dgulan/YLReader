import 'fake-indexeddb/auto'
import { createApp, h, nextTick, type App } from 'vue'
import { createPinia } from 'pinia'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { api } from '@/api/reader'
import { setSession, type Model } from '@/api/client'
import { db } from '@/db/chapters'
import ReaderView from './ReaderView.vue'
import {
  beginSheetDrag,
  isInteractiveSheetTarget,
  shouldDismissSheet,
  updateSheetDrag,
} from './sheetGesture'

describe('sheetGesture (UI-11 bottom-sheet pull-to-dismiss)', () => {
  it('ignores non-header drags when internal scroll container is scrolled down', () => {
    expect(beginSheetDrag(1, { x: 100, y: 200, time: 0 }, { fromHeader: false, scrollTop: 12 })).toBeNull()
    expect(beginSheetDrag(1, { x: 100, y: 200, time: 0 }, { fromHeader: true, scrollTop: 48 })).not.toBeNull()
    expect(beginSheetDrag(1, { x: 100, y: 200, time: 0 }, { fromHeader: false, scrollTop: 0 })).not.toBeNull()
  })

  it('cancels horizontal and upward gestures to stay mutually exclusive with page swipe and scroll', () => {
    const start = beginSheetDrag(1, { x: 100, y: 200, time: 0 }, { fromHeader: true, scrollTop: 0 })!
    // Small movement within slop -> ignore
    expect(updateSheetDrag(start, 1, { x: 103, y: 204, time: 16 }, 0)).toEqual({ action: 'ignore' })
    // Horizontal swipe -> cancel immediately
    expect(updateSheetDrag(start, 1, { x: 140, y: 210, time: 30 }, 0)).toEqual({ action: 'cancel' })
    // Upward scroll -> cancel immediately
    expect(updateSheetDrag(start, 1, { x: 100, y: 180, time: 30 }, 0)).toEqual({ action: 'cancel' })
    // Different pointer id -> ignore
    expect(updateSheetDrag(start, 2, { x: 100, y: 260, time: 30 }, 0)).toEqual({ action: 'ignore' })
  })

  it('dismisses on distance threshold and snaps back below threshold when released slowly', () => {
    let session = beginSheetDrag(1, { x: 120, y: 300, time: 0 }, { fromHeader: true, scrollTop: 0 })!
    const movedShort = updateSheetDrag(session, 1, { x: 122, y: 342, time: 260 }, 0)
    expect(movedShort.action).toBe('drag')
    if (movedShort.action !== 'drag') return
    expect(movedShort.session.offset).toBe(42)
    expect(shouldDismissSheet(movedShort.session, { x: 122, y: 342, time: 260 }, 300)).toBe(false)

    const movedFar = updateSheetDrag(movedShort.session, 1, { x: 122, y: 392, time: 500 }, 0)
    expect(movedFar.action).toBe('drag')
    if (movedFar.action !== 'drag') return
    expect(movedFar.session.offset).toBe(92)
    expect(shouldDismissSheet(movedFar.session, { x: 122, y: 392, time: 500 }, 300)).toBe(true)
  })

  it('dismisses on fast downward flick but snaps back if user pauses after flicking', () => {
    const start = beginSheetDrag(1, { x: 100, y: 300, time: 0 }, { fromHeader: false, scrollTop: 0 })!
    const fast = updateSheetDrag(start, 1, { x: 102, y: 336, time: 50 }, 0)
    expect(fast.action).toBe('drag')
    if (fast.action !== 'drag') return
    // Immediate release: 36px in 50ms = 0.72 px/ms >= 0.45 -> dismiss
    expect(shouldDismissSheet(fast.session, { x: 102, y: 336, time: 55 }, 320)).toBe(true)
    // User holds finger still for 250ms before releasing -> cancel flick, snap back
    expect(shouldDismissSheet(fast.session, { x: 102, y: 336, time: 300 }, 320)).toBe(false)
  })

  it('never intercepts interactive controls inside the settings sheet', () => {
    const btn = document.createElement('button')
    const span = document.createElement('span')
    btn.appendChild(span)
    const select = document.createElement('select')
    const div = document.createElement('div')
    expect(isInteractiveSheetTarget(btn)).toBe(true)
    expect(isInteractiveSheetTarget(span)).toBe(true)
    expect(isInteractiveSheetTarget(select)).toBe(true)
    expect(isInteractiveSheetTarget(div)).toBe(false)
    expect(isInteractiveSheetTarget(null)).toBe(false)
  })
})

describe('ReaderView bottom-sheet pull-to-dismiss integration (UI-11)', () => {
  let app: App | undefined
  let host: HTMLDivElement | undefined

  afterEach(() => {
    app?.unmount()
    host?.remove()
    app = undefined
    host = undefined
    setSession(null)
    vi.unstubAllGlobals()
    vi.restoreAllMocks()
  })

  function pointer(type: string, x: number, y: number, time: number, pointerId = 1) {
    const ev = new Event(type, { bubbles: true, cancelable: true })
    Object.defineProperties(ev, {
      pointerId: { value: pointerId },
      clientX: { value: x },
      clientY: { value: y },
      isPrimary: { value: true },
      button: { value: 0 },
      pointerType: { value: 'touch' },
      timeStamp: { value: time },
    })
    return ev
  }

  async function mountReader() {
    for (const name of ['showModal', 'close'] as const) {
      if (!HTMLDialogElement.prototype[name]) {
        Object.defineProperty(HTMLDialogElement.prototype, name, {
          configurable: true,
          value(this: HTMLDialogElement) { this.open = name === 'showModal' },
        })
      }
    }
    await db.open()
    await Promise.all([db.books.clear(), db.chapters.clear(), db.positions.clear(), db.preferences.clear()])
    const owner = 'sheet-owner', id = 'sheet-book', source = 'sheet-source'
    const rows: Model<'Chapter'>[] = ['第一章', '第二章'].map((title, at) => ({
      id: at + 1, title, chapter_index: at, sort_order: at, normalized_title: 'n:' + (at + 1),
      is_volume: false, is_overridden: false, word_count: 8, url: 'https://sheet.fixture.invalid/' + at,
    }))
    setSession({
      access_token: 'fixture-a', refresh_token: 'fixture-r', token_type: 'Bearer', expires_in: 600,
      user: { id: owner, username: 'reader', role: 'user', token_version: 1, created_at: '' },
    })
    vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unexpected fetch'))))
    vi.spyOn(api, 'settings').mockResolvedValue({})
    vi.spyOn(api, 'replaceRules').mockResolvedValue([])
    vi.spyOn(api, 'book').mockResolvedValue({
      id, name: '抽屉测试', book_type: 'online', status: 'serializing', active_source_id: source, total_chapters: 2, version: 1,
    } as Model<'Book'>)
    vi.spyOn(api, 'chapters').mockResolvedValue({ book_id: id, source_id: source, total: 2, items: rows })
    vi.spyOn(api, 'progress').mockResolvedValue({ book_id: id, chapter_index: 0, char_offset: 0, chapter_ratio: 0, version: 1 })
    vi.spyOn(api, 'content').mockImplementation(async (_, index) => ({
      chapter: rows[index]!, content: rows[index]!.title, cached: false, word_count: 3, source_id: source, is_overridden: false,
      prev_chapter_index: index > 0 ? index - 1 : undefined,
      next_chapter_index: index < 1 ? index + 1 : undefined,
    }))
    const router = createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/bookshelf', name: 'bookshelf', component: { render: () => h('div') } },
        { path: '/reader/:bookId', name: 'reader', component: ReaderView },
      ],
    })
    await router.push('/reader/' + id)
    host = document.createElement('div')
    document.body.append(host)
    app = createApp({ render: () => h(RouterView) })
    app.use(createPinia()).use(router).mount(host)
    await vi.waitFor(() => expect(host?.querySelector('.chapter-body')?.textContent).toBe('第一章'))
    await vi.waitFor(() => expect(host?.querySelector<HTMLButtonElement>('.reader-settings-toggle')?.disabled).toBe(false))
    return host
  }

  it('tracks live translateY, snaps back on short drag, ignores scrolled body/horizontal drags, and closes on pull-to-dismiss', async () => {
    const root = await mountReader()
    root.querySelector<HTMLButtonElement>('.reader-settings-toggle')!.click()
    await nextTick()
    const sheet = root.querySelector<HTMLElement>('#reader-settings')!
    const handle = root.querySelector<HTMLElement>('.reader-settings-handle')!
    const scrollBox = root.querySelector<HTMLElement>('.reader-settings-scroll')!
    expect(sheet).not.toBeNull()
    expect(handle).not.toBeNull()
    vi.spyOn(sheet, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 400, 390, 300))

    // 1. Scrolled body ignores pull-to-dismiss
    Object.defineProperty(scrollBox, 'scrollTop', { value: 30, configurable: true, writable: true })
    scrollBox.dispatchEvent(pointer('pointerdown', 180, 450, 0))
    scrollBox.dispatchEvent(pointer('pointermove', 180, 560, 100))
    scrollBox.dispatchEvent(pointer('pointerup', 180, 560, 120))
    await nextTick()
    expect(root.querySelector('#reader-settings')).not.toBeNull()

    // 2. Horizontal swipe on handle yields and keeps sheet open
    handle.dispatchEvent(pointer('pointerdown', 180, 410, 200))
    handle.dispatchEvent(pointer('pointermove', 260, 416, 240))
    handle.dispatchEvent(pointer('pointerup', 260, 416, 260))
    await nextTick()
    expect(root.querySelector('#reader-settings')).not.toBeNull()
    expect(root.querySelector('.chapter-body')?.textContent).toBe('第一章')

    // 3. Short slow downward drag tracks translateY then snaps back cleanly
    handle.dispatchEvent(pointer('pointerdown', 180, 410, 300))
    handle.dispatchEvent(pointer('pointermove', 182, 445, 520))
    await nextTick()
    expect(sheet.classList.contains('dragging')).toBe(true)
    expect(sheet.style.transform).toBe('translateY(35px)')
    handle.dispatchEvent(pointer('pointerup', 182, 445, 560))
    await nextTick()
    expect(sheet.classList.contains('dragging')).toBe(false)
    expect(sheet.style.transform).toBe('')
    expect(root.querySelector('#reader-settings')).not.toBeNull()

    // 4. Drag past distance threshold closes the settings sheet cleanly
    handle.dispatchEvent(pointer('pointerdown', 180, 410, 600))
    handle.dispatchEvent(pointer('pointermove', 180, 510, 750))
    await nextTick()
    expect(sheet.style.transform).toBe('translateY(100px)')
    handle.dispatchEvent(pointer('pointerup', 180, 510, 780))
    await nextTick()
    expect(root.querySelector('#reader-settings')).toBeNull()
  })
})
