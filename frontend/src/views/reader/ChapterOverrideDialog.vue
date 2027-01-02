<script setup lang="ts">
import { ref, watch, onScopeDispose } from 'vue'
import { api } from '@/api/reader'
import { anySignal, withDeadline } from '@/api/deadline'
import { loadSourceChoices } from '@/api/sourceChoices'
import { errorText, getSession, getSessionGeneration, sessionEvents, type Model } from '@/api/client'

import { createMutationFence, definiteMutationRejection, definiteOverrideTrialRejection } from './mutationFence'
const fence = createMutationFence(), blocked = ref(false)
const unresolved = '操作结果未确认，请关闭后重新核对'

const props = defineProps<{
  bookId: string
  chapterIndex: number
  chapterTitle: string
  isOverridden: boolean
  stale?: boolean
  activeSourceId?: string | null
  activeChapterUrl?: string
  overrideRevision?: string
}>()

const emit = defineEmits<{ updated: [chapterIndex: number] }>()

const dialog = ref<HTMLDialogElement>()
const sources = ref<Model<'Source'>[]>([])
const chapterUrl = ref('')
const sourceId = ref('')
const preview = ref<Model<'ChapterOverride'> | undefined>()
const error = ref('')
const busy = ref(false), initialLoading = ref(false)

let generation = 0
let openedOwner = ''
let openedSession = -1
let controller = new AbortController()

function reset() {
  generation++
  controller.abort()
  controller = new AbortController()
  openedOwner = ''; openedSession = -1; blocked.value = false
  sources.value = []
  chapterUrl.value = ''
  sourceId.value = ''
  preview.value = undefined
  error.value = ''
  busy.value = false; initialLoading.value=false
}

function close() {
  reset()
  dialog.value?.close()
}

watch([() => props.bookId, () => props.chapterIndex], close, { flush: 'sync' })
function sessionChanged() { if (openedOwner && (openedOwner !== getSession()?.user.id || openedSession !== getSessionGeneration())) close() }
sessionEvents.addEventListener('change', sessionChanged)
onScopeDispose(() => { sessionEvents.removeEventListener('change', sessionChanged); close() })

function snapshot() {
  const token = generation
  const book = props.bookId
  const index = props.chapterIndex
  const activeSourceId = props.activeSourceId ?? undefined
  const activeChapterUrl = props.activeChapterUrl?.trim() || undefined
  const owner = openedOwner, session = openedSession
  const signal = controller.signal
  return {
    book,
    index,
    activeSourceId,
    activeChapterUrl,
    key: fence.key(owner, book, 'override:'+index),
    signal,
    valid: () =>
      Boolean(owner) &&
      owner === getSession()?.user.id && session === getSessionGeneration() &&
      token === generation &&
      book === props.bookId &&
      index === props.chapterIndex &&
      !signal.aborted,
  }
}

async function open() {
  reset()
  openedOwner = getSession()?.user.id ?? ''; openedSession = getSessionGeneration()
  const at = snapshot()
  if (!at.valid()) {
    dialog.value?.close()
    return
  }
  dialog.value?.showModal()
  blocked.value=Boolean(fence.get(at.key)); busy.value = true; initialLoading.value=true
  try {
    const readController=new AbortController(), readSignal=anySignal([at.signal,readController.signal])
    const pending=loadSourceChoices(()=>at.valid()&&!readSignal.aborted,readSignal)
    const choices=await withDeadline(signal=>{signal.addEventListener('abort',()=>readController.abort(signal.reason),{once:true});return pending})
    if (at.valid()) sources.value = choices
    const uncertain = fence.get(at.key)
    if (at.valid() && uncertain) {
      blocked.value = true
      const toc = await withDeadline(signal => api.chapters(at.book, false, undefined, anySignal([at.signal,signal])))
      if (!at.valid()) return
      const row = toc.items.find(row => row.chapter_index === at.index && !row.is_volume)
      if (row && (uncertain.kind === 'clear' ? !row.is_overridden && !row.override_status :
          row.is_overridden && row.override_url === uncertain.url && (!uncertain.source || row.override_source_id === uncertain.source))) {
        fence.complete(at.key,uncertain); const index=at.index; close(); emit('updated',index)
      } else error.value = unresolved
    }
  } catch (e) {
    if (at.valid()) error.value = blocked.value ? unresolved + '：' + errorText(e) : errorText(e)
  } finally {
    if (at.valid()) {busy.value=false;initialLoading.value=false}
  }
}

