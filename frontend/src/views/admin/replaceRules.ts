import { onScopeDispose, ref } from 'vue'
import { api } from '@/api/reader'
import { ApiError, errorText, getSession, getSessionGeneration, sessionEvents, type Model } from '@/api/client'
import { db } from '@/db/chapters'
export type RuleDraft = Model<'ReplaceRuleCreate'>
export const emptyRule = (): RuleDraft => ({ name: '', group_name: '默认', pattern: '', replacement: '', scope: 'content', is_enabled: true, order_index: 0 })
const utf8Encoder = new TextEncoder()
const utf8ByteLength = (text: string) => utf8Encoder.encode(text).length
export function ruleInput(draft: RuleDraft): RuleDraft {
  const value = { ...draft, name: draft.name.trim(), group_name: draft.group_name.trim() || '默认' }
  if (!value.name || !value.pattern) throw new Error('规则名称和表达式不能为空')
  for (const [text, limit] of [[value.name, 128], [value.group_name, 64]] as const) if (Array.from(text).length > limit) throw new Error('规则字段超过长度限制')
  if (utf8ByteLength(value.pattern) > 1024 || utf8ByteLength(value.replacement) > 1024) throw new Error('表达式和替换文本各自不能超过 1024 UTF-8 字节')
  if (!Number.isInteger(value.order_index) || value.order_index < -2147483648 || value.order_index > 2147483647) throw new Error('顺序必须是32位整数')
  return value
}
export function useReplaceRules(onSessionReset?: () => void) {
  let owner = getSession()?.user.id ?? '', sessionGen = getSessionGeneration()
  const items = ref<Model<'ReplaceRule'>[]>([]), busy = ref(false), error = ref(''), notice = ref(''), savedId = ref<string>()
  const listState = ref<'idle' | 'loading' | 'ready' | 'failed'>('idle')
  let generation = 0
  const valid = (token: number) => Boolean(owner) && token === generation && sessionGen === getSessionGeneration() && getSession()?.user.id === owner
  function sessionChanged() {
    const next = getSession()?.user.id ?? '', nextGen = getSessionGeneration()
    if (next === owner && nextGen === sessionGen) return
    generation++; owner = next; sessionGen = nextGen
    items.value = []; busy.value = false; error.value = ''; notice.value = ''; savedId.value = undefined; listState.value = 'idle'
    onSessionReset?.()
    if (owner) void load()
  }
  sessionEvents.addEventListener('change', sessionChanged)
  onScopeDispose(() => { generation++; owner = ''; sessionEvents.removeEventListener('change', sessionChanged) })
  async function load() {
    if (!valid(generation) || busy.value) return
    const token = generation; busy.value = true; error.value = ''; listState.value = 'loading'
    try { const list = await api.replaceRules(); if (valid(token)) { items.value = list; listState.value = 'ready' } }
    catch (e) { if (valid(token)) { error.value = errorText(e); listState.value = 'failed' } }
    finally { if (valid(token)) busy.value = false }
  }
  async function changed(token: number, operationOwner: string) {
    try { await db.chapters.where('owner').equals(operationOwner).delete(); if (valid(token)) notice.value = '已保存。重新打开章节后应用规则；净化后字数可能变化，请核对阅读位置。' }
    catch { if (valid(token)) notice.value = '服务端已保存，但本机正文缓存清理失败，请保持联网并重新打开章节' }
  }
  async function save(id: string | undefined, draft: RuleDraft) {
    if (!valid(generation) || busy.value) return false
    const token = generation, operationOwner = owner; error.value = ''; notice.value = ''
    try {
      const input = ruleInput(draft); busy.value = true
      const result = id ? await api.updateReplaceRule(id, input) : await api.createReplaceRule(input)
      if (!valid(token)) return false
      savedId.value = result.id
      items.value = [...items.value.filter(item => item.id !== result.id), result].sort((a, b) => a.order_index - b.order_index || (a.id < b.id ? -1 : a.id > b.id ? 1 : 0))
      await changed(token, operationOwner); return valid(token)
    } catch (e) { if (valid(token)) error.value = e instanceof ApiError && (e.status === 400 || e.status === 422) ? '服务端拒绝规则，请检查表达式与输入；草稿已保留' : errorText(e); return false }
    finally { if (valid(token)) busy.value = false }
  }
  async function remove(id: string) {
    if (!valid(generation) || busy.value) return false
    const token = generation, operationOwner = owner; busy.value = true; error.value = ''; notice.value = ''
    try {
      try { await api.deleteReplaceRule(id) } catch (e) { if (!(e instanceof ApiError && e.status === 404)) throw e }
      if (!valid(token)) return false
      items.value = items.value.filter(item => item.id !== id); await changed(token, operationOwner); return valid(token)
    } catch (e) { if (valid(token)) error.value = errorText(e); return false }
    finally { if (valid(token)) busy.value = false }
  }
  return { items, busy, listState, error, notice, savedId, load, save, remove }
}
