import { effectScope, ref } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError, setSession, type Model } from '@/api/client'
import { api } from '@/api/reader'
import { useBookEditor } from './bookEditor'

const old: Model<'BookSourceMapping'> = { id: 'old', book_id: 'book', source_id: 'first', book_url: 'https://first.example/book', sync_status: 'active' }
const added: Model<'BookSourceMapping'> = { id: 'new', book_id: 'book', source_id: 'backup', book_url: 'https://second.example/book', sync_status: 'pending' }
const scopes: ReturnType<typeof effectScope>[] = []
beforeEach(() => {
  setSession({ access_token: 'fixture', refresh_token: 'fixture', token_type: 'Bearer', expires_in: 900, user: { id: 'fixture-owner', username: 'fixture', role: 'user', token_version: 1, created_at: '' } })
  vi.spyOn(api, 'book').mockResolvedValue({ id: 'book', book_type: 'online', name: '读本', author: '', status: 'unknown', version: 1, total_chapters: 1, active_source_id: null } as Model<'Book'>)
  vi.spyOn(api, 'sources').mockResolvedValue({ items: [], page: 1, page_size: 100, total: 0 })
})
afterEach(() => {
  scopes.splice(0).forEach(scope => scope.stop())
  setSession(null)
  vi.restoreAllMocks()
})
async function loadEditor() {
  const scope = effectScope()
  scopes.push(scope)
  const editor = scope.run(() => useBookEditor(ref('book')))!
  await editor.load()
  expect(editor.mappings.value).toEqual([old])
  return editor
}
describe('TestOPT17BackupMappingConfirmed', () => {
  it('keeps_the_confirmed_mapping_when_list_refresh_fails', async () => {
    const list = vi.spyOn(api, 'mappings').mockResolvedValueOnce([old]).mockRejectedValueOnce(new TypeError('refresh offline'))
    const write = vi.spyOn(api, 'addMapping').mockResolvedValueOnce(added)
    const editor = await loadEditor()
    expect(await editor.addBackupMapping(added.source_id, added.book_url), 'OPT17_MAPPING_CONFIRMED: POST already acknowledged by server').toBe(true)
    expect(editor.mappings.value).toEqual([old, added])
    expect(editor.mappingNotice.value).toContain('列表未能刷新')
    expect(editor.mappingError.value).toBe('')
    expect(write).toHaveBeenCalledTimes(1)
    expect(list).toHaveBeenCalledTimes(2)
    expect(editor.mappingBusy.value).toBe(false)
  })
  it('does_not_commit_locally_when_post_fails', async () => {
    const list = vi.spyOn(api, 'mappings').mockResolvedValue([old])
    const write = vi.spyOn(api, 'addMapping').mockRejectedValueOnce(new ApiError(409, 'conflict', null))
    const editor = await loadEditor()
    expect(await editor.addBackupMapping(added.source_id, added.book_url)).toBe(false)
    expect(editor.mappings.value).toEqual([old])
    expect(editor.mappingNotice.value).toBe('')
    expect(editor.mappingError.value).not.toBe('')
    expect(write).toHaveBeenCalledTimes(1)
    expect(list).toHaveBeenCalledTimes(1)
  })
  it('uses_the_refreshed_list_when_both_requests_work', async () => {
    const fresh = { ...added, source_name: '备用书源' }
    vi.spyOn(api, 'mappings').mockResolvedValueOnce([old]).mockResolvedValueOnce([fresh, old])
    vi.spyOn(api, 'addMapping').mockResolvedValueOnce(added)
    const editor = await loadEditor()
    expect(await editor.addBackupMapping(added.source_id, added.book_url)).toBe(true)
    expect(editor.mappings.value).toEqual([fresh, old])
    expect(editor.mappingNotice.value).toBe('已添加备用书源绑定')
  })
})