async function submitOverride() {
  const at = snapshot()
  const url = chapterUrl.value.trim()
  if (!at.valid() || busy.value || fence.get(at.key)) return
  if (!/^https?:\/\//i.test(url)) {
    error.value = '请输入以 http:// 或 https:// 开头的章节网页地址'
    return
  }
  busy.value = true
  error.value = ''
  const intent = fence.begin(at.key,{kind:'override',url,source:sourceId.value||undefined}); blocked.value=true
  try {
    const payload: Model<'ChapterOverrideCreate'> = {
      chapter_url: url,
      ...(sourceId.value ? { source_id: sourceId.value } : {}),
      ...(at.activeSourceId ? { active_source_id: at.activeSourceId } : {}),
      ...(at.activeChapterUrl ? { active_chapter_url: at.activeChapterUrl } : {}),
    }
    const result = await withDeadline(signal => api.setChapterOverride(at.book, at.index, payload, anySignal([at.signal, signal])))
    fence.complete(at.key,intent)
    if (!at.valid()) return
    blocked.value=false
    preview.value = result
    emit('updated', at.index)
  } catch (e) {
    if (definiteMutationRejection(e) || (at.valid() && definiteOverrideTrialRejection(e))) fence.complete(at.key,intent)
    if (at.valid()) { blocked.value=Boolean(fence.get(at.key)); error.value = blocked.value ? unresolved : errorText(e) }
  } finally {
    if (at.valid()) busy.value = false
  }
}

async function clearOverride() {
  const at = snapshot()
  const revision = props.overrideRevision
  if (!revision) {
    error.value = '请刷新本章后再清除覆盖'
    return
  }
  if (!at.valid() || busy.value || fence.get(at.key)) return
  busy.value = true
  error.value = ''
  const intent = fence.begin(at.key,{kind:'clear'}); blocked.value=true
  try {
    await withDeadline(signal => api.deleteChapterOverride(at.book, at.index, anySignal([at.signal, signal]), revision))
    fence.complete(at.key,intent)
    if (!at.valid()) return
    blocked.value=false
    const target = at.index
    close()
    emit('updated', target)
  } catch (e) {
    if (definiteMutationRejection(e)) fence.complete(at.key,intent)
    if (at.valid()) { blocked.value=Boolean(fence.get(at.key)); error.value = blocked.value ? unresolved : errorText(e) }
  } finally {
    if (at.valid()) busy.value = false
  }
}

defineExpose({ open })
</script>

<template>
  <dialog
    ref="dialog"
    class="override-dialog"
    aria-labelledby="override-title"
    @cancel="busy && !initialLoading ? $event.preventDefault() : close()"
    @close="!dialog?.open && reset()"
  >
    <header>
      <h2 id="override-title">单章换源</h2>
      <button type="button" autofocus :disabled="busy && !initialLoading" @click="close">关闭</button>
    </header>
    <p class="override-meta">当前第 {{ chapterIndex + 1 }} 章：{{ chapterTitle }}</p>
    <p v-if="stale" class="override-badge">单章覆盖已失效，当前使用原书源</p>
    <p v-else-if="isOverridden" class="override-badge">本章当前正在使用单章源覆盖</p>
    <p v-if="error" role="alert">{{ error }}</p>

    <form class="override-form" @submit.prevent="submitOverride">
      <label>
        <span>目标章节 URL</span>
        <input
          v-model="chapterUrl"
          type="url"
          placeholder="https://example.com/book/chapter-1"
          :disabled="busy"
          required
        />
      </label>
      <label>
        <span>指定书源（可选，留空则按域名自动匹配）</span>
        <select v-model="sourceId" :disabled="busy">
          <option value="">自动按 URL 域名匹配</option>
          <option v-for="s in sources" :key="s.id" :value="s.id">{{ s.book_source_name }}</option>
        </select>
      </label>
      <div class="override-actions">
        <button type="submit" :disabled="busy || blocked">{{ busy ? '正在试抓…' : '试抓并应用覆盖' }}</button>
        <button v-if="isOverridden || stale" type="button" :disabled="busy || blocked" @click="clearOverride">清除本章覆盖</button>
      </div>
    </form>

    <section v-if="preview" class="override-preview" aria-label="试抓正文预览">
      <p class="override-meta">已生效 · 书源：{{ preview.source_name }} · 状态：{{ preview.status }}</p>
      <pre>{{ preview.content_preview || '（正文试抓为空）' }}</pre>
    </section>
  </dialog>
