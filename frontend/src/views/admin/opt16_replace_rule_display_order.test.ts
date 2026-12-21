import 'fake-indexeddb/auto'
import { effectScope, type EffectScope } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { api } from '@/api/reader'
import { setSession, type Model } from '@/api/client'
import { emptyRule, useReplaceRules, type RuleDraft } from './replaceRules'

let scope: EffectScope | undefined
const first = '10000000-0000-4000-8000-000000000001'
const second = '20000000-0000-4000-8000-000000000002'
const last = '30000000-0000-4000-8000-000000000003'
const rule = (id: string, order_index: number): Model<'ReplaceRule'> & RuleDraft =>
  ({ ...emptyRule(), id, name: '净化样例', pattern: '样例', replacement: '正文', is_enabled: true, order_index })

async function open(list: Model<'ReplaceRule'>[]) {
  setSession({ access_token: 'fixture-a', refresh_token: 'fixture-r', token_type: 'Bearer', expires_in: 600,
    user: { id: 'fixture-rule-owner', username: 'reader', role: 'user', token_version: 1, created_at: '' } })
  vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unexpected fetch'))))
  const read = vi.spyOn(api, 'replaceRules').mockResolvedValue(list)
  scope = effectScope()
  const state = scope.run(useReplaceRules)!
  await state.load()
  return { state, read }
}
afterEach(() => { scope?.stop(); scope = undefined; setSession(null); vi.unstubAllGlobals(); vi.restoreAllMocks() })
describe('TestOPT16ReplacementRuleDisplayOrder', () => {
  it('keeps_uuid_order_when_editing_a_tied_rule', async () => {
    const { state } = await open([rule(first, 3), rule(second, 3)])
    const updated = { ...rule(first, 3), name: '已编辑' }
    vi.spyOn(api, 'updateReplaceRule').mockResolvedValue(updated)
    expect(await state.save(first, updated)).toBe(true)
    expect(state.items.value.map(r => r.id), 'OPT16_REPLACE_RULE_ORDER: edit moved tied rule').toEqual([first, second])
    expect(state.items.value[0]?.name).toBe('已编辑')
  })
  it('inserts_tied_created_rules_where_a_server_reread_displays_them', async () => {
    const { state, read } = await open([rule(second, 3), rule(last, 3)])
    vi.spyOn(api, 'createReplaceRule').mockResolvedValue(rule(first, 3))
    expect(await state.save(undefined, rule(first, 3))).toBe(true)
    const immediate = state.items.value.map(r => r.id)
    read.mockResolvedValue([rule(first, 3), rule(second, 3), rule(last, 3)])
    await state.load()
    expect(immediate, 'OPT16_REPLACE_RULE_ORDER: save and server reload differed').toEqual(state.items.value.map(r => r.id))
  })
  it('retains_order_index_priority_before_uuid_control', async () => {
    const { state } = await open([rule(first, 3), rule(second, 6)])
    vi.spyOn(api, 'createReplaceRule').mockResolvedValue(rule(last, -1))
    expect(await state.save(undefined, rule(last, -1))).toBe(true)
    expect(state.items.value.map(r => r.id)).toEqual([last, first, second])
  })
})
