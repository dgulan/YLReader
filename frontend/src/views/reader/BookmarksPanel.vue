<script setup lang="ts">
import { computed, onScopeDispose, ref, toRef, watch } from 'vue'
import { getSession, sessionEvents, type Model } from '@/api/client'
import VirtualList from '@/components/VirtualList.vue'
import { useBookmarks } from './bookmarks'
const props = defineProps<{ bookId: string; total: number; readableIndices?: ReadonlySet<number>; directoryComplete?: boolean }>()
const emit = defineEmits<{ navigate: [bookmark: Model<'Bookmark'>] }>()
const { items, busy, error, message, load, create, remove, reset } = useBookmarks(toRef(props, 'bookId'))
const dialog = ref<HTMLDialogElement>(), position = ref<Model<'BookmarkCreate'>>(), note = ref(''), selected = ref(''), deleting = ref(false)
const noteLimit = 4096
const noteTooLong = computed(() => Array.from(note.value).length > noteLimit)
const query = ref('')
const normalizedQuery = computed(() => query.value.trim().toLowerCase())
const filteredItems = computed(() => {
  const term = normalizedQuery.value
  if (!term) return items.value
  return items.value.filter(b => [String(b.chapter_index + 1), `第 ${b.chapter_index + 1} 章`,
    b.chapter_title, b.note, b.excerpt].some(value => value?.toLowerCase().includes(term)))
})
const active = computed(() => filteredItems.value.find(b => b.id === selected.value))
const entries = computed(() => filteredItems.value.map(b => ({ id: b.id, label: `第 ${b.chapter_index + 1} 章 · ${b.chapter_title || '未命名章节'} · ${b.note || b.excerpt || `字符 ${b.char_offset}`}`, disabled: busy.value })))
const invalid = computed(() => {
  const index = active.value?.chapter_index
  if (index == null) return false
  if (!Number.isSafeInteger(index) || index < 0) return true
  return !props.readableIndices?.has(index) && (props.directoryComplete || index >= props.total)
})
let lastTrigger: HTMLElement | null = null
let openedOwner: string | undefined
function restoreFocus() {
  const target = lastTrigger
  lastTrigger = null
  if (target && target.isConnected && !target.hasAttribute('disabled')) target.focus()
}
function clearState() {
  openedOwner = undefined
  reset()
  position.value = undefined
  note.value = ''
  query.value = ''
  selected.value = ''
  deleting.value = false
}
function onDialogClose() {
  clearState()
  restoreFocus()
}
function closeDialog() {
  dialog.value?.close()
}
function sessionChanged() {
  if (openedOwner === getSession()?.user.id) return
  lastTrigger = null
  closeDialog()
  clearState()
}
sessionEvents.addEventListener('change', sessionChanged)
onScopeDispose(() => sessionEvents.removeEventListener('change', sessionChanged))
watch(selected, () => { deleting.value = false })
watch(filteredItems, list => { if (selected.value && !list.some(b => b.id === selected.value)) selected.value = '' }, { flush: 'sync' })
watch(() => props.bookId, () => { lastTrigger = null; dialog.value?.close(); clearState() })
async function open(at?: Model<'BookmarkCreate'>, trigger?: HTMLElement | null) {
  openedOwner = getSession()?.user.id
  if (!openedOwner) return
  const activeElement = document.activeElement instanceof HTMLElement && document.activeElement !== document.body ? document.activeElement : null
  lastTrigger = trigger && trigger.isConnected ? trigger : activeElement
  position.value = at ? { ...at } : undefined; note.value = ''; query.value = ''; selected.value = ''; deleting.value = false
  dialog.value?.showModal()
  await load()
}
async function save() {
  const at = position.value
  if (at && !noteTooLong.value && await create({ ...at, note: note.value }) && position.value === at) {
    note.value = ''; query.value = ''
    selected.value = items.value.find(b => b.chapter_index === at.chapter_index && b.char_offset === at.char_offset)?.id ?? ''
  }
}
async function confirmDelete() { if (active.value && await remove(active.value.id)) { selected.value = ''; deleting.value = false } }
function jump() { if (!active.value || invalid.value || busy.value) return; emit('navigate', active.value); dialog.value?.close() }
function doubleClickBookmark(event: MouseEvent) {
  if (busy.value || openedOwner !== getSession()?.user.id) return
  const button = event.target instanceof Element ? event.target.closest<HTMLButtonElement>('button[data-row]') : null
  if (!button || button.disabled || !(event.currentTarget instanceof Element) || !event.currentTarget.contains(button)) return
  const row = Number(button.dataset.row)
  if (!Number.isInteger(row) || row < 0) return
  const item = entries.value[row]
  if (!item || item.disabled) return
  selected.value = item.id
  jump()
}
defineExpose({ open })
</script>
<template>
  <dialog ref="dialog" class="bookmarks-dialog" aria-labelledby="bookmarks-title" @close="onDialogClose">
    <header><h2 id="bookmarks-title">阅读书签</h2><button type="button" autofocus @click="closeDialog">关闭</button></header>
    <p v-if="error" role="alert">{{ error }}</p><p v-if="message" role="status">{{ message }}</p><p v-if="busy" role="status">正在处理书签…</p>
    <form v-if="position" @submit.prevent="save"><p>当前位置：第 {{ position.chapter_index + 1 }} 章 · 字符 {{ position.char_offset ?? 0 }}</p><blockquote>{{ position.excerpt }}</blockquote><label for="bookmark-note">书签备注（可选）</label><textarea id="bookmark-note" v-model="note" :maxlength="noteLimit * 2" rows="2" :disabled="busy" :aria-invalid="noteTooLong" /><p v-if="noteTooLong" role="alert">书签备注最多 {{ noteLimit }} 个字符</p><button type="submit" :disabled="busy || noteTooLong">保存当前位置书签</button></form>
    <div class="list-heading"><h3>已保存书签（{{ normalizedQuery ? entries.length + ' / ' + items.length : items.length }}）</h3><button :disabled="busy" @click="selected = ''; load()">刷新书签</button></div>
    <div v-if="items.length" class="bookmark-search">
      <label for="bookmark-search">搜索书签</label>
      <input id="bookmark-search" v-model="query" type="search" :disabled="busy" placeholder="章节、备注或摘录" />
      <button type="button" :disabled="busy || !query" @click="query = ''">清除搜索</button>
    </div>
    <p v-if="!busy && !error && !items.length">还没有书签。</p>
    <p v-if="items.length && !entries.length" role="status">没有匹配的书签。</p>
    <VirtualList v-if="entries.length" :style="{ height: `${Math.min(entries.length, 6) * 44}px` }" :items="entries" :selected="selected" @select="selected = String($event)" @dblclick="doubleClickBookmark" />
    <section v-if="active" class="bookmark-detail" aria-label="书签详情"><h3>{{ active.chapter_title || `第 ${active.chapter_index + 1} 章` }}</h3><p>第 {{ active.chapter_index + 1 }} 章 · 字符 {{ active.char_offset }}</p><blockquote v-if="active.excerpt">{{ active.excerpt }}</blockquote><p v-if="active.note" class="note">{{ active.note }}</p><p>书签按章节与字符位置保存，换源后请核对位置。</p><p v-if="invalid" role="alert">此章节已不在当前目录中，请打开目录核对。</p><button :disabled="busy || invalid" @click="jump">跳到书签位置</button><button v-if="!deleting" :disabled="busy" @click="deleting = true">删除书签</button><div v-else role="group" aria-label="确认删除书签"><p>确定删除这个书签？</p><button :disabled="busy" @click="confirmDelete">确认删除书签</button><button :disabled="busy" @click="deleting = false">取消删除</button></div></section>
  </dialog>
