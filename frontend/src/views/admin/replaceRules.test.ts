import 'fake-indexeddb/auto'
import { effectScope } from 'vue'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { api } from '@/api/reader'
import { ApiError, setSession, type Model } from '@/api/client'
import { db } from '@/db/chapters'
import { emptyRule, ruleInput, useReplaceRules, type RuleDraft } from './replaceRules'
const scopes: ReturnType<typeof effectScope>[] = []
const rule = (): Model<'ReplaceRule'> & RuleDraft => ({ ...emptyRule(), id: 'rule', name: '去除广告', pattern: '广告' })
function setup() { const scope = effectScope(); scopes.push(scope); return scope.run(useReplaceRules)! }
beforeEach(async () => { await db.chapters.clear(); setSession({ access_token: 'a', refresh_token: 'a', token_type: 'Bearer', expires_in: 900, user: { id: 'a', username: 'a', role: 'user', token_version: 1, created_at: '' } }) })
afterEach(() => { scopes.splice(0).forEach(s => s.stop()); setSession(null); vi.restoreAllMocks() })
it('validates lengths and order without interpreting a RE2 expression as JavaScript', () => {
  expect(() => ruleInput(emptyRule())).toThrow(); expect(() => ruleInput({ ...rule(), order_index: 1.5 })).toThrow()
  expect(ruleInput({ ...rule(), pattern: '(?P<word>广告)', replacement: '${word}', group_name: '' })).toMatchObject({ group_name: '默认', pattern: '(?P<word>广告)' })
})
it('preserves failed drafts and only invalidates cached chapters after successful writes', async () => {
  const state = setup(); const draft = { ...emptyRule(), name: 'test', pattern: '[' }
  const clear = vi.spyOn(db.chapters, 'where')
  vi.spyOn(api, 'createReplaceRule').mockRejectedValue(new ApiError(422, 'rule_execution_failed', null))
  expect(await state.save(undefined, draft)).toBe(false); expect(draft.pattern).toBe('['); expect(clear).not.toHaveBeenCalled(); expect(state.error.value).toContain('草稿已保留')
})
it('uses the actual returned ID even when names and patterns are duplicated', async () => {
  const state = setup(); vi.spyOn(api, 'replaceRules').mockResolvedValue([rule()]); await state.load()
  vi.spyOn(api, 'createReplaceRule').mockResolvedValue({ ...rule(), id: 'second' }); expect(await state.save(undefined, rule())).toBe(true); expect(state.savedId.value).toBe('second'); expect(state.items.value).toHaveLength(2)
})
it('clears only the current user chapters and keeps reading positions', async () => {
  const state = setup(); await db.chapters.bulkPut([{ key: 'a:book:0', owner: 'a', bookId: 'book', index: 0, context: 'x', content: {} as Model<'ChapterContent'> }, { key: 'b:book:0', owner: 'b', bookId: 'book', index: 0, context: 'x', content: {} as Model<'ChapterContent'> }])
  const positions = vi.spyOn(db.positions, 'delete'); vi.spyOn(api, 'createReplaceRule').mockResolvedValue(rule())
  await state.save(undefined, rule()); expect(await db.chapters.count()).toBe(1); expect((await db.chapters.toArray())[0]?.owner).toBe('b'); expect(positions).not.toHaveBeenCalled()
})
it('keeps records after failed deletion and reconciles an already deleted rule', async () => {
  const state = setup(); vi.spyOn(api, 'replaceRules').mockResolvedValue([rule()]); await state.load()
  vi.spyOn(api, 'deleteReplaceRule').mockRejectedValueOnce(new TypeError('offline')).mockRejectedValueOnce(new ApiError(404, 'not_found', null))
  expect(await state.remove('rule')).toBe(false); expect(state.items.value).toHaveLength(1); expect(await state.remove('rule')).toBe(true); expect(state.items.value).toHaveLength(0)
})
it('ignores a successful write returned after account logout', async () => {
  const state = setup(); let finish!: (v: Model<'ReplaceRule'>) => void
  vi.spyOn(api, 'createReplaceRule').mockImplementation(() => new Promise(resolve => { finish = resolve }))
  const request = state.save(undefined, rule()); setSession(null); finish(rule()); expect(await request).toBe(false); expect(state.items.value).toHaveLength(0)
})

it('distinguishes pending, empty, stale-list and failed states', async () => {
  const state = setup()
  let resolve!: (items: Model<'ReplaceRule'>[]) => void
  const read = vi.spyOn(api, 'replaceRules').mockImplementationOnce(() => new Promise(r => { resolve = r }))
  const first = state.load()
  expect(state.listState.value).toBe('loading')
  resolve([]); await first
  expect(state.listState.value).toBe('ready')
  expect(state.items.value).toEqual([])
  read.mockResolvedValueOnce([rule()]); await state.load()
  expect(state.items.value).toHaveLength(1)
  read.mockRejectedValueOnce(new TypeError('temporary offline')); await state.load()
  expect(state.listState.value).toBe('failed')
  expect(state.items.value).toHaveLength(1)
})

it('YLB-038 resets busy and reloads after same owner session recovery, then switches account', async () => {
  const state=setup()
  const read=vi.spyOn(api,'replaceRules').mockResolvedValue([rule()])
  await state.load()
  let finish!: (v:Model<'ReplaceRule'>)=>void
  vi.spyOn(api,'createReplaceRule').mockImplementation(()=>new Promise(resolve=>{finish=resolve}))
  const pending=state.save(undefined,rule())
  setSession(null)
  finish({...rule(),name:'old private rule'});expect(await pending).toBe(false)
  setSession({user:{id:'a',username:'a',role:'user',created_at:''},access_token:'a-restored'})
  await vi.waitFor(()=>expect(read).toHaveBeenCalledTimes(2))
  expect(state.busy.value).toBe(false)
  read.mockResolvedValue([])
  setSession({user:{id:'b',username:'b',role:'user',created_at:''},access_token:'b'})
  await vi.waitFor(()=>expect(state.listState.value).toBe('ready'))
  expect(state.items.value).toEqual([]);expect(state.savedId.value).toBeUndefined()
})
