import { effectScope, type EffectScope } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { api } from '@/api/reader'
import { setSession, type Model } from '@/api/client'
import { useSourceImport } from './sourceImport'

let scope: EffectScope | undefined
const preview: Model<'ImportResult'> = { imported: 0, updated: 0, skipped: 0, failed: [], dry_run: true }
const duplicate = { book_source_url: 'https://target-source.fixture.invalid', book_source_name: '旧规则' }

async function importing(input: string, approve: boolean) {
  setSession({ access_token: 'fixture-a', refresh_token: 'fixture-r', token_type: 'Bearer', expires_in: 600,
    user: { id: 'fixture-import', username: 'reader', role: 'user', token_version: 1, created_at: '' } })
  vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unexpected fetch'))))
  const confirm = vi.fn().mockResolvedValue(approve)
  const send = vi.spyOn(api, 'importSources')
    .mockResolvedValueOnce(preview)
    .mockResolvedValueOnce({ ...preview, dry_run: false, skipped: 1, duplicate_count: 1, imported: 1, duplicates: [duplicate] })
    .mockResolvedValueOnce({ ...preview, dry_run: false, updated: 1 })
  scope = effectScope()
  const state = scope.run(() => useSourceImport(async () => undefined, confirm))!
  state.text.value = input
  await state.importText(true)
  await state.importText(false)
  expect(send.mock.calls.slice(0, 2)).toEqual([[input, true, 'skip'], [input, false, 'skip']])
  expect(confirm).toHaveBeenCalledOnce()
  return { send, state }
}

afterEach(() => { scope?.stop(); scope = undefined; setSession(null); vi.unstubAllGlobals(); vi.restoreAllMocks() })
describe('TestOPT16SourceOverwriteOriginalJSON', () => {
  it('keeps_exact_duplicate_tokens_and_never_uploads_neighbour_rows_as_overwrites', async () => {
    const selected = '{"bookSourceUrl":"https://target-source.fixture.invalid","huge":9223372036854775807,"private":{"nested":[{"label":"}, [quoted]","another":"backslash\\\\and comma,"},3.00]}}'
    const neighbor = '{"bookSourceUrl":"https://neighbor.fixture.invalid","huge":5}'
    const { send } = await importing('[\n ' + neighbor + ', \n ' + selected + '\n]', true)
    expect(send.mock.calls[2], 'OPT16_SOURCE_OVERWRITE_RAW: lossy duplicate payload').toEqual(['[' + selected + ']', false, 'overwrite'])
    expect(send).toHaveBeenCalledTimes(3)
  })
  it('keeps_original_numeric_spelling_for_a_single_source', async () => {
    const selected = '{"bookSourceUrl":"https://target-source.fixture.invalid","large":9007199254740993,"decimal":1.2300}'
    const { send } = await importing(selected, true)
    expect(send.mock.calls[2], 'OPT16_SOURCE_OVERWRITE_RAW: single-row numeric spelling changed').toEqual(['[' + selected + ']', false, 'overwrite'])
  })
  it('never_sends_overwrite_without_user_confirmation', async () => {
    const { send } = await importing('{"bookSourceUrl":"https://target-source.fixture.invalid","large":9007199254740993}', false)
    expect(send).toHaveBeenCalledTimes(2)
  })
})