</template>
<style scoped>
.bookmarks-dialog { width: min(580px,95vw); max-height: 90dvh; overflow: auto; background: var(--reader-bg); color: var(--reader-ink); border: 1px solid #8885; border-radius: 16px; padding: 20px; }.bookmarks-dialog::backdrop { background: #10282077; }header,.list-heading { display: flex; justify-content: space-between; align-items: center; gap: 12px; }h2 { font-size: 18px; }h3 { font-size: 14px; }p,label,blockquote { font-size: 12px; line-height: 1.8; }blockquote { margin: 10px 0; padding-left: 12px; border-left: 2px solid #8885; white-space: pre-wrap; overflow-wrap: anywhere; }.note { white-space: pre-wrap; overflow-wrap: anywhere; }textarea { display: block; width: 100%; box-sizing: border-box; resize: vertical; margin: 8px 0; padding: 8px; font: inherit; color: inherit; background: transparent; border: 1px solid #8885; border-radius: 8px; }button { border: 1px solid #8885; border-radius: 8px; padding: 8px 10px; margin-right: 6px; cursor: pointer; background: transparent; color: inherit; }button:disabled { opacity: .4; cursor: default; }[role=alert] { color: var(--reader-ink); }.bookmark-detail { border-top: 1px solid #8884; margin-top: 16px; }
.bookmark-search { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; margin-block: 8px; }
.bookmark-search label { flex-basis: 100%; }
.bookmark-search input { flex: 1 1 10rem; min-width: 0; max-width: 100%; min-height: 44px; box-sizing: border-box; padding: 8px; font: inherit; color: inherit; background: transparent; border: 1px solid #8885; border-radius: 8px; }
.bookmark-search button { min-height: 44px; box-sizing: border-box; margin-right: 0; }
@media (max-width: 650px), (pointer: coarse) {
  .bookmarks-dialog { padding: 14px; }
  button { min-height: 44px; }
  textarea, .bookmark-search input { font-size: 16px; }
}
@media (prefers-reduced-motion: no-preference) {
  .bookmarks-dialog {
    opacity: 0;
    transform: scale(0.96) translateY(6px);
    transition: opacity 180ms var(--ease-out-ui, cubic-bezier(0.23, 1, 0.32, 1)), transform 180ms var(--ease-out-ui, cubic-bezier(0.23, 1, 0.32, 1)), overlay 180ms allow-discrete, display 180ms allow-discrete;
  }
  .bookmarks-dialog[open] { opacity: 1; transform: none; }
  .bookmarks-dialog::backdrop {
    opacity: 0;
    transition: opacity 180ms var(--ease-out-ui, cubic-bezier(0.23, 1, 0.32, 1)), overlay 180ms allow-discrete, display 180ms allow-discrete;
  }
  .bookmarks-dialog[open]::backdrop { opacity: 1; }
  @starting-style {
    .bookmarks-dialog[open] { opacity: 0; transform: scale(0.96) translateY(6px); }
    .bookmarks-dialog[open]::backdrop { opacity: 0; }
  }
  button {
    transition: transform var(--dur-press, 120ms) var(--ease-out-ui, cubic-bezier(0.23, 1, 0.32, 1)), background-color var(--dur-ui, 160ms) var(--ease-out-ui, cubic-bezier(0.23, 1, 0.32, 1)), border-color var(--dur-ui, 160ms) var(--ease-out-ui, cubic-bezier(0.23, 1, 0.32, 1));
  }
  button:active:not(:disabled) { transform: scale(0.97); }
}
</style>
