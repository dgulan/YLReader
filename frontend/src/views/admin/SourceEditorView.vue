<script setup lang="ts">
import 'element-plus/dist/index.css'
import { computed, h, onBeforeUnmount, ref, watch } from 'vue'
import { useRoute, useRouter, onBeforeRouteLeave, onBeforeRouteUpdate } from 'vue-router'
import { ElButton, ElInput, ElAlert, ElForm, ElFormItem, ElSwitch, ElSelect, ElOption, ElMessageBox, ElTableV2, ElAutoResizer } from 'element-plus'
import { api } from '@/api/reader'
import { ApiError, errorText, getSession, getSessionGeneration, sessionEvents, type Model } from '@/api/client'
import { jsonObject, sourcePatch, sourceObjectText } from './sourceDraft'
const route = useRoute(), router = useRouter(), source = ref<Model<'Source'>>()
const name = ref(''), group = ref(''), enabled = ref(true), rules = ref('{}'), header = ref('{}'), error = ref(''), notice = ref(''), busy = ref(false), stale = ref(false)
const ruleType = ref<Model<'DebugRequest'>['rule_type']>('content'), rule = ref(''), input = ref(''), url = ref(''), debug = ref<Model<'DebugResult'>>(), debugError = ref(''), debugging = ref(false)
const sourceId = computed(() => typeof route.params.sourceId === 'string' ? route.params.sourceId : ''), readonly = computed(() => source.value?.book_source_type === 3)
const draftSignature = () => JSON.stringify([name.value, group.value, enabled.value, rules.value, header.value])
const savedDraft = ref('')
type SourceDraft={name:string;group:string;enabled:boolean;rules:string;header:string}
const blankDraft=():SourceDraft=>({name:'',group:'',enabled:true,rules:'{}',header:'{}'})
let savedObjects=blankDraft()
const currentDraft=():SourceDraft=>({name:name.value,group:group.value,enabled:enabled.value,rules:rules.value,header:header.value})
const snapshot=(s:Model<'Source'>):SourceDraft=>({name:s.book_source_name,group:s.book_source_group,enabled:s.enabled,rules:sourceObjectText(s,'rules'),header:sourceObjectText(s,'header')})
const signature=(d:SourceDraft)=>JSON.stringify([d.name,d.group,d.enabled,d.rules,d.header])
function applyDraft(d:SourceDraft){name.value=d.name;group.value=d.group;enabled.value=d.enabled;rules.value=d.rules;header.value=d.header}
function resetDebug(){ruleType.value='content';rule.value='';input.value='';url.value='';debug.value=undefined;debugError.value='';debugging.value=false}
let deleted = false
let generation = 0
let sessionOwner = getSession()?.user.id
let editorSessionGeneration=getSessionGeneration()
const sessionInvalidated = ref(false)
const ownsEditor = () => !sessionInvalidated.value && sessionOwner !== undefined && getSession()?.user.id === sessionOwner
function clearDraft() {
  source.value = undefined; name.value = ''; group.value = ''; enabled.value = true
  rules.value = '{}'; header.value = '{}'; savedDraft.value = ''; savedObjects = blankDraft(); stale.value = false
  notice.value = ''; error.value = ''; deleted = false
}
function onSessionChanged() {
  const nextOwner = getSession()?.user.id
  const nextGeneration=getSessionGeneration()
  if (nextOwner === sessionOwner && nextGeneration===editorSessionGeneration) return
  editorSessionGeneration=nextGeneration
  sessionOwner = nextOwner
  generation++
  // A retained view must never adopt a new session while it still has the previous route.
  sessionInvalidated.value = true
  clearDraft()
  busy.value = false
  ruleType.value = 'content'
  rule.value = ''; input.value = ''; url.value = ''
  debug.value = undefined; debugError.value = ''; debugging.value = false
  if (nextOwner && route.name === 'source-editor') void router.replace('/admin')
}
sessionEvents.addEventListener('change', onSessionChanged)
onBeforeUnmount(() => { generation++; sessionEvents.removeEventListener('change', onSessionChanged) })
const current = (token: number, id: string) => token === generation && id === sourceId.value && ownsEditor()
const editable = () => ownsEditor() && !busy.value && !readonly.value && source.value?.id === sourceId.value ? source.value : undefined
async function confirmLeave() {
  if (!ownsEditor() || deleted || !source.value || readonly.value || draftSignature() === savedDraft.value) return true
  if (busy.value) return false
  try { await ElMessageBox.confirm('书源修改尚未保存，离开会丢弃草稿。', '未保存的书源', { confirmButtonText: '丢弃草稿并离开', cancelButtonText: '继续编辑' }); return true } catch { return !ownsEditor() }
}
onBeforeRouteLeave(confirmLeave)
onBeforeRouteUpdate(confirmLeave)
const columns = [{ key: 'index', dataKey: 'index', title: '步骤', width: 70 }, { key: 'mode', dataKey: 'mode', title: '模式', width: 85 }, { key: 'expr', dataKey: 'expr', title: '表达式', width: 260 }, { key: 'output_preview', dataKey: 'output_preview', title: '输出预览', width: 300 }, { key: 'error_code', dataKey: 'error_code', title: '错误', width: 180 }]
async function load() {
  if (!ownsEditor() || !sourceId.value) return
  const token = ++generation, id = sourceId.value
  busy.value = true
  debugging.value = false
  debugError.value = ''
  debug.value = undefined
  try {
    const s = await api.source(id)
    if (!current(token, id) || s.id !== id) return
    source.value = s; name.value = s.book_source_name; group.value = s.book_source_group; enabled.value = s.enabled
    rules.value = sourceObjectText(s, 'rules'); header.value = sourceObjectText(s, 'header')
    savedObjects = currentDraft()
    savedDraft.value = draftSignature(); stale.value = false; error.value = ''
  } catch (e) { if (current(token, id)) error.value = errorText(e) }
  finally { if (current(token, id)) busy.value = false }
}
async function syncVersionKeepDraft() {
  const entity = editable()
  if (!entity) return
  const id = entity.id, token = generation
  busy.value = true
  try {
    const latest = await api.source(id)
    if (!current(token, id) || latest.id !== id) return
    const latestDraft=snapshot(latest), ours=currentDraft(), merged={...ours}, conflicts:string[]=[]
    const labels:Record<keyof SourceDraft,string>={name:'名称',group:'分组',enabled:'启用状态',rules:'解析规则',header:'请求头'}
    for(const key of Object.keys(latestDraft) as (keyof SourceDraft)[]){
      if(ours[key]===savedObjects[key])Object.assign(merged,{[key]:latestDraft[key]})
      else if(latestDraft[key]!==savedObjects[key] && latestDraft[key]!==ours[key])conflicts.push(labels[key])
    }
    applyDraft(merged);savedObjects=latestDraft;savedDraft.value=signature(latestDraft)
    source.value=latest;stale.value=false;error.value=''
    notice.value=`已同步服务端版本 v${latest.version}（保留当前草稿，可重新保存）`+(conflicts.length?'；以下字段存在冲突，已保留本机草稿：'+conflicts.join('、'):'')
  } catch (e) { if (current(token, id)) error.value = errorText(e) }
  finally { if (current(token, id)) busy.value = false }
}
async function reload() {
  if (!ownsEditor()) return
  const token = generation, id = sourceId.value
  try { await ElMessageBox.confirm('重新加载会丢弃当前未保存的修改。', '重新加载书源', { confirmButtonText: '丢弃草稿并重新加载', cancelButtonText: '保留草稿' }) }
  catch { return }
  if (current(token, id) && !busy.value) await load()
}
async function save() {
  const entity = editable()
  if (!entity) return
  const id = entity.id, token = generation
  busy.value = true; error.value = ''; notice.value = ''
  try {
    const patch = sourcePatch(entity.version, name.value, group.value, enabled.value, rules.value, header.value, savedObjects)
    const result = await api.updateSource(id, patch)
    if (!current(token, id) || result.id !== id) return
    source.value = result; savedObjects = currentDraft(); savedDraft.value = draftSignature(); notice.value = '书源已保存'; stale.value = false
  } catch (e) {
    if (!current(token, id)) return
    stale.value = e instanceof ApiError && e.status === 409
    error.value = stale.value ? '书源已被其他操作修改，草稿已保留；请重新加载后合并修改' : errorText(e)
  } finally { if (current(token, id)) busy.value = false }
}
async function remove() {
  const entity = editable()
  if (!entity) return
  const id = entity.id, token = generation
  try { await ElMessageBox.confirm('删除此书源后，关联的在线书可能需要重新选源。', '删除书源', { confirmButtonText: '确认删除', cancelButtonText: '取消', type: 'warning' }) }
  catch { return }
  if (!current(token, id) || editable()?.id !== id) return
  busy.value = true
  try {
    await api.deleteSource(id)
    if (!current(token, id)) return
    deleted = true
    await router.push('/admin')
  } catch (e) { if (current(token, id)) error.value = errorText(e) }
  finally { if (current(token, id)) busy.value = false }
}
const ruleLabels = { search: '搜索 (search)', explore: '发现 (explore)', book_info: '详情 (book_info)', toc: '目录 (toc)', content: '正文 (content)' } as const
// Validate both objects first; format only whitespace outside strings to preserve large number
// literals, escaped text and every unknown Legado field, without reserializing values.
function prettyObject(text: string, label: string, emptyObject = false) {
  const value = emptyObject && !text.trim() ? '{}' : text
  try { jsonObject(value) } catch { throw new Error(label + '格式无效（必须为 JSON 对象）') }
  const tokens = value.match(/"(?:\\.|[^"\\])*"|[{}\[\],:]|[^\s{}\[\],:"]+/g) ?? []
  let depth = 0
  const lines: string[] = []
  const newline = () => '\n' + '  '.repeat(depth)
  for (const [i, token] of tokens.entries()) {
    if (token === '{' || token === '[') {
      lines.push(token); depth++
      if (tokens[i + 1] !== '}' && tokens[i + 1] !== ']') lines.push(newline())
    } else if (token === '}' || token === ']') {
      depth--
      if (tokens[i - 1] !== '{' && tokens[i - 1] !== '[') lines.push(newline())
      lines.push(token)
    } else if (token === ',') lines.push(',', newline())
    else if (token === ':') lines.push(': ')
    else lines.push(token)
  }
  return lines.join('')
}
function formatDraft() {
  if (!editable()) return
  try {
    const nextRules = prettyObject(rules.value, '解析规则 JSON')
    const nextHeader = prettyObject(header.value, '请求头 JSON', true)
    rules.value = nextRules; header.value = nextHeader
    error.value = ''; notice.value = 'JSON 已格式化（尚未保存）'
  } catch (e) { error.value = errorText(e); notice.value = '' }
}
function fillCurrentRule() {
  if (!editable() || debugging.value) return
  try {
    const groups = jsonObject(rules.value)
    const fields: Record<keyof typeof ruleLabels, string[]> = {
      search: ['bookList'], explore: ['bookList'], book_info: ['init', 'name', 'author'],
      toc: ['chapterList', 'chapterName'], content: ['content'],
    }
    const group = ruleType.value === 'book_info' ? groups.bookInfo ?? groups.book_info : groups[ruleType.value]
    if (group && typeof group === 'object' && !Array.isArray(group)) {
      for (const key of fields[ruleType.value]) {
        const candidate = (group as Record<string, unknown>)[key]
        if (typeof candidate === 'string' && candidate.trim()) { rule.value = candidate; debugError.value = ''; return }
      }
    }
    debugError.value = '当前草稿没有对应主规则，保留已输入的调试规则'
  } catch { debugError.value = '解析规则 JSON 格式无效，保留已输入的调试规则' }
}
async function runDebug() {
  const id = sourceId.value, token = generation
  if (!ownsEditor() || source.value?.id !== id || readonly.value || debugging.value) return
  if (!rule.value.trim()) { debugError.value = '请输入规则'; return }
  if (!input.value.trim() && !url.value.trim()) { debugError.value = '请提供输入样本或请求 URL'; return }
  debugging.value = true
  debugError.value = ''
  debug.value = undefined
  try {
    const result = await api.debugSource(id, {
      rule_type: ruleType.value, rule: rule.value,
      ...(url.value.trim() ? { url: url.value.trim() } : {}),
      variables: input.value ? { html: input.value } : {}, max_preview_bytes: 4096,
    })
    if (current(token, id)) debug.value = result
  } catch (e) {
    if (current(token, id)) debugError.value = errorText(e)
  } finally {
    if (current(token, id)) debugging.value = false
  }
}
watch(sourceId, () => {
  clearDraft();resetDebug()
  void load()
}, { immediate: true, flush: 'sync' })
</script>
<template>
  <main class="page-width settings-density"><RouterLink to="/admin">← 书源列表</RouterLink><div class="page-heading"><div><h1>{{ source?.book_source_name ?? (sessionInvalidated ? '书源编辑' : '加载书源') }}</h1></div></div>
    <ElAlert v-if="sessionInvalidated" title="会话已变更，请返回书源列表重新打开。" type="info" :closable="false" />
    <ElAlert v-if="error" :title="error" type="error" :closable="false" /><div v-if="stale" class="button-row"><ElButton :disabled="busy" @click="syncVersionKeepDraft">同步最新版本号（保留草稿）</ElButton><ElButton :disabled="busy" @click="reload">重新加载服务端配置</ElButton></div><ElAlert v-if="notice" :title="notice" type="success" /><ElAlert v-if="readonly" title="本地书库虚拟源不可在此修改" type="info" />
    <p v-if="source" class="muted">健康度：失败 {{ source.failure_count ?? 0 }} 次 · 平均响应 {{ source.respond_time ?? 0 }} ms · 版本 v{{ source.version }}</p>
    <section class="surface"><h2>编辑书源</h2><ElForm label-position="top" :disabled="busy || readonly || !source" @submit.prevent="save"><ElFormItem label="名称"><ElInput v-model="name" aria-label="书源名称" maxlength="128" /></ElFormItem><ElFormItem label="分组"><ElInput v-model="group" aria-label="书源分组" maxlength="64" /></ElFormItem><ElFormItem label="地址"><ElInput :model-value="source?.book_source_url" disabled /></ElFormItem><ElFormItem label="启用"><ElSwitch v-model="enabled" aria-label="启用书源" /></ElFormItem><ElFormItem label="解析规则 JSON"><ElInput v-model="rules" aria-label="解析规则 JSON" type="textarea" :rows="10" /></ElFormItem><ElFormItem label="请求头 JSON"><ElInput v-model="header" aria-label="请求头 JSON" type="textarea" :rows="3" /></ElFormItem><div class="button-row editor-actions"><ElButton type="primary" native-type="submit" :disabled="stale">保存修改</ElButton><button type="button" class="json-format" :disabled="busy || readonly || !source || sessionInvalidated" @click="formatDraft">格式化 JSON</button><ElButton native-type="button" @click="reload">重新加载</ElButton><ElButton type="danger" plain native-type="button" @click="remove">删除书源</ElButton></div></ElForm></section>
    <section class="surface"><h2>规则调试</h2><p class="muted">使用已保存书源。填入样本时直接解析样本；没有样本时才请求指定 URL。</p><ElAlert v-if="!readonly && source && draftSignature() !== savedDraft" title="当前有未保存修改；规则调试将使用服务端已保存版本" type="info" :closable="false" /><ElAlert v-if="debugError" :title="debugError" type="error" :closable="false" /><ElForm label-position="top" :disabled="sessionInvalidated"><ElFormItem label="规则类型"><ElSelect v-model="ruleType" aria-label="规则类型"><ElOption v-for="(label, kind) in ruleLabels" :key="kind" :value="kind" :label="label" /></ElSelect></ElFormItem><ElFormItem label="规则"><div class="debug-rule-row"><ElInput v-model="rule" aria-label="调试规则" placeholder="例如 h1@text" /><button type="button" class="json-format" :disabled="busy || readonly || !source || debugging || sessionInvalidated" @click="fillCurrentRule">填入当前规则</button></div></ElFormItem><ElFormItem label="输入样本"><ElInput v-model="input" aria-label="输入样本" type="textarea" :rows="5" placeholder="粘贴 HTML、JSON 或文本" /></ElFormItem><ElFormItem label="请求 URL（无样本时使用）"><ElInput v-model="url" aria-label="调试 URL" /></ElFormItem><ElButton type="primary" :loading="debugging" :disabled="!source || readonly" @click="runDebug">运行调试</ElButton></ElForm><template v-if="debug"><p class="muted">Trace {{ debug.trace_id }} · {{ debug.total_elapsed_ms }} ms</p><ElAlert v-if="debug.steps.some(step => step.error_code)" title="规则执行中有失败步骤，请检查下方追踪" type="warning" :closable="false" /><pre class="debug-output">{{ debug.result_preview ?? '（无输出）' }}</pre><div class="debug-steps-table"><ElAutoResizer><template #default="{ height, width }"><ElTableV2 :columns="columns" :data="debug.steps" :height="height" :width="width" row-key="index" /></template></ElAutoResizer></div></template></section>
  </main>
</template>
<style scoped>.debug-output { white-space: pre-wrap; overflow-wrap: anywhere; max-height: 240px; overflow: auto; background: #eef1e9; padding: 16px; border-radius: var(--radius-control); }:deep(.el-alert) { margin-bottom: 16px; }
.json-format { min-height: var(--settings-control); margin: 0; border: 1px solid var(--btn-border); border-radius: var(--radius-control); background: var(--btn-bg); color: var(--btn-ink); box-shadow: var(--btn-shadow); padding: 6px 12px; cursor: pointer; }
.json-format:disabled { opacity: .45; cursor: default; }
.editor-actions { gap: 8px; }
.button-row :deep(.el-button + .el-button) { margin-left: 0; }
.debug-rule-row { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; width: 100%; min-width: 0; }
.debug-rule-row :deep(.el-input) { flex: 1 1 180px; min-width: 0; }
.debug-rule-row button { margin: 0; flex-shrink: 0; }
.debug-steps-table { height: 300px; min-width: 0; overflow: hidden; }
</style>
