import { createApp, h, nextTick, ref, type App } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { api } from '@/api/reader'
import { setSession, type Model } from '@/api/client'
import ChapterOverrideDialog from './ChapterOverrideDialog.vue'

let app: App | undefined
let host: HTMLDivElement | undefined

async function open() {
  setSession({ access_token: 'synthetic-a', refresh_token: 'synthetic-r', token_type: 'Bearer', expires_in: 600,
    user: { id: 'fixture-owner', username: 'reader', role: 'user', token_version: 1, created_at: '' } })
  vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unexpected fetch'))))
  vi.spyOn(api, 'sources').mockResolvedValue({ total: 0, page: 1, page_size: 100, items: [] })
  for (const name of ['showModal', 'close'] as const) {
    if (!HTMLDialogElement.prototype[name]) Object.defineProperty(HTMLDialogElement.prototype, name, { configurable: true, value() {} })
    vi.spyOn(HTMLDialogElement.prototype, name).mockImplementation(function (this: HTMLDialogElement) {
      this.open = name === 'showModal'
    })
  }
  const index = ref(3), updated = vi.fn()
  const view = ref<InstanceType<typeof ChapterOverrideDialog>>()
  host = document.createElement('div')
  document.body.append(host)
  app = createApp({ render: () => h(ChapterOverrideDialog, {
    bookId: 'fixture-book', chapterIndex: index.value, chapterTitle: '样章', isOverridden: false,
    onUpdated: updated, ref: view,
  }) })
  app.mount(host)
  await view.value!.open()
  await nextTick()
  const dialog = host.querySelector('dialog')!
  const form = host.querySelector('form')!
  const input = host.querySelector<HTMLInputElement>('input[type="url"]')!
  input.value = 'https://chapter.fixture.invalid/edition/3'
  input.dispatchEvent(new Event('input'))
  return { index, updated, dialog, form, input, view }
}

afterEach(() => {
  app?.unmount()
  host?.remove()
  app = undefined
  host = undefined
  setSession(null)
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

const response = {
  book_id: 'fixture-book', chapter_index: 3, chapter_url: 'https://chapter.fixture.invalid/edition/3',
  source_id: 's', source_name: '样源', status: 'active', created_at: '', updated_at: '',
} as Model<'ChapterOverride'>

describe('TestOPT16OverrideChapterIdentity', () => {
  it('closes_and_clears_the_old_draft_on_chapter_change', async () => {
    const { index, dialog, input, view } = await open()
    expect(dialog.open).toBe(true)
    index.value = 4
    await nextTick()
    expect(dialog.open, 'OPT16_OVERRIDE_CHAPTER: stale draft dialog still open').toBe(false)
    await view.value!.open()
    await nextTick()
    expect(input.value).toBe('')
  })
  it('aborts_the_old_preview_wait_without_updating_the_new_chapter', async () => {
    const { index, form, updated } = await open()
    let resolve!: (value: Model<'ChapterOverride'>) => void
    const set = vi.spyOn(api, 'setChapterOverride').mockImplementation(() => new Promise(ok => { resolve = ok }))
    form.dispatchEvent(new Event('submit', { cancelable: true }))
    await vi.waitFor(() => expect(set).toHaveBeenCalledOnce())
    const signal = set.mock.calls[0]![3]!
    index.value = 4
    await nextTick()
    try { expect(signal.aborted, 'OPT16_OVERRIDE_CHAPTER: prior request not canceled').toBe(true) }
    finally { resolve(response) }
    await nextTick()
    expect(updated).not.toHaveBeenCalled()
  })
  it('keeps_the_unchanged_chapter_action_control', async () => {
    const { form, updated } = await open()
    const set = vi.spyOn(api, 'setChapterOverride').mockResolvedValue(response)
    form.dispatchEvent(new Event('submit', { cancelable: true }))
    await vi.waitFor(() => expect(updated).toHaveBeenCalledWith(3))
    expect(set).toHaveBeenCalledWith('fixture-book', 3, { chapter_url: 'https://chapter.fixture.invalid/edition/3' }, expect.any(AbortSignal))
  })
})