</template>

<style scoped>
.override-dialog {
  width: min(560px, 95vw);
  max-height: 90dvh;
  overflow: auto;
  background: var(--reader-bg);
  color: var(--reader-ink);
  border: 1px solid #8885;
  border-radius: 16px;
  padding: 20px;
}
.override-dialog::backdrop { background: #10282077; }
header { display: flex; justify-content: space-between; align-items: center; margin-bottom: 10px; }
h2 { font-size: 18px; margin: 0; }
.override-meta { font-size: 12px; color: var(--reader-muted); margin: 4px 0 12px; overflow-wrap: anywhere; }
.override-badge { font-size: 12px; padding: 6px 10px; border-radius: 6px; background: #8882; margin: 0 0 12px; }
.override-form { display: flex; flex-direction: column; gap: 12px; }
label { display: flex; flex-direction: column; gap: 6px; font-size: 12px; }
input, select, button {
  border: 1px solid #8885;
  border-radius: 8px;
  padding: 9px 12px;
  background: transparent;
  color: inherit;
  font-size: 13px;
}
button { cursor: pointer; }
button:disabled { opacity: .4; cursor: default; }
.override-actions { display: flex; flex-wrap: wrap; gap: 10px; }
[role=alert] { color: #b06437; font-size: 12px; }
.override-preview { margin-top: 16px; border-top: 1px solid #8883; padding-top: 12px; }
.override-preview pre {
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  font-size: 12px;
  line-height: 1.7;
  max-height: 220px;
  overflow: auto;
  margin: 0;
  padding: 10px;
  border-radius: 6px;
  background: #8881;
}
@media (max-width: 650px), (pointer: coarse) {
  .override-dialog { padding: 14px; }
  button { min-height: 44px; }
  input, select { min-height: 44px; font-size: 16px; }
}
@media (prefers-reduced-motion: no-preference) {
  .override-dialog {
    opacity: 0;
    transform: scale(0.96) translateY(6px);
    transition: opacity 180ms var(--ease-out-ui, cubic-bezier(0.23, 1, 0.32, 1)), transform 180ms var(--ease-out-ui, cubic-bezier(0.23, 1, 0.32, 1)), overlay 180ms allow-discrete, display 180ms allow-discrete;
  }
  .override-dialog[open] { opacity: 1; transform: none; }
  .override-dialog::backdrop {
    opacity: 0;
    transition: opacity 180ms var(--ease-out-ui, cubic-bezier(0.23, 1, 0.32, 1)), overlay 180ms allow-discrete, display 180ms allow-discrete;
  }
  .override-dialog[open]::backdrop { opacity: 1; }
  @starting-style {
    .override-dialog[open] { opacity: 0; transform: scale(0.96) translateY(6px); }
    .override-dialog[open]::backdrop { opacity: 0; }
  }
  button {
    transition: transform var(--dur-press, 120ms) var(--ease-out-ui, cubic-bezier(0.23, 1, 0.32, 1)), background-color var(--dur-ui, 160ms) var(--ease-out-ui, cubic-bezier(0.23, 1, 0.32, 1)), border-color var(--dur-ui, 160ms) var(--ease-out-ui, cubic-bezier(0.23, 1, 0.32, 1));
  }
  button:active:not(:disabled) { transform: scale(0.97); }
}
</style>
