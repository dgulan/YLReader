import { createApp, h, nextTick, ref, type App } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { api } from '@/api/reader'
import { setSession } from '@/api/client'
import BookmarksPanel from './BookmarksPanel.vue'

let app: App | undefined
let host: HTMLDivElement | undefined
async function setup() {
  setSession({ access_token: 'synthetic-a', refresh_token: 'synthetic-r', token_type: 'Bearer', expires_in: 600,
    user: { id: 'fixture-owner', username: 'reader', role: 'user', token_version: 1, created_at: '' } })
  vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unexpected fetch'))))
  for (const name of ['showModal', 'close'] as const) {
    if (!HTMLDialogElement.prototype[name]) Object.defineProperty(HTMLDialogElement.prototype, name, { configurable: true, value() {} })
    vi.spyOn(HTMLDialogElement.prototype, name).mockImplementation(function (this: HTMLDialogElement) {
      this.open = name === 'showModal'
    })
  }
  vi.spyOn(api, 'bookmarks').mockResolvedValue([])
  const save = vi.spyOn(api, 'createBookmark').mockResolvedValue({
    book_id: 'fixture-book', id: 'saved', chapter_index: 0, char_offset: 1, created_at: '',
  })
  const panel = ref<InstanceType<typeof BookmarksPanel>>()
  host = document.createElement('div')
  document.body.append(host)
  app = createApp({ render: () => h(BookmarksPanel, { ref: panel, total: 2, bookId: 'fixture-book' }) })
  app.mount(host)
  await panel.value!.open({ chapter_index: 0, char_offset: 1, chapter_title: '第一章' })
  await nextTick()
  const area = host.querySelector('textarea')!
  const form = host.querySelector('form')!
  const submit = form.querySelector<HTMLButtonElement>('button[type="submit"]')!
  const set = async (value: string) => { area.value = value; area.dispatchEvent(new Event('input')); await nextTick() }
  const attempt = () => form.dispatchEvent(new Event('submit', { cancelable: true }))
  return { area, submit, set, attempt, save }
}
afterEach(() => {
  app?.unmount(); host?.remove(); app = undefined; host = undefined
  setSession(null); vi.unstubAllGlobals(); vi.restoreAllMocks()
})
describe('TestOPT16BookmarkNoteCodePoints', () => {
  it('admits_four_thousand_supplementary_characters', async () => {
    const { area, submit, set, attempt, save } = await setup()
    const note = '😀'.repeat(4096)
    expect(area.maxLength, 'OPT16_BOOKMARK_CODEPOINTS: native cap truncates valid note').toBeGreaterThanOrEqual(note.length)
    await set(note)
    expect(submit.disabled).toBe(false)
    attempt()
    await vi.waitFor(() => expect(save).toHaveBeenCalledWith('fixture-book', expect.objectContaining({ note })))
  })
  it('explains_invalid_codepoint_count_without_discarding_draft', async () => {
    const { area, submit, set, attempt, save } = await setup()
    const note = '甲'.repeat(4097)
    await set(note)
    expect(submit.disabled, 'OPT16_BOOKMARK_CODEPOINTS: over-limit submission remains enabled').toBe(true)
    expect(area.value).toBe(note)
    expect(host?.textContent).toContain('书签备注最多 4096 个字符')
    attempt()
    await nextTick()
    expect(save).not.toHaveBeenCalled()
  })
  it('keeps_short_text_control', async () => {
    const { submit, set, attempt, save } = await setup()
    await set('读到这里😀')
    expect(submit.disabled).toBe(false)
    attempt()
    await vi.waitFor(() => expect(save).toHaveBeenCalledWith('fixture-book', expect.objectContaining({ note: '读到这里😀' })))
  })
})
