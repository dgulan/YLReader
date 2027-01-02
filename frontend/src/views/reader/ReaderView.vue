<script setup lang="ts">
import '@/reader-overlays.css'
import { computed, ref, watch, nextTick, toRaw, onMounted, onBeforeUnmount } from 'vue'
import { useRoute, useRouter, onBeforeRouteLeave, onBeforeRouteUpdate } from 'vue-router'
import { api } from '@/api/reader'
import { getSession, getSessionGeneration, sessionSnapshot, sessionEvents, errorText, ApiError, type Model } from '@/api/client'
import { jobClearSnapshot, db, bookKey, chapterContext, contentRulesVersion, persistCachedBook, persistBookRulesVersion, getChapter, putChapter, putPosition, deleteChapter, retainWindow, clearBookCache, readingCacheValidity, type DraftChapterIdentity, type LocalPosition } from '@/db/chapters'
import { useReaderDeviceAppearance } from '@/stores/readerDeviceAppearance'
import ReaderFontPicker from './ReaderFontPicker.vue'
import { scrollPalette, useReaderConfig } from '@/stores/readerConfig'
import VirtualList from '@/components/VirtualList.vue'
import SourceSwitcher from './SourceSwitcher.vue'
import { directoryEntries } from './directoryEntries'
import BookmarksPanel from './BookmarksPanel.vue'
import ChapterOverrideDialog from './ChapterOverrideDialog.vue'
import { bookmarkExcerpt } from './bookmarks'
import { visibleOffset, readingTop, utf16Offset, codePointLength, chapterFraction } from './position'
import { isOwnPut, reconcileProgress, remoteProgressState, resolveDraftChapter, type UnconfirmedPut } from './progress'
import { loadChapter, matchesChapter, preloadChapters, type ChapterRequest } from './chapterLoading'
import { loadBookBootstrap, type RulesVersionState } from './bookBootstrap'
import { canReadOffline } from './offline'
import { singleFlight, watchPageCheckpoint } from './checkpoint'
import { anySignal, throwIfAborted, withDeadline, RequestDeadlineError } from '@/api/deadline'
import { detectHorizontalSwipe, detectTapZoneAction, type TouchPoint } from './touchNavigation'
import { beginSheetDrag, isInteractiveSheetTarget, shouldDismissSheet, updateSheetDrag, type SheetDragSession } from './sheetGesture'
import { rememberCacheJob } from '@/views/admin/cacheTask'
import { cacheRange, chapterPercent, clampLineHeight, loadLineHeight, saveLineHeight } from './lineHeight'
import { readerWidths, loadReaderWidth, saveReaderWidth, loadDayTheme, saveDayTheme, type ReaderWidth, type DayTheme, tapZones, loadTapZone, saveTapZone, type TapZone, paragraphGaps, loadParagraphGap, saveParagraphGap, type ParagraphGap, loadParagraphIndent, saveParagraphIndent } from './readerControls'
const readerWidth = ref(loadReaderWidth())
const tapZone = ref(loadTapZone())
const paragraphGap = ref(loadParagraphGap())
const paragraphIndent = ref(loadParagraphIndent())
function changeTapZone(mode: TapZone) { tapZone.value = mode; saveTapZone(mode) }
function changeParagraphGap(gap: ParagraphGap) {
  void changeAppearance(() => { paragraphGap.value = gap; saveParagraphGap(gap) })
}
function changeParagraphIndent(indent: boolean) {
  void changeAppearance(() => { paragraphIndent.value = indent; saveParagraphIndent(indent) })
}
function changeWidth(width: ReaderWidth) {
  void changeAppearance(() => { readerWidth.value = width; saveReaderWidth(width) })
}
const lineHeight = ref(loadLineHeight()), cacheNotice = ref(''), settingsOpen = ref(false)
const booting = ref(false)
const readerHeader = ref<HTMLElement>()
const readerFooter = ref<HTMLElement>(), settingsToggle = ref<HTMLButtonElement>(), settingsClose = ref<HTMLButtonElement>()
const settingsSheet = ref<HTMLElement>(), settingsScroll = ref<HTMLElement>()
const sheetDragOffset = ref(0), sheetDragging = ref(false)
let sheetDrag: SheetDragSession | null = null
let sheetCapturedPointerId: number | null = null
let sheetWindowListenersAttached = false
function detachSheetWindowListeners() {
  if (!sheetWindowListenersAttached || typeof window === 'undefined') return
  sheetWindowListenersAttached = false
  window.removeEventListener('pointerup', onWindowSheetPointerUp)
  window.removeEventListener('pointercancel', onWindowSheetPointerCancel)
  window.removeEventListener('blur', resetSheetDrag)
}
function attachSheetWindowListeners() {
  if (sheetWindowListenersAttached || typeof window === 'undefined') return
  sheetWindowListenersAttached = true
  window.addEventListener('pointerup', onWindowSheetPointerUp)
  window.addEventListener('pointercancel', onWindowSheetPointerCancel)
  window.addEventListener('blur', resetSheetDrag)
}
function releaseSheetPointerCapture() {
  if (sheetCapturedPointerId === null) return
  const pointerId = sheetCapturedPointerId
  sheetCapturedPointerId = null
  if (typeof settingsSheet.value?.releasePointerCapture === 'function') {
    try { settingsSheet.value.releasePointerCapture(pointerId) } catch { /* Ignore uncaptured pointer. */ }
  }
}
function resetSheetDrag() {
  detachSheetWindowListeners()
  releaseSheetPointerCapture()
  sheetDrag = null
  sheetDragging.value = false
  sheetDragOffset.value = 0
}
function onSheetPointerDown(event: PointerEvent) {
  if (event.isPrimary === false || (event.pointerType === 'mouse' && event.button !== 0)) return
  if (isInteractiveSheetTarget(event.target)) return
  const fromHeader = event.target instanceof Element && Boolean(event.target.closest('.reader-settings-head, .reader-settings-handle'))
  const next = beginSheetDrag(event.pointerId, { x: event.clientX, y: event.clientY, time: event.timeStamp || Date.now() }, { fromHeader })
  if (!next) { resetSheetDrag(); return }
  sheetDrag = next
  attachSheetWindowListeners()
}
function onSheetPointerMove(event: PointerEvent) {
  if (!sheetDrag) return
  // If a mouse button was released outside the window/iframe, never let hover drag the sheet (NEW-32).
  if (event.pointerType === 'mouse' && (event.buttons & 1) === 0) { resetSheetDrag(); return }
  const res = updateSheetDrag(sheetDrag, event.pointerId, { x: event.clientX, y: event.clientY, time: event.timeStamp || Date.now() }, settingsScroll.value?.scrollTop ?? 0)
  if (res.action === 'ignore') return
  if (res.action === 'cancel') { resetSheetDrag(); return }
  if (!sheetDrag.locked && typeof settingsSheet.value?.setPointerCapture === 'function') {
    try {
      settingsSheet.value.setPointerCapture(event.pointerId)
      sheetCapturedPointerId = event.pointerId
    } catch { /* Capture may be unavailable in synthetic events. */ }
  }
  sheetDrag = res.session
  sheetDragging.value = true
  sheetDragOffset.value = res.session.offset
  if (event.cancelable) event.preventDefault()
}
function onSheetPointerUp(event: PointerEvent) {
  if (!sheetDrag || sheetDrag.pointerId !== event.pointerId) return
  const height = settingsSheet.value?.getBoundingClientRect().height ?? 0
  const dismiss = shouldDismissSheet(sheetDrag, { x: event.clientX, y: event.clientY, time: event.timeStamp || Date.now() }, height)
  resetSheetDrag()
  if (dismiss) void toggleSettings(false)
}
function onSheetPointerCancel(event: PointerEvent) {
  if (!sheetDrag || sheetDrag.pointerId !== event.pointerId) return
  resetSheetDrag()
}
function onSheetLostPointerCapture(event: PointerEvent) {
  if (!sheetDrag || sheetDrag.pointerId !== event.pointerId) return
  // On touch screens, browsers implicitly capture pointers on the child target
  // (handle/header). Calling setPointerCapture on settingsSheet transfers
  // capture and emits a bubbling lostpointercapture from that child; only
  // cancel when the sheet itself actually loses capture.
  const sheet = settingsSheet.value
  if (event.target !== sheet) return
  if (sheet && typeof sheet.hasPointerCapture === 'function' && sheet.hasPointerCapture(event.pointerId)) return
  resetSheetDrag()
}
function onWindowSheetPointerUp(event: PointerEvent) { onSheetPointerUp(event) }
function onWindowSheetPointerCancel(event: PointerEvent) { onSheetPointerCancel(event) }
const footerHeight = ref<number>()
let footerObserver: ResizeObserver | undefined
onMounted(() => {
  const footer = readerFooter.value
  if (!footer || typeof ResizeObserver === 'undefined') return
  footerObserver = new ResizeObserver(() => {
    const height = Math.ceil(footer.getBoundingClientRect().height)
    if (height > 0) footerHeight.value = height
  })
  footerObserver.observe(footer)
})
onBeforeUnmount(() => { footerObserver?.disconnect(); resetSheetDrag() })
async function toggleSettings(open = !settingsOpen.value) {
  resetSheetDrag()
  settingsOpen.value = open
  await nextTick()
  if (settingsOpen.value !== open) return
  const target = open ? settingsClose.value : settingsToggle.value
  target?.focus({ preventScroll: true })
}

const pendingCaches = ref(new Set<string>())
let cacheAttempt = 0
let cacheGeneration = 0
let cacheAccepted = 0
function resetQuickCache() {
  cacheGeneration++
  pendingCaches.value.clear()
  cacheAccepted = 0
  cacheNotice.value = ''
}
function cacheKey(range: ReturnType<typeof cacheRange>) { return `${range.from_chapter}:${range.to_chapter}` }
function cachePending(count: number) {
  return !!book.value && pendingCaches.value.has(cacheKey(cacheRange(index.value, book.value.total_chapters, count, directoryComplete.value ? readableChapterOrder.value : [])))
}
function changeLineHeight(delta: number) { void changeAppearance(() => { lineHeight.value = clampLineHeight(lineHeight.value + delta); saveLineHeight(lineHeight.value) }) }
async function cacheChapters(count: number | 'all') {
  const id = bookId.value, metadata = book.value
  if (!canQuickCache.value || !metadata || loading.value || restoring.value || getSession()?.user.id !== owner) return
  const range = cacheRange(index.value, metadata.total_chapters, count, directoryComplete.value ? readableChapterOrder.value : [])
  const key = cacheKey(range)
  if (pendingCaches.value.has(key)) return
  if (!pendingCaches.value.size) cacheAccepted = 0
  pendingCaches.value.add(key)
  const attempt = ++cacheAttempt, generation = cacheGeneration, startSession = getSessionGeneration()
  const sameOwnerSession = () => getSession()?.user.id === owner && getSessionGeneration() === startSession
  const current = () => generation === cacheGeneration && bookId.value === id &&
    sameOwnerSession() && book.value?.active_source_id === metadata.active_source_id
  if (!cacheAccepted) cacheNotice.value = '正在提交缓存任务…'
  try {
    const clearSnapshot = await jobClearSnapshot(owner,id)
    if (!current()) return
    const accepted = await api.cacheBook(id, range)
    // Register accepted server job even if the user navigated away from ReaderView,
    // while still fencing by account, session generation, and cache-clear snapshot.
    if (!sameOwnerSession()) return
    let stored = true
    try { await rememberCacheJob(owner, id, accepted, clearSnapshot) }
    catch { stored = false }
    if (!current() || attempt < cacheAccepted) return
    cacheAccepted = attempt
    cacheNotice.value = `已提交缓存任务：第 ${range.from_chapter + 1}–${range.to_chapter + 1} 章`
    if (!stored) cacheNotice.value += `。本机记录保存失败，请记下任务编号 ${accepted.id}`
    settingsOpen.value = false
  } catch (e) {
    if (current() && !cacheAccepted && attempt === cacheAttempt) cacheNotice.value = errorText(e)
  } finally {
    if (current()) pendingCaches.value.delete(key)
  }
}
let suppressTapUntil = 0
function onReaderTap(event: MouseEvent) {
  const target = event.target instanceof Element ? event.target : null
  const selection = window.getSelection?.()
  if (target?.closest('a,button,select,input,label,summary,textarea,[contenteditable]:not([contenteditable="false"])') ||
      (selection && !selection.isCollapsed) || Date.now() < suppressTapUntil) return
  if (settingsOpen.value) { void toggleSettings(false); return }
  const el = viewport.value
  if (!el || booting.value || loading.value || restoring.value || conflict.value || !content.value || error.value) return
  const action = detectTapZoneAction(tapZone.value, { x: event.clientX, y: event.clientY }, el.getBoundingClientRect())
  if (action === 'toggle-toolbar') immersive.value = !immersive.value
  else el.scrollBy({ top: Math.round(el.clientHeight * 0.85) * (action === 'prev-page' ? -1 : 1), behavior: 'auto' })
}
const route = useRoute(), router = useRouter(), config = useReaderConfig()
const owner = getSession()?.user.id ?? ''
const ownerSession = getSessionGeneration()
const dayTheme = ref(loadDayTheme(owner))
function toggleDayNight() {
  void changeAppearance(() => {
    if (config.theme === 'night') config.setTheme(dayTheme.value)
    else {
      dayTheme.value = config.theme as DayTheme
      saveDayTheme(owner, dayTheme.value)
      config.setTheme('night')
    }
  })
}
const positionWriter = crypto.randomUUID()
const fontAppearance = useReaderDeviceAppearance(changeAppearance, owner)
const cacheOwnerActive = ref(Boolean(owner))
const cacheSourceChanging = ref(false)
function cacheSessionChanged() {
  const active = Boolean(owner) && getSession()?.user.id === owner
  if (!active) cancelRecoveryTasks()
  if (cacheOwnerActive.value === active) return
  cacheOwnerActive.value = active
  resetQuickCache()
}
const book = ref<Model<'Book'>>(), toc = ref<Model<'ChapterList'>>(), content = ref<Model<'ChapterContent'>>()
const baseProgress = ref<Model<'Progress'>>(), conflict = ref<Model<'Progress'>>()
const liveDirectory = ref(false), bootstrapOffline = ref(false)
const recovery = ref<{ draft: boolean }>()
const recoveryDraft = ref<{ index: number; offset: number }>()
const recoveryTrusted = ref(false)
const draftIdentityAmbiguous = ref(false)
const needsLiveDirectoryVerify = ref(false)
const previewOpen = ref(false), previewIndex = ref<number>(), previewContent = ref<Model<'ChapterContent'>>()
const previewLoading = ref(false), previewError = ref(''), recheckBusy = ref(false), recheckMessage = ref('')
let previewController: AbortController | undefined, recheckController: AbortController | undefined
const index = ref(0), offset = ref(0), dirty = ref(false), loading = ref(true), saving = ref(false), offline = ref(false), error = ref(''), saveError = ref('')
const viewport = ref<HTMLElement>(), body = ref<HTMLElement>(), drawer = ref<HTMLDialogElement>()
const restoring = ref(false)
const immersive = ref(false)
watch(immersive, active => { if (active) resetSheetDrag() })
let keyboardChapterPending = false
function onReaderKey(event: KeyboardEvent) {
  const target = event.target instanceof Element ? event.target : document.activeElement
  if (event.defaultPrevented || event.ctrlKey || event.metaKey || event.altKey || event.isComposing ||
      target?.closest('input,textarea,select,[contenteditable]:not([contenteditable="false"])') ||
      document.querySelector('dialog[open]') || booting.value || loading.value || restoring.value) return
  if (event.key === 'Escape') {
    if (settingsOpen.value) { event.preventDefault(); void toggleSettings(false) }
    else if (immersive.value) { event.preventDefault(); immersive.value = false }
    return
  }
  if (event.key === 't' || event.key === 'T') {
    if (toc.value) { event.preventDefault(); if (!event.repeat) openDirectory() }
    return
  }
  if (event.key === 'b' || event.key === 'B') {
    if (book.value) { event.preventDefault(); if (!event.repeat) void openBookmarks() }
    return
  }
  if (conflict.value || !content.value || error.value) return
  if (event.key === 'ArrowLeft' || event.key === 'ArrowRight') {
    const chapter = event.key === 'ArrowLeft' ? content.value.prev_chapter_index : content.value.next_chapter_index
    if (chapter == null) return
    event.preventDefault()
    if (event.repeat || keyboardChapterPending) return
    keyboardChapterPending = true
    void changeChapter(chapter).finally(() => { keyboardChapterPending = false })
  } else if ((event.key === ' ' || event.code === 'Space') && !target?.closest('button,a') && viewport.value) {
    event.preventDefault()
    viewport.value.scrollBy({ top: Math.round(viewport.value.clientHeight * 0.85) * (event.shiftKey ? -1 : 1), behavior: 'auto' })
  }
}
onMounted(() => window.addEventListener('keydown', onReaderKey))
onBeforeUnmount(() => window.removeEventListener('keydown', onReaderKey))
// 本章阅读进度（0–100）：按正文容器的实际滚动位置实时计算，内容不足一屏视为 100%。
const scrollPercent = ref(0), atChapterBottom = ref(false)
const chapterProgressVisible = computed(() => Boolean(content.value) && !loading.value && !restoring.value && !error.value)
const article = ref<HTMLElement>()
let scrollObserver: ResizeObserver | undefined
function updateScrollPercent() {
  const el = viewport.value
  if (!el || !content.value || loading.value || restoring.value || error.value) { atChapterBottom.value = false; return }
  const max = el.scrollHeight - el.clientHeight
  atChapterBottom.value = el.scrollTop + el.clientHeight >= el.scrollHeight - 24
  scrollPercent.value = max <= 0 ? 100 : Math.min(100, Math.max(0, Math.round((el.scrollTop / max) * 100)))
}
// 正文按行拆分为独立段落；start 记录该段首个可见字符在全文中的码点偏移，供位置持久化。
const paragraphs = computed(() => {
  const text = content.value?.content ?? ''
  const out: { text: string; start: number }[] = []
  let cursor = 0
  for (const part of text.split(/(\r?\n)/)) {
    if (part === '\n' || part === '\r\n') { cursor += codePointLength(part); continue }
    const trimmed = part.trim()
    if (trimmed) out.push({ text: trimmed, start: cursor + codePointLength(part.slice(0, part.length - part.trimStart().length)) })
    cursor += codePointLength(part)
  }
  return out
})
watch([loading, restoring, content, error], updateScrollPercent, { flush: 'post' })
onMounted(() => {
  if (typeof ResizeObserver === 'undefined') return
  scrollObserver = new ResizeObserver(updateScrollPercent)
  if (viewport.value) scrollObserver.observe(viewport.value)
  if (article.value) scrollObserver.observe(article.value)
})
onBeforeUnmount(() => scrollObserver?.disconnect())
const localFault = ref(false)
let touchStart: TouchPoint | null = null
function onTouchStart(event: TouchEvent) {
  if (event.touches.length !== 1) { touchStart = null; return }
  const t = event.touches[0]!
  // A new deliberate touch is not the trailing click from the previous swipe.
  suppressTapUntil = 0
  touchStart = { x: t.clientX, y: t.clientY, time: Date.now() }
}
function onTouchEnd(event: TouchEvent) {
  if (!touchStart || event.changedTouches.length !== 1 || loading.value || restoring.value || conflict.value) { touchStart = null; return }
  const t = event.changedTouches[0]!
  const hasSelection = Boolean(window.getSelection?.()?.toString().trim())
  const dir = detectHorizontalSwipe(touchStart, { x: t.clientX, y: t.clientY, time: Date.now() }, hasSelection)
  touchStart = null
  const chapter = dir === 'next' ? content.value?.next_chapter_index : dir === 'prev' ? content.value?.prev_chapter_index : undefined
  if (chapter != null) {
    // Ignore the synthetic click that may follow a completed chapter swipe.
    suppressTapUntil = Date.now() + 450
    void changeChapter(chapter)
  }
}
const uncertain = ref(false), reviewing = ref(false)
const directory = ref<{ revealSelected(): void }>()
const directoryQuery = ref(''), directoryNewestFirst = ref(false)
async function locateCurrentChapter() {
  directoryQuery.value = ''
  await nextTick()
  directory.value?.revealSelected()
}
async function clearDirectoryQuery() {
  directoryQuery.value = ''
  await nextTick()
  directory.value?.revealSelected()
}
const bookmarkTrigger = ref<HTMLButtonElement>(), directoryTrigger = ref<HTMLButtonElement>()
let lastDirectoryTrigger: HTMLElement | null = null
function openDirectory() {
  const active = document.activeElement instanceof HTMLElement && document.activeElement !== document.body ? document.activeElement : null
  lastDirectoryTrigger = directoryTrigger.value ?? active
  drawer.value?.showModal(); void locateCurrentChapter()
}
function onDirectoryClose() {
  directoryQuery.value = ''
  const target = lastDirectoryTrigger
  lastDirectoryTrigger = null
  if (target && target.isConnected && !target.hasAttribute('disabled')) target.focus()
}
let generation = 0, revision = 0, saveEpoch = 0, disposed = false, timer: ReturnType<typeof setTimeout> | undefined, controller = new AbortController()
let bookController = new AbortController()
let failedChapter: { index: number; offset: number } | undefined
type ChapterOptions = Pick<ChapterRequest, 'refresh' | 'preferCache' | 'skipLocal'>
let activeChapter: {index:number;offset:number;options:ChapterOptions} | undefined
let localBeforeRemote: { index: number; offset: number } | undefined
let remotePositionWrite: Promise<void> | undefined
let checkpointSnapshot: LocalPosition | undefined
let checkpointRevision = 0
let hidingEpoch: number | undefined
let preservedDraftChapter: DraftChapterIdentity | undefined
let userMovedSinceRestore = false
let restoredLayoutOffset: number | undefined
function samePosition(a?: LocalPosition, b?: LocalPosition) {
  if (!a || !b) return a === b
  return a.writer === b.writer && a.owner === b.owner && a.base.version === b.base.version &&
    a.index === b.index && a.offset === b.offset && a.dirty === b.dirty
}
function sameDraftChapter(a?: DraftChapterIdentity, b?: DraftChapterIdentity) {
  if (!a || !b) return a === b
  return a.sourceId === b.sourceId && a.url === b.url && a.title === b.title && a.normalizedTitle === b.normalizedTitle
}
function sameUnsyncedDraft(a?: LocalPosition, b?: LocalPosition) {
  return samePosition(a, b) && sameDraftChapter(a?.chapter, b?.chapter)
}
const switcher = ref<InstanceType<typeof SourceSwitcher>>()
const bookmarks = ref<InstanceType<typeof BookmarksPanel>>()
const overrideDialog = ref<InstanceType<typeof ChapterOverrideDialog>>()
async function openBookmarks() {
  clearTimeout(timer); capture(true); void flush()
  const chapter = chapterForProgress(index.value)
  const sourceId = activeChapterSourceId()
  const chapterUrl = chapter?.url?.trim() || undefined
  const at = content.value && !error.value
    ? {
        chapter_index: index.value,
        char_offset: offset.value,
        chapter_title: content.value.chapter.title,
        excerpt: bookmarkExcerpt(content.value.content, offset.value),
        ...(sourceId ? { source_id: sourceId } : {}),
        ...(chapterUrl ? { chapter_url: chapterUrl } : {}),
      }
    : undefined
  await bookmarks.value?.open(at, bookmarkTrigger.value)
}
async function visitBookmark(mark: Model<'Bookmark'>) { await changeChapter(mark.chapter_index, mark.char_offset) }
async function openOverride() { clearTimeout(timer); capture(true); void flush(); await overrideDialog.value?.open() }
async function overrideUpdated(targetIndex: number) {
  const requested=bookId.value,epoch=saveEpoch,metadata=toRaw(book.value)
  controller.abort()
  try { await deleteChapter(owner, requested, targetIndex) } catch { /* Best-effort cache invalidation. */ }
  if(disposed||saveEpoch!==epoch||requested!==bookId.value||!sameSession(ownerSession))return
  if (index.value !== targetIndex || !await openChapter(targetIndex, offset.value, { skipLocal: true }) ||
      !metadata || disposed || saveEpoch !== epoch || requested !== bookId.value || !sameSession(ownerSession) ||
      content.value?.chapter.chapter_index !== targetIndex || !toc.value) return
  const result=content.value, chapter=result.chapter
  const rawToc=toRaw(toc.value)
  const updated={...rawToc, items:rawToc.items.map(row=>row.chapter_index===targetIndex && !row.is_volume ? {
    ...row, is_overridden:result.is_overridden, override_source_id:result.is_overridden ? (chapter.override_source_id ?? result.source_id) : undefined,
    override_url:chapter.override_url, override_status:chapter.override_status, override_revision:chapter.override_revision,
    override_source_version:chapter.override_source_version,
    override_source_name:chapter.override_source_name ?? (result.is_overridden && result.source_id === row.override_source_id ? row.override_source_name : undefined),
  } : row)}
  toc.value=updated
  const key=bookKey(owner,requested)
  try {
    await persistCachedBook(
      { key, owner, book: metadata, toc: updated },
      {
        requireSameBookContext: true,
        requireExisting: true,
        isCurrent: () => !disposed && saveEpoch === epoch && requested === bookId.value && sameSession(ownerSession),
      },
    )
  } catch { if(!disposed&&saveEpoch===epoch&&sameSession(ownerSession))saveError.value='本机目录缓存不可用，请保持联网' }

}
const unsyncedDraftBeforeReselect = ref<LocalPosition>()
const discardingDraft = ref(false)
let pendingReselectTarget: { sourceId: string; bookUrl?: string } | undefined

async function openSwitcher() {
  if (!canSwitchSource.value) return
  if (unsyncedDraftBeforeReselect.value || recovery.value || conflict.value || uncertain.value || needsLiveDirectoryVerify.value || chapterIdentityUnverified.value) {
    saveError.value = '请先同步阅读进度或解决冲突，再切换书源'
    return
  }
  clearTimeout(timer); capture(true)
  if (!await flush() || dirty.value || conflict.value || uncertain.value) {
    saveError.value = '请先同步阅读进度或解决冲突，再切换书源'
    return
  }
  await switcher.value?.open()
}

async function discardUnsyncedDraftAndReselect() {
  const draft = unsyncedDraftBeforeReselect.value
  if (!draft || discardingDraft.value || !sameSession(ownerSession) || disposed) return
  const requestedBook = bookId.value, epoch = saveEpoch
  const key = bookKey(owner, requestedBook)
  const isCurrent = () => !disposed && epoch === saveEpoch && requestedBook === bookId.value && sameSession(ownerSession)
  discardingDraft.value = true
  let outcome:
    | { status: 'aborted' }
    | { status: 'deleted' }
    | { status: 'cleared'; latest?: LocalPosition }
    | { status: 'changed'; latest: LocalPosition }
  try {
    outcome = await db.transaction('rw', db.positions, async () => {
      const stored = await db.positions.get(key)
      if (!isCurrent()) return { status: 'aborted' as const }
      if (!stored) return { status: 'cleared' as const, latest: undefined }
      if (!stored.dirty) return { status: 'cleared' as const, latest: stored }
      if (!sameUnsyncedDraft(stored, draft)) return { status: 'changed' as const, latest: stored }
      await db.positions.delete(key)
      return { status: 'deleted' as const }
    })
  } catch {
    if (isCurrent()) saveError.value = '本机草稿清理失败，请重试'
    return
  } finally {
    if (isCurrent()) discardingDraft.value = false
  }
  if (!isCurrent() || outcome.status === 'aborted') return
  if (outcome.status === 'changed') {
    checkpointSnapshot = outcome.latest
    unsyncedDraftBeforeReselect.value = outcome.latest
    dirty.value = true
    saveError.value = '另一标签页已更新本机离线草稿，未删除新草稿；请核对最新草稿后再确认'
    return
  }
  checkpointSnapshot = outcome.status === 'cleared' ? outcome.latest : undefined
  const target = pendingReselectTarget
  pendingReselectTarget = undefined
  unsyncedDraftBeforeReselect.value = undefined
  dirty.value = false
  saveError.value = ''
  error.value = ''
  await nextTick()
  if (!isCurrent()) return
  await switcher.value?.open(target)
}
// The settings trigger remains mounted so native dialogs can restore focus
// there after the drawer's own trigger has been removed.
async function openSwitcherFromSettings() { await toggleSettings(false); await openSwitcher() }
async function openOverrideFromSettings() { await toggleSettings(false); await openOverride() }
async function switched() {
  resetQuickCache()
  directoryQuery.value = ''
  cacheSourceChanging.value = true
  clearTimeout(timer)
  controller.abort()
  let cacheFailed = false
  try { await clearBookCache(owner, bookId.value) } catch { cacheFailed = true }
  try {
    await boot()
    if (cacheFailed) saveError.value = '已切换书源，但本机缓存清理失败，请保持联网'
  } finally { cacheSourceChanging.value = false }
}
const bookId = computed(() => String(route.params.bookId))
const canQuickCache = computed(() => cacheOwnerActive.value && !cacheSourceChanging.value && book.value?.id === bookId.value && book.value.book_type === 'online' && book.value.total_chapters > 0)
const canSwitchSource = computed(() => book.value?.book_type === 'online')
const needsSourceState = computed(() => !loading.value && !error.value && !content.value &&
  book.value?.book_type === 'online' &&
  (book.value.needs_source === true || book.value.active_source_id === null))
const entries = computed(() => {
  const rows = directoryEntries(toc.value?.items ?? [], directoryQuery.value, directoryNewestFirst.value)
  return conflict.value ? rows.map(row => ({ ...row, disabled: true })) : rows
})
const directoryUnavailable = computed(() => Boolean(toc.value && toc.value.total > 0 && toc.value.items.length === 0))
const readableChapterCount = computed(() => (toc.value?.items ?? []).filter(chapter => !chapter.is_volume).length)
const readableChapterOrder = computed(() => [...new Set((toc.value?.items ?? []).flatMap(chapter =>
  !chapter.is_volume && typeof chapter.chapter_index === 'number' && Number.isSafeInteger(chapter.chapter_index)
    && chapter.chapter_index >= 0 ? [chapter.chapter_index] : [],
))])
const readableChapterIndices = computed(() => new Set(readableChapterOrder.value))
const directoryComplete = computed(() => liveDirectory.value && !!toc.value && toc.value.total > 0 &&
  toc.value.total === book.value?.total_chapters && readableChapterCount.value === toc.value.total &&
  readableChapterIndices.value.size === toc.value.total)
const remoteChapterAvailable = computed(() => !directoryComplete.value ||
  (conflict.value != null && readableChapterIndices.value.has(conflict.value.chapter_index)))
const untrustedMissingConflict = computed(() => cacheOwnerActive.value && !recoveryTrusted.value && recovery.value?.draft && conflict.value != null && directoryComplete.value && !remoteChapterAvailable.value)
const recoveryDraftAvailable = computed(() => recoveryTrusted.value && recoveryDraft.value != null &&
  readableChapterIndices.value.has(recoveryDraft.value.index))
const doubleMissingConflict = computed(() => cacheOwnerActive.value && recoveryTrusted.value && recovery.value?.draft &&
  recoveryDraft.value != null && conflict.value != null && !recoveryDraftAvailable.value && !remoteChapterAvailable.value)
const previewRows = computed(() => directoryEntries(toc.value?.items ?? [], '', false)
  .filter(entry => typeof entry.id === 'number' && readableChapterIndices.value.has(entry.id)))
function completeRecoveryCatalog(metadata: Model<'Book'>, catalog: Model<'ChapterList'>, requested: string) {
  if (metadata.id !== requested || catalog.book_id !== requested || !Number.isSafeInteger(catalog.total) ||
      catalog.total <= 0 || metadata.total_chapters !== catalog.total ||
      (metadata.book_type === 'online' && (!metadata.active_source_id || metadata.active_source_id !== catalog.source_id))) return false
  const indices = new Set<number>()
  for (const row of catalog.items) {
    if (row.is_volume) continue
    const i = row.chapter_index
    if (i == null || !Number.isSafeInteger(i) || i < 0 || indices.has(i)) return false
    indices.add(i)
  }
  return indices.size === catalog.total
}
function closePreview() {
  previewController?.abort(); previewController = undefined
  previewOpen.value = false; previewIndex.value = undefined; previewContent.value = undefined
  previewLoading.value = false; previewError.value = ''
}
function cancelRecoveryTasks() {
  closePreview()
  recheckController?.abort(); recheckController = undefined; recheckBusy.value = false; recheckMessage.value = ''
}
function startPreview() {
  if (doubleMissingConflict.value) previewOpen.value = true
}
async function previewChapter(value: string | number) {
  if (!doubleMissingConflict.value || !previewOpen.value) return
  const selected = Number(value), requested = bookId.value, source = book.value?.active_source_id
  if (!readableChapterIndices.value.has(selected) || getSession()?.user.id !== owner) return
  previewController?.abort()
  const request = new AbortController(), epoch = saveEpoch, session = getSessionGeneration()
  previewController = request
  const current = () => previewController === request && !request.signal.aborted && !disposed && epoch === saveEpoch &&
    requested === bookId.value && session === getSessionGeneration() && getSession()?.user.id === owner &&
    previewOpen.value && doubleMissingConflict.value && readableChapterIndices.value.has(selected)
  previewIndex.value = selected; previewLoading.value = true; previewError.value = ''; previewContent.value = undefined
  try {
    // Use the content request directly. Do not touch the main reader, prefetch, or write local progress/cache.
    const loaded = await withDeadline(deadlineSignal => api.content(requested, selected, anySignal([request.signal, deadlineSignal])))
    if (!current()) return
    if (loaded.chapter.chapter_index !== selected || (source && loaded.source_id !== source)) throw new Error('章节或书源已变化')
    previewContent.value = loaded
  } catch (e) {
    if (current()) previewError.value = errorText(e)
  } finally {
    if (current()) previewLoading.value = false
  }
}
async function recheckMissingConflict() {
  if (!(doubleMissingConflict.value || untrustedMissingConflict.value) || recheckBusy.value || !book.value || !baseProgress.value || !conflict.value) return
  const requested = bookId.value, epoch = saveEpoch, session = getSessionGeneration()
  const priorBook = book.value, originalBase = baseProgress.value, priorRemote = conflict.value
  const request = new AbortController()
  recheckController?.abort(); recheckController = request
  const current = () => recheckController === request && !request.signal.aborted && !disposed && epoch === saveEpoch &&
    requested === bookId.value && session === getSessionGeneration() && getSession()?.user.id === owner
  recheckBusy.value = true; recheckMessage.value = ''
  try {
    const [metadata, catalog, remote] = await withDeadline(deadlineSignal => {
      const signal = anySignal([request.signal, deadlineSignal])
      return Promise.all([api.book(requested, signal), api.chapters(requested, false, undefined, signal), api.progress(requested, signal)])
    })
    if (!current() || baseProgress.value !== originalBase || conflict.value !== priorRemote) return
    if (!completeRecoveryCatalog(metadata, catalog, requested) || metadata.book_type !== priorBook.book_type ||
        metadata.active_source_id !== priorBook.active_source_id || metadata.active_book_url !== priorBook.active_book_url ||
        !Number.isSafeInteger(metadata.version) || metadata.version < priorBook.version ||
        (!draftIdentityAmbiguous.value && remoteProgressState(originalBase, remote) !== 'advanced') ||
        remoteProgressState(originalBase, remote) === 'invalid' || remote.version < priorRemote.version ||
        (remote.version === priorRemote.version &&
          (remote.chapter_index !== priorRemote.chapter_index || remote.char_offset !== priorRemote.char_offset))) {
      recheckMessage.value = '未取得完整可信目录或一致的进度，原位置未改动。'
      return
    }
    closePreview()
    liveDirectory.value = true; book.value = metadata; toc.value = catalog; conflict.value = remote
    recoveryTrusted.value = true
    // This refreshes only the displayed conflict information. The user's original version basis stays put.
    recheckMessage.value = doubleMissingConflict.value ? '两端原章节仍不在目录，可继续只读预览。' : '目录已更新，请明确选择要保留的位置。'
  } catch (e) {
    if (current()) recheckMessage.value = '未能重新核对，原位置未改动。' + errorText(e)
  } finally {
    if (current()) { recheckBusy.value = false; recheckController = undefined; request.abort() }
  }
}
const matchedChapterCount = computed(() => entries.value.filter(entry => typeof entry.id === 'number').length)
const currentDirectoryPosition = computed(() => {
  const pos = (toc.value?.items ?? []).filter(chapter => !chapter.is_volume).findIndex(chapter => chapter.chapter_index === index.value)
  return pos < 0 ? undefined : { number: pos + 1, percent: chapterPercent(pos, readableChapterCount.value) }
})
function jumpOnlyMatch(event: KeyboardEvent) {
  if (event.defaultPrevented || event.isComposing || event.repeat || event.ctrlKey || event.metaKey || event.altKey ||
    booting.value || loading.value || restoring.value || conflict.value || matchedChapterCount.value !== 1) return
  const entry = entries.value.find(row => typeof row.id === 'number' && !row.disabled)
  if (entry && typeof entry.id === 'number') { event.preventDefault(); void changeChapter(entry.id) }
}
const title = computed(() => {
  const chapter = content.value?.chapter
  const row = toc.value?.items.find(c => !c.is_volume && c.chapter_index === index.value)
  if (row && chapter && row.url === chapter.url) return row.display_title ?? chapter.title
  return chapter?.display_title ?? chapter?.title ?? '正在打开…'
})
const staleOverride = computed(() => {
  const row = toc.value?.items.find(c => c.chapter_index === index.value && !c.is_volume)
  return !content.value?.is_overridden && (row ? row.override_status : content.value?.chapter.override_status) === 'stale'
})
const chapterDetails = computed(() => {
  const details = [offline.value ? '离线缓存' : '正文']
  if (!/^\s*第\s*[0-9０-９零〇一二三四五六七八九十百千万两]+\s*[章回节]/u.test(title.value)) {
    details.push(`第 ${index.value + 1} 章`)
  }
  const chapter = content.value
  if (chapter && chapter.word_count > 0) details.push(`${chapter.word_count} 字`)
  if (chapter?.is_overridden) details.push('已单章换源')
  else if (staleOverride.value) details.push('单章覆盖已失效')
  return details.join(' · ')
})
const status = computed(() => conflict.value ? '进度有冲突' : chapterIdentityUnverified.value ? '目录待确认，已暂停保存进度' : recovery.value ? '原阅读位置未改动' : reviewing.value ? '正在核对进度…' : saving.value ? '正在保存…' : uncertain.value ? '进度保存结果待确认' : dirty.value ? '进度等待同步' : localFault.value ? '进度已同步，本机记录待更新' : '进度已同步')
class NewerReadingCheckpoint extends Error {}
type Departure = { epoch: number; checkpoint: Promise<void>; hadPut: boolean; resume?:()=>void }
let departure: Departure | undefined
let departurePutEpoch: number | undefined
function sameSession(session: number) {
  return getSession()?.user.id === owner && session === getSessionGeneration()
}
function activeChapterSourceId() {
  return book.value?.active_source_id ?? toc.value?.source_id ?? undefined
}
function chapterForProgress(sentIndex: number) {
  return toc.value?.items.find(c => !c.is_volume && c.chapter_index === sentIndex) ??
    (content.value?.chapter.chapter_index === sentIndex ? content.value.chapter : undefined)
}
function draftChapterIdentity(sentIndex: number): DraftChapterIdentity | undefined {
  const ch = chapterForProgress(sentIndex)
  const sourceId = activeChapterSourceId()
  if (!ch && !sourceId) return undefined
  return {
    ...(sourceId ? { sourceId } : {}),
    ...(ch?.url ? { url: ch.url } : {}),
    ...(ch?.title ? { title: ch.title } : {}),
    ...(ch?.normalized_title ? { normalizedTitle: ch.normalized_title } : {}),
  }
}
function progressData(sentIndex: number, sentOffset: number) {
  const chapter = chapterForProgress(sentIndex)
  const sourceId = activeChapterSourceId()
  const chapterUrl = chapter?.url?.trim() || undefined
  return {
    chapter_index: sentIndex,
    char_offset: sentOffset,
    chapter_title: chapter?.title ?? '',
    normalized_title: chapter?.normalized_title ?? '',
    chapter_ratio: chapterFraction(content.value?.content ?? '', sentOffset),
    client_updated_at: new Date().toISOString(),
    ...(sourceId ? { source_id: sourceId } : {}),
    ...(chapterUrl ? { chapter_url: chapterUrl } : {}),
  }
}
// An acknowledged PUT may outlive its ReaderView. Rebase only the exact
// same-owner checkpoint/writer and prior CAS version, preserving a newer draft.
async function saveCheckpoint(requestedBook: string, session: number, version: number, next: Model<'Progress'>) {
  if (!sameSession(session)) return
  if (next.book_id !== requestedBook || next.version <= version) throw new Error('invalid progress acknowledgement')
  const key = bookKey(owner, requestedBook)
  await db.transaction('rw', db.positions, async () => {
    const stored = await db.positions.get(key)
    if (!sameSession(session) || stored?.owner !== owner || stored.writer !== positionWriter || !stored.dirty || stored.base.version !== version) throw new NewerReadingCheckpoint()
    await putPosition({ ...stored, base: { ...next }, dirty: stored.index !== next.chapter_index || stored.offset !== next.char_offset })
  })
}

async function persistLocal(selectedRemote?: Model<'Progress'>, acknowledgement = false) {
  const base = selectedRemote ?? baseProgress.value
  if ((!selectedRemote && (recovery.value || chapterIdentityUnverified.value)) || !base || !sameSession(ownerSession) || disposed) return
  // A checkpoint must not queue the old position behind an in-flight remote selection.
  if (!selectedRemote && remotePositionWrite) return remotePositionWrite
  const book = bookId.value, epoch = saveEpoch, session = getSessionGeneration()
  const current = () => !disposed && epoch === saveEpoch && book === bookId.value && getSession()?.user.id === owner && session === getSessionGeneration()
  const visiblePosition = { index: index.value, offset: offset.value }
  const position = selectedRemote ? visiblePosition : localBeforeRemote ?? visiblePosition
  try {
    const rowDirty = !selectedRemote && dirty.value
    const chapterIdentity = rowDirty ? (preservedDraftChapter ?? draftChapterIdentity(position.index)) : undefined
    const row = { key: bookKey(owner, book), owner, base: { ...base }, ...position, dirty: rowDirty, writer: positionWriter, ...(chapterIdentity ? { chapter: chapterIdentity } : {}) }
    const writingRevision = revision
    await db.transaction('rw', db.positions, async () => {
      const stored = await db.positions.get(row.key)
      // Include dirty writes queued before pagehide, across only the captured
      // session's invalidation and immediate teardown.
      const hiding = row.dirty && !acknowledgement && hidingEpoch === epoch &&
        (disposed ? saveEpoch === epoch + 1 : epoch === saveEpoch && book === bookId.value) &&
        sessionSnapshot().state === 'unknown' && getSessionGeneration() === session + 1
      if (!current()&&!hiding) return
      if (acknowledgement && stored?.writer !== positionWriter) throw new NewerReadingCheckpoint()
      // Only this view's explicitly changed location may supersede a newer
      // other-tab checkpoint. A bootstrap/retry/idle write uses its snapshot.
      if (!acknowledgement && (selectedRemote || writingRevision === checkpointRevision) &&
          !samePosition(stored, checkpointSnapshot)) throw new NewerReadingCheckpoint()
      if (!selectedRemote && !acknowledgement && !row.dirty && stored?.dirty && stored.writer !== positionWriter) throw new NewerReadingCheckpoint()
      await putPosition(row)
      if (current()) { checkpointSnapshot = row; checkpointRevision = writingRevision }
    })
    if (current()) localFault.value = false
  } catch (e) { if (current() && !(e instanceof NewerReadingCheckpoint)) localFault.value = true; throw e }
}
// Keep confirmed server state when a navigation guard is still pending or
// later cancels. This is called only while the original reader remains current.
function applyConfirmedProgress(next: Model<'Progress'>, sentRevision: number, checkpointError: unknown) {
  baseProgress.value = next; dirty.value = revision !== sentRevision; uncertain.value = false
  localFault.value = Boolean(checkpointError && !(checkpointError instanceof NewerReadingCheckpoint))
  saveError.value = checkpointError instanceof NewerReadingCheckpoint
    ? '本机阅读记录已变化或被清理，迟到回执未覆盖该记录。'
    : checkpointError ? '进度已同步，但本机记录更新失败，请保持页面打开并重试保存' : ''
}
function readingOffset() {
  if (!body.value || !viewport.value) return offset.value
  const nodes = body.value.querySelectorAll<HTMLElement>('.chapter-paragraph')
  if (!nodes.length) return offset.value
  const threshold = readingTop(viewport.value, immersive.value ? undefined : readerHeader.value)
  let target = nodes[0]!
  for (const node of nodes) {
    if (node.getBoundingClientRect().bottom > threshold) { target = node; break }
    target = node
  }
  const start = Number(target.dataset.start ?? '0') || 0
  const text = target.firstChild
  if (!(text instanceof Text)) return start
  return Math.min(start + visibleOffset(text, viewport.value, threshold), codePointLength(content.value?.content ?? ''))
}
function capture(active = false) {
  // A previewed remote chapter or unverified chapter identity must not replace the local position.
  if (!baseProgress.value || recovery.value || chapterIdentityUnverified.value || localBeforeRemote || error.value || loading.value || restoring.value || !body.value || !viewport.value) return
  const next = readingOffset()
  // Passive checkpoints (e.g. tab hide on a short chapter where scrollTop cannot
  // reach the restored offset) must not bump revision and bypass NewerReadingCheckpoint.
  if (!active && !userMovedSinceRestore && restoredLayoutOffset !== undefined && next === restoredLayoutOffset) return
  if (offset.value !== next) {
    offset.value = next; dirty.value = true; revision++
    if (!needsLiveDirectoryVerify.value) preservedDraftChapter = undefined
    else preservedDraftChapter ??= draftChapterIdentity(index.value)
    userMovedSinceRestore = true
  }
}
function scroll() {
  updateScrollPercent()
  if (restoring.value || loading.value) return
  userMovedSinceRestore = true
  clearTimeout(timer); timer = setTimeout(() => { capture(true); void flush() }, 600)
}
function conflictProgress(e: ApiError) {
  const data = e.data as { error?: { details?: { current?: Model<'Progress'> } } } | null
  const current = data?.error?.details?.current
  return current && current.version > 0 ? current : undefined
}
// PUTs whose outcome is unknown. A later check may find one of them committed.
let unconfirmedPuts: UnconfirmedPut[] = []
function rememberPut(version: number, data: ReturnType<typeof progressData>) {
  unconfirmedPuts = [...unconfirmedPuts.filter(put => put.version === version),
    { version, index: data.chapter_index, offset: data.char_offset, at: data.client_updated_at }]
}
async function adoptOwnPut(remote: Model<'Progress'>): Promise<boolean> {
  baseProgress.value = remote; uncertain.value = false; saveError.value = ''
  dirty.value = index.value !== remote.chapter_index || offset.value !== remote.char_offset
  try {
    await persistLocal(undefined, true)
    return true
  } catch (e) {
    if (e instanceof NewerReadingCheckpoint) {
      saveError.value = '本机阅读记录已变化或被清理，迟到回执未覆盖该记录。'
      return false
    }
    return true
  }
}
function canSyncProgress() {
  return !reviewing.value && !recovery.value && !needsLiveDirectoryVerify.value && !chapterIdentityUnverified.value
}
function createProgressTask() { return singleFlight(async (): Promise<boolean> => {
  if (!canSyncProgress()) return false
  if (disposed || !sameSession(ownerSession) || !baseProgress.value || !book.value) return true
  if (departure?.epoch === saveEpoch || saving.value) return false
  const requestedBook = bookId.value, epoch = saveEpoch, session = getSessionGeneration()
  const current = () => !disposed && epoch === saveEpoch && requestedBook === bookId.value && getSession()?.user.id === owner && session === getSessionGeneration()
  try {
    try { await persistLocal() } catch (e) { if (current()) saveError.value = e instanceof NewerReadingCheckpoint ? '另一标签页已更新本机阅读记录，旧草稿未同步，请重新打开核对。' : '本机记录未保存，请保持页面打开并重试保存'; if(e instanceof NewerReadingCheckpoint) return false }
    if (!current() || departure?.epoch === epoch) return false
    if (conflict.value) return false
    if (!dirty.value) { saveError.value = localFault.value ? '进度已同步，但本机记录更新失败，请保持页面打开并重试保存' : ''; return !localFault.value }
    while (dirty.value) {
      if (!current() || departure?.epoch === epoch) return false
      const sentRevision = revision, sentIndex = index.value, sentOffset = offset.value
      saving.value = true
      let next: Model<'Progress'>
      const version = baseProgress.value!.version, data = progressData(sentIndex, sentOffset)
      try {
        next = await withDeadline(signal => { if (!current()) throw new DOMException('Aborted', 'AbortError'); return api.saveProgress(requestedBook, data, version, signal) })
      } catch (e) {
        if (!current()) return false
        const remote = e instanceof ApiError && e.status === 409 ? conflictProgress(e) : undefined
        if (remote && remote.book_id === requestedBook && isOwnPut(unconfirmedPuts, remote)) {
          const adopted = await adoptOwnPut(remote)
          if (!current() || !adopted) return false
          continue
        }
        if (revision !== sentRevision) {
          try { await persistLocal() } catch (checkpointError) {
            if (checkpointError instanceof NewerReadingCheckpoint && current()) { saveError.value = '另一标签页已更新本机阅读记录，旧草稿未同步，请重新打开核对。'; return false }
          }
          if (!current()) return false
        }
        if (e instanceof ApiError && e.status === 409 && e.code === 'chapter_identity_mismatch') {
          chapterIdentityUnverified.value = true
          conflict.value = undefined
          uncertain.value = false
          saveError.value = errorText(e) + (localFault.value ? '；本机记录也未保存，请保持页面打开并重试' : '')
          return false
        }
        if (e instanceof ApiError && e.status === 409) { conflict.value = conflictProgress(e); uncertain.value = !conflict.value }
        else uncertain.value = !(e instanceof ApiError && e.status >= 400 && e.status < 500)
        if (uncertain.value) rememberPut(version, data)
        const localMessage = localFault.value ? '本机记录也未保存，请保持页面打开' : '阅读位置已保存在本机'
        saveError.value = uncertain.value ? (e instanceof RequestDeadlineError ? '保存等待超时，结果尚未确认；' : '连接或响应异常，保存结果尚未确认；') + localMessage : errorText(e) + (localFault.value ? '；本机记录也未保存，请保持页面打开并重试' : '')
        return false
      }
      const leaving = departure?.epoch === epoch ? departure : undefined
      if (leaving) await leaving.checkpoint.catch(() => undefined)
      if (!current() || (leaving && departure === leaving)) {
        let checkpointError: unknown
        try { await saveCheckpoint(requestedBook, session, version, next) } catch (e) { checkpointError = e }
        if (current()) applyConfirmedProgress(next, sentRevision, checkpointError)
        // A departure never starts another PUT, even when a later guard
        // cancels the navigation. The active view now has the confirmed base.
        return false
      }
      baseProgress.value = next; dirty.value = revision !== sentRevision; saveError.value = ''; uncertain.value = false
      // The server has acknowledged this version. A local failure cannot undo it.
      try { await persistLocal(undefined, true) }
      catch (e) {
        if (current()) {
          saveError.value = e instanceof NewerReadingCheckpoint
            ? '本机阅读记录已变化或被清理，迟到回执未覆盖该记录。'
            : dirty.value ? '上次进度已同步，但新位置及本机记录仍待保存，请保持页面打开并重试' : '进度已同步，但本机记录更新失败，请保持页面打开并重试保存'
        }
        return false
      }
      if (!current()) return false
    }
    return true
  } finally { if (current() && departurePutEpoch !== epoch) saving.value = false }
}) }
let saveProgressTask = createProgressTask()
function flush(retryUncertain = false): Promise<boolean> {
  if (!uncertain.value || retryUncertain) return saveProgressTask()
  // Scroll, hide and leave may checkpoint locally, but must not replay an unknown PUT.
  const epoch = saveEpoch
  return persistLocal().then(() => false, () => {
    if (!disposed && epoch === saveEpoch) saveError.value = '保存结果待确认，且本机记录未保存，请保持页面打开'
    return false
  })
}
// Automatic checks stay quiet unless they settle the question.
async function reviewProgress(automatic = false): Promise<boolean> {
  if (!uncertain.value || reviewing.value || saving.value || loading.value || restoring.value || !baseProgress.value) return false
  const requestedBook = bookId.value, epoch = saveEpoch, session = getSessionGeneration()
  const current = () => !disposed && epoch === saveEpoch && requestedBook === bookId.value && getSession()?.user.id === owner && session === getSessionGeneration()
  clearTimeout(timer); capture(); reviewing.value = true
  try {
    try { await persistLocal() } catch (checkpointError) {
      if (checkpointError instanceof NewerReadingCheckpoint) {
        if (current()) saveError.value = '另一标签页已更新本机阅读记录，旧草稿未同步，请重新打开核对。'
        return false
      }
      /* The explicit status below retains the local failure. */
    }
    if (!current()) return false
    const remote = await withDeadline(signal => api.progress(requestedBook, signal))
    if (!current()) return false
    const state = remoteProgressState(baseProgress.value!, remote)
    if (state === 'advanced' && isOwnPut(unconfirmedPuts, remote)) { const adopted = await adoptOwnPut(remote); return current() && adopted }
    if (automatic && state === 'unchanged') return true
    if (state === 'advanced') { conflict.value = remote; saveError.value = '服务器进度版本已变化，请选择要保留的位置' }
    else saveError.value = state === 'unchanged' ? '尚未观察到新的服务器版本，原保存结果仍待确认；可重试保存或稍后再次核对' : '服务器进度数据异常，请重新打开书籍核对'
    if (localFault.value) saveError.value += '；本机记录也未保存，请保持页面打开'
  } catch (e) { if (current() && !automatic) saveError.value = e instanceof RequestDeadlineError ? '核对等待超时，保存结果仍待确认' : '暂时无法核对服务器进度，保存结果仍待确认' }
  finally { if (current()) reviewing.value = false }
  return false
}
// An unknown PUT is never replayed blindly: read the server first, then retry on
// the original version, which the server rejects if anything else was committed.
const syncCheckDelays = [5_000, 15_000, 30_000, 60_000]
let syncCheckTimer: ReturnType<typeof setTimeout> | undefined, syncChecks = 0
function scheduleSyncCheck(delay?: number) {
  clearTimeout(syncCheckTimer)
  if (disposed || !uncertain.value || conflict.value) return
  syncCheckTimer = setTimeout(() => { void runSyncCheck() }, delay ?? syncCheckDelays[Math.min(syncChecks, syncCheckDelays.length - 1)])
}
async function runSyncCheck() {
  const epoch = saveEpoch
  if (!sameSession(ownerSession) || departure?.epoch === epoch) return
  if (navigator.onLine !== false && !reviewing.value && !saving.value && !loading.value && !restoring.value) {
    syncChecks++
    if (await reviewProgress(true) && !disposed && epoch === saveEpoch) await flush(true)
    if (disposed || epoch !== saveEpoch) return
  }
  scheduleSyncCheck()
}
watch(uncertain, value => { clearTimeout(syncCheckTimer); syncChecks = 0; if (value) scheduleSyncCheck() })
async function restorePosition(current: () => boolean = () => true) {
  await nextTick()
  if (!current() || !viewport.value) return
  viewport.value.scrollTop = 0
  const threshold = readingTop(viewport.value, immersive.value ? undefined : readerHeader.value)
  const nodes = body.value ? Array.from(body.value.querySelectorAll<HTMLElement>('.chapter-paragraph')) : []
  if (offset.value > 0 && nodes.length) {
    let target = nodes[0]!
    for (const node of nodes) { if ((Number(node.dataset.start ?? '0') || 0) <= offset.value) target = node; else break }
    const start = Number(target.dataset.start ?? '0') || 0
    const text = target.firstChild
    if (text instanceof Text) {
      const within = Math.max(0, offset.value - start)
      const range = document.createRange(); range.setStart(text, utf16Offset(text.data, within)); range.collapse(true)
      viewport.value.scrollTop += range.getBoundingClientRect().top - threshold
    } else {
      viewport.value.scrollTop = Math.max(0, target.getBoundingClientRect().top - threshold)
    }
  }
  updateScrollPercent()
  try { restoredLayoutOffset = readingOffset() } catch { restoredLayoutOffset = undefined }
  userMovedSinceRestore = false
}
async function changeAppearance(action: () => void) {
  if (loading.value || restoring.value || config.loading) return
  clearTimeout(timer); capture(true); restoring.value = true
  try { action(); await restorePosition(); await new Promise<void>(resolve => requestAnimationFrame(() => resolve())) }
  finally { restoring.value = false }
  void flush()
}
async function boundDeadline<T>(signal: AbortSignal, ms: number, run: (signal: AbortSignal) => Promise<T>) {
  throwIfAborted(signal)
  try {
    return await withDeadline(async deadline => {
      const combined = anySignal([signal, deadline])
      try { const value = await run(combined); throwIfAborted(combined); return value }
      catch (error) {
        throwIfAborted(signal); throwIfAborted(deadline)
        // An interrupted transport can reject with AbortError without either
        // of our controllers being cancelled (e.g. mobile network handover).
        if (typeof error === 'object' && error !== null && 'name' in error && error.name === 'AbortError') {
          throw new TypeError('网络连接中断，请重试')
        }
        throw error
      }
    }, ms)
  } catch (error) { throwIfAborted(signal); throw error }
}
function fetchChapter(request: ChapterRequest) {
  const matches = (body: Model<'ChapterContent'>) =>
    matchesChapter(liveDirectory.value || toc.value?.source_version != null ? toc.value : undefined, request.index, body)
  const check = readingCacheValidity(request.owner, request.bookId, request.signal)
  return loadChapter({ ...request, matches }, { fetch: async (id, index, signal, refresh) => {
    const cached = !refresh && !request.skipLocal && await getChapter(request.owner, id, index, request.context).then(c => Boolean(c && matches(c)), () => false)
    check()
    return boundDeadline(signal, cached ? 2_500 : 15_000, sig => api.content(id, index, sig, refresh))
  }, read: getChapter, write: putChapter,
    cacheError: () => { saveError.value = '章节缓存不可用，离线阅读暂不可用' },
  })
}
const rulesVersion = ref('')
const rulesState = ref<RulesVersionState>('confirmed')
const chapterIdentityUnverified = ref(false)
function activeChapterContext(b: Model<'Book'>) { return chapterContext(b, rulesVersion.value) }
async function openChapter(i: number, at = 0, options: ChapterOptions = {}) {
  if (!book.value) return false
  controller.abort(); controller = new AbortController(); const signal = controller.signal, serial = ++generation
  const rulesUnknown = rulesState.value === 'unknown'
  const rulesUnconfirmed = rulesState.value !== 'confirmed'
  const request = {
    owner,
    bookId: bookId.value,
    context: activeChapterContext(book.value),
    index: i,
    signal,
    refresh: options.refresh,
    skipLocal: options.skipLocal || rulesUnknown,
    skipCacheWrite: rulesUnconfirmed,
    preferCache: options.preferCache ?? !options.refresh,
  }, total = book.value.total_chapters
  const current = () => !signal.aborted && serial === generation && sameSession(ownerSession)
  activeChapter={index:i,offset:at,options}
  loading.value = true; restoring.value = true; error.value = ''; failedChapter = undefined
  try {
    const loaded = await fetchChapter(request)
    if (!current()) return false
    let identityVerified = true
    if ('mismatched' in loaded && loaded.mismatched) {
      // Directory reordered or drifted mid-read: refresh TOC so chapter identity
      // is strictly confirmed before caching or recording progress, even if
      // initial bootstrap fell back to offline progress.
      identityVerified = false
      try {
        const refreshed = await boundDeadline(signal, 8_000, sig => api.chapters(request.bookId, false, undefined, sig))
        if (!current()) return false
        const currentBook = toRaw(book.value)
        const updatedBook = currentBook ? { ...currentBook, total_chapters: refreshed.total } : undefined
        const matched = matchesChapter(refreshed, i, loaded.result, { requireRow: true })
        const shouldCacheChapter = matched && !request.skipCacheWrite && cacheOwnerActive.value &&
          Boolean(updatedBook && activeChapterContext(updatedBook) === request.context)
        if (updatedBook) {
          const persistedRules = rulesState.value === 'confirmed' && rulesVersion.value
            ? rulesVersion.value
            : undefined
          await persistCachedBook(
            {
              key: bookKey(request.owner, request.bookId),
              owner: request.owner,
              book: updatedBook,
              toc: refreshed,
              ...(persistedRules ? { rulesVersion: persistedRules } : {}),
            },
            {
              requireSameBookContext: true,
              isCurrent: current,
              ...(shouldCacheChapter ? { chapter: { index: i, context: request.context, content: loaded.result } } : {}),
            },
          ).catch(() => undefined)
        }
        if (!current()) return false
        const existingToc = toc.value
        const staleSourceVersion = existingToc != null && existingToc.source_id === refreshed.source_id &&
          existingToc.source_version != null && (refreshed.source_version == null || existingToc.source_version > refreshed.source_version)
        if (!staleSourceVersion) {
          toc.value = refreshed
          if (updatedBook) book.value = updatedBook
          liveDirectory.value = true
        }
        if (matched && !staleSourceVersion) {
          identityVerified = true
        } else {
          saveError.value = '目录已更新，请重新从目录选择本章'
        }
      } catch {
        if (!current()) return false
        saveError.value = '目录已变化，正文未写入本机缓存，请刷新目录后重试'
      }
    }
    if (!current()) return false
    chapterIdentityUnverified.value = !identityVerified
    content.value = loaded.result; index.value = i; offset.value = Math.min(Math.max(0, at), codePointLength(loaded.result.content)); offline.value = loaded.cached
    loading.value = false; await restorePosition(current)
    if (!current()) return false
    await new Promise<void>(resolve => requestAnimationFrame(() => resolve()))
    if (!current()) return false
    restoring.value = false
    if (identityVerified && !bootstrapOffline.value && cacheOwnerActive.value && request.bookId === bookId.value &&
        book.value && activeChapterContext(book.value) === request.context) {
      const order = readableChapterOrder.value, pos = order.indexOf(i)
      let neighbors: number[], keep: ReadonlySet<number> | undefined
      if (pos >= 0) {
        // Directory indices can be sparse. Retain and prefetch adjacent
        // readable positions, rather than inventing numeric chapter indices.
        neighbors = [pos + 1, pos + 2, pos - 1, pos - 2].flatMap(p => order[p] === undefined ? [] : [order[p]!])
        keep = new Set([i, ...neighbors])
      } else {
        // Incomplete/missing directory: preserve the numeric fallback, but
        // prefer actual immediate neighbours reported by the chapter API.
        const valid = (n: number | null | undefined): n is number => typeof n === 'number' && Number.isSafeInteger(n) && n >= 0 && n !== i
        const next = loaded.result.next_chapter_index, prev = loaded.result.prev_chapter_index
        const reported = [next, prev].filter(valid)
        // Do not guess a numeric successor on a side that explicitly reports
        // a non-contiguous adjacent chapter or end of the book.
        const side = (neighbor: number | null | undefined, delta: number) =>
          neighbor === null ? [] : valid(neighbor) && neighbor !== i + delta ? [neighbor]
            : [i + delta, i + 2 * delta].filter(n => n >= 0 && n < total)
        neighbors = [...new Set([...reported, ...side(next, 1), ...side(prev, -1)])].slice(0, 4)
        if (reported.some(n => Math.abs(n - i) > 2)) keep = new Set([i, ...neighbors])
      }
      // Prune before neighbors can stall, retaining known sparse positions.
      void retainWindow(request.owner, request.bookId, i, keep).catch(() => undefined)
      void preloadChapters(neighbors, signal, async index => {
        if (current()) await fetchChapter({ ...request, index, refresh: false, skipLocal: rulesUnknown, skipCacheWrite: rulesUnconfirmed, preferCache: !rulesUnknown })
      })
    }
    return identityVerified
  } catch (e) {
    if (current()) {
      failedChapter = { index: i, offset: at }
      error.value = errorText(e)
    }
    return false
  } finally { if (current()) { activeChapter=undefined;loading.value = false; restoring.value = false } }
}
async function reloadChapter() {
  if (recovery.value || !baseProgress.value || !book.value || (!content.value && !failedChapter)) return boot(true)
  clearTimeout(timer)
  capture(true)
  const target = failedChapter ?? { index: index.value, offset: offset.value }
  const chapterChanged = target.index !== index.value
  if (!await openChapter(target.index, target.offset, { refresh: book.value.book_type === 'online' })) return
  if (chapterChanged) { dirty.value = true; revision++; preservedDraftChapter = undefined; userMovedSinceRestore = true }
  await flush()
}
function restoreReadableIndex(requested: number, total: number, hasDraft = false) {
  const known = readableChapterIndices.value
  if (known.has(requested)) return requested
  // Without the live full directory, keep legacy range fallback for synced positions,
  // but never transplant a draft and its character offset to a different chapter.
  if (!directoryComplete.value) return hasDraft ? requested : Math.min(requested, Math.max(0, total - 1))
  if (hasDraft) return undefined
  let last = -1
  for (const chapter of known) last = Math.max(last, chapter)
  // Preserve the existing synchronized tail rule; interior gaps require a user choice.
  return requested > last ? last : undefined
}
function askForChapter(base: Model<'Progress'>, draft: boolean, remote?: Model<'Progress'>) {
  recovery.value = { draft }
  baseProgress.value = base
  dirty.value = draft
  conflict.value = remote
  loading.value = false
}
async function boot(refresh = false) {
  resetQuickCache()
  cancelRecoveryTasks()
  directoryQuery.value = ''
  saveEpoch++; saveProgressTask = createProgressTask(); checkpointSnapshot = undefined; checkpointRevision = revision; departure = undefined; departurePutEpoch = undefined; unconfirmedPuts = []; localFault.value = false; saving.value = false; uncertain.value = false; reviewing.value = false
  localBeforeRemote = undefined; remotePositionWrite = undefined
  preservedDraftChapter = undefined; userMovedSinceRestore = false; restoredLayoutOffset = undefined
  bookController.abort(); bookController = new AbortController(); controller.abort()
  const signal = bookController.signal, requestedBook = bookId.value
  function check() { throwIfAborted(signal); if (!owner || getSession()?.user.id !== owner) throw new DOMException('Aborted', 'AbortError') }
  booting.value = true; loading.value = true; restoring.value = false; offline.value = false; content.value = undefined; error.value = ''; conflict.value = undefined; dirty.value = false; saveError.value = ''
  book.value = undefined; toc.value = undefined; baseProgress.value = undefined; failedChapter = undefined; rulesVersion.value = ''; rulesState.value = 'confirmed'; chapterIdentityUnverified.value = false
  recovery.value = undefined; liveDirectory.value = false; bootstrapOffline.value = false
  recoveryDraft.value = undefined; recoveryTrusted.value = false; draftIdentityAmbiguous.value = false; needsLiveDirectoryVerify.value = false
  unsyncedDraftBeforeReselect.value = undefined; discardingDraft.value = false; pendingReselectTarget = undefined
  let loadedLocalDraft: LocalPosition | undefined
  try {
    check()
    // Cloud settings retain their own synchronization lifecycle, without blocking a cached book.
    void config.initialize(owner)
    const key = bookKey(owner, requestedBook)
    const [local, cachedBook] = await Promise.all([
      db.positions.get(key).catch(() => { throw new Error('本机缓存不可用') }),
      db.books.get(key).catch(() => undefined),
    ])
    loadedLocalDraft = local
    check()
    checkpointSnapshot=local; checkpointRevision=revision
    const deadline = local && cachedBook ? 2_500 : 15_000
    const rawSwitchSource = Array.isArray(route.query.switch_source) ? route.query.switch_source[0] : route.query.switch_source
    const requestedReselectSource = typeof rawSwitchSource === 'string' && rawSwitchSource.trim() ? rawSwitchSource.trim() : undefined
    const routerState = (router.options.history?.state as { reselectBookUrl?: unknown } | null)
      ?? (window.history.state as { reselectBookUrl?: unknown } | null)
    const requestedReselectBookUrl = requestedReselectSource && typeof routerState?.reselectBookUrl === 'string'
      ? routerState.reselectBookUrl.trim() || undefined
      : undefined
    const consumeSwitchSourceQuery = () => {
      if (!requestedReselectSource) return
      const rest = { ...route.query }
      delete rest.switch_source
      void router.replace({ path: route.path, query: rest }).catch(() => undefined)
    }
    let liveTOC: Model<'ChapterList'> | undefined, liveBook: Model<'Book'> | undefined
    let prefetchedBook: Model<'Book'> | undefined
    if (requestedReselectSource) {
      try {
        prefetchedBook = await boundDeadline(signal, deadline, request => api.book(requestedBook, request))
      } catch (e) {
        check()
        if (!canReadOffline(e)) throw e
      }
      check()
      if (prefetchedBook) {
        consumeSwitchSourceQuery()
        if (prefetchedBook.book_type === 'online' && (prefetchedBook.needs_source === true || prefetchedBook.active_source_id === null)) {
          book.value = prefetchedBook
          loading.value = false
          booting.value = false
          if (local?.dirty) {
            dirty.value = true
            unsyncedDraftBeforeReselect.value = local
            pendingReselectTarget = { sourceId: requestedReselectSource, bookUrl: requestedReselectBookUrl }
            saveError.value = '本机存在未同步的离线阅读草稿，切换书源前请先核对或处理草稿'
            return
          }
          await nextTick()
          check()
          void switcher.value?.open({ sourceId: requestedReselectSource, bookUrl: requestedReselectBookUrl })
          return
        }
      }
    }
    const bootstrap = await loadBookBootstrap(
      { owner, bookId: requestedBook, local, signal },
      {
        fetchBook: async (id, sig) => { liveBook = prefetchedBook ?? await boundDeadline(sig, deadline, request => api.book(id, request)); return liveBook },
        onBookLoaded: metadata => { check(); book.value = metadata },
        fetchChapters: async (id, sig) => { liveTOC = await boundDeadline(sig, deadline, request => api.chapters(id, false, undefined, request)); return liveTOC },
        fetchProgress: (id, sig) => boundDeadline(sig, deadline, request => api.progress(id, request)),
        fetchReplaceRules: sig => boundDeadline(sig, deadline, request => api.replaceRules(request)),
        readCachedBook: (userId, id) => db.books.get(bookKey(userId, id)),
        writeCachedBook: entry => persistCachedBook(entry, { isCurrent: () => !signal.aborted && getSession()?.user.id === owner }),
        chapterContext,
        bookKey,
      },
    )
    await fontAppearance.ready()
    check()
    book.value = bootstrap.book; toc.value = bootstrap.toc; offline.value = bootstrap.offline; bootstrapOffline.value = bootstrap.offline
    rulesVersion.value = bootstrap.rulesVersion ?? ''
    rulesState.value = bootstrap.rulesState
    liveDirectory.value = liveTOC === bootstrap.toc
    const current = bootstrap.progress
    if (!toc.value.total) throw new Error('目录中没有可读章节，请检查书源或导入内容')
    const restored = reconcileProgress(current, local)
    let confirmedBase = restored.base
    let restoredIndex = restored.index
    if (restored.dirty && local?.chapter) {
      preservedDraftChapter = local.chapter
      if (liveDirectory.value) {
        const resolution = resolveDraftChapter(restored.index, local.chapter, toc.value)
        if (resolution.status === 'relocated') {
          restoredIndex = resolution.index
        } else if (resolution.status === 'ambiguous') {
          draftIdentityAmbiguous.value = true
          recoveryDraft.value = { index: restored.index, offset: restored.offset }
          if (liveBook && completeRecoveryCatalog(liveBook, bootstrap.toc, requestedBook) &&
              restored.conflict && remoteProgressState(restored.base, restored.conflict) === 'advanced' &&
              !readableChapterIndices.value.has(restored.conflict.chapter_index)) {
            recoveryTrusted.value = true
          }
          saveError.value = '目录已变化，无法自动确认离线阅读草稿对应的章节，已暂停自动同步；请手动选择章节或采用服务器进度'
          return askForChapter(restored.base, true, restored.conflict)
        }
      } else {
        // Offline / stale directory boot: defer PUT until live TOC verification on reconnect.
        needsLiveDirectoryVerify.value = true
      }
    }
    const initialChapter = restoreReadableIndex(restoredIndex, book.value.total_chapters, restored.dirty)
    if (initialChapter === undefined) {
      if (restored.dirty) recoveryDraft.value = { index: restoredIndex, offset: restored.offset }
      if (restored.dirty && liveBook && liveDirectory.value && completeRecoveryCatalog(liveBook, bootstrap.toc, requestedBook) &&
          restored.conflict && remoteProgressState(restored.base, restored.conflict) === 'advanced' &&
          !readableChapterIndices.value.has(restored.conflict.chapter_index)) {
        recoveryDraft.value = { index: restoredIndex, offset: restored.offset }
        recoveryTrusted.value = true
      }
      return askForChapter(restored.base, restored.dirty, restored.conflict)
    }
    const initialOffset = initialChapter !== restoredIndex ? 0 : restored.offset
    if (!await openChapter(initialChapter, initialOffset, {
      refresh: refresh && book.value.book_type === 'online',
    })) {
      if ((failedChapter || chapterIdentityUnverified.value) && !signal.aborted && sameSession(ownerSession)) {
        if (failedChapter) {
          index.value = initialChapter
          offset.value = initialOffset
        }
        baseProgress.value = confirmedBase; dirty.value = restored.dirty; conflict.value = restored.conflict
      }
      return
    }
    check()
    if (!restored.dirty && !offline.value && current.char_offset === 0 && current.chapter_ratio > 0) {
      try {
        const adjusted = await boundDeadline(signal, deadline, request => api.progress(requestedBook, request))
        check()
        if (adjusted.version !== confirmedBase.version) {
          const adjustedChapter = restoreReadableIndex(adjusted.chapter_index, bootstrap.book.total_chapters)
          if (adjustedChapter === undefined) return askForChapter(adjusted, false)
          const adjustedOffset = adjustedChapter === adjusted.chapter_index ? adjusted.char_offset : 0
          if (!await openChapter(adjustedChapter, adjustedOffset)) {
            check()
            if (failedChapter || chapterIdentityUnverified.value) {
              // Preserve the newer optimistic-lock basis. Never checkpoint the
              // first chapter's body against the adjusted chapter's position.
              if (failedChapter) {
                content.value = undefined
                index.value = adjustedChapter
                offset.value = adjustedOffset
              }
              baseProgress.value = adjusted
            }
            return
          }
          confirmedBase = adjusted
        }
      } catch (e) { check(); saveError.value = '暂时无法核对精确阅读位置，已保留已加载正文。' + errorText(e) }
    }
    check()
    // Checkpoints can use the restored progress once its chapter has opened successfully.
    baseProgress.value = confirmedBase; dirty.value = restored.dirty; conflict.value = restored.conflict
    try { await persistLocal() } catch(e) { if (!signal.aborted) saveError.value = e instanceof NewerReadingCheckpoint ? '另一标签页已更新本机阅读记录，旧草稿未同步，请重新打开核对。' : '本机缓存不可用'; if(e instanceof NewerReadingCheckpoint) return }
    if (!signal.aborted && dirty.value && !conflict.value) void flush()
  } catch (e) {
    if (!signal.aborted && sameSession(ownerSession)) {
      if (loadedLocalDraft?.dirty && book.value?.book_type === 'online' && (book.value.needs_source === true || book.value.active_source_id === null)) {
        dirty.value = true
        unsyncedDraftBeforeReselect.value = loadedLocalDraft
        saveError.value = '本机存在未同步的离线阅读草稿，切换书源前请先核对或处理草稿'
      }
      error.value = errorText(e); loading.value = false; restoring.value = false
    }
  }
  finally { if (!signal.aborted) booting.value = false }
}
const chapterSyncGrace = 600
async function changeChapter(i: string | number, at = 0) {
  if (!baseProgress.value || conflict.value) return
  const target = Number(i)
  const knownChapter = readableChapterIndices.value.has(target)
  if (!Number.isSafeInteger(target) || target < 0 ||
      (!knownChapter && (directoryComplete.value || target >= (book.value?.total_chapters ?? 0)))) return
  const pending = recovery.value, epoch = saveEpoch
  if (!pending) {
    capture(true)
    // The local checkpoint protects the position. A slow upload continues in the
    // background, while a quick reply can still report a conflict before leaving.
    await persistLocal().catch(() => undefined)
    let grace: ReturnType<typeof setTimeout> | undefined
    await Promise.race([flush(), new Promise(resolve => { grace = setTimeout(resolve, chapterSyncGrace) })])
    clearTimeout(grace)
  }
  if (epoch !== saveEpoch || conflict.value || getSession()?.user.id !== owner) return
  drawer.value?.close()
  if (!await openChapter(target, at) || epoch !== saveEpoch || recovery.value !== pending) return
  // For an ambiguous draft identity without a version conflict, choosing a
  // chapter from the directory explicitly resolves the relocation; otherwise
  // previewing under missing-draft recovery keeps the unsynced draft intact.
  if (pending?.draft && !draftIdentityAmbiguous.value) return
  recovery.value = undefined
  recoveryDraft.value = undefined; recoveryTrusted.value = false; draftIdentityAmbiguous.value = false
  needsLiveDirectoryVerify.value = false; preservedDraftChapter = undefined; userMovedSinceRestore = true
  dirty.value = true; revision++
  // An upload of the previous chapter may still be running and share its outcome.
  if (saving.value) await persistLocal().catch(() => undefined)
  await flush()
}
async function adoptServerPosition() {
  if (!draftIdentityAmbiguous.value || conflict.value || !baseProgress.value || reviewing.value || saving.value || loading.value || restoring.value) return
  const target = baseProgress.value, epoch = saveEpoch, requestedBook = bookId.value, session = getSessionGeneration()
  if (!readableChapterIndices.value.has(target.chapter_index)) return
  const current = () => !disposed && epoch === saveEpoch && requestedBook === bookId.value && session === getSessionGeneration() && getSession()?.user.id === owner
  reviewing.value = true
  try {
    if (!await openChapter(target.chapter_index, target.char_offset) || !current()) return
    preservedDraftChapter = undefined; draftIdentityAmbiguous.value = false; needsLiveDirectoryVerify.value = false
    remotePositionWrite = persistLocal(target)
    await remotePositionWrite
    if (!current()) return
    baseProgress.value = target; dirty.value = false; uncertain.value = false
    recovery.value = undefined; recoveryDraft.value = undefined; recoveryTrusted.value = false; saveError.value = ''
  } catch (e) {
    if (current()) saveError.value = errorText(e)
  } finally {
    if (!disposed && epoch === saveEpoch && requestedBook === bookId.value) { reviewing.value = false; remotePositionWrite = undefined }
  }
}
async function keepMine() {
  if (draftIdentityAmbiguous.value || (recovery.value?.draft && !recoveryDraftAvailable.value) || !conflict.value || reviewing.value || saving.value || loading.value || restoring.value) return
  const remote = conflict.value, local = recovery.value?.draft ? recoveryDraft.value : localBeforeRemote
  if (local) {
    const epoch = saveEpoch, requestedBook = bookId.value, session = getSessionGeneration()
    if (getSession()?.user.id !== owner || !await openChapter(local.index, local.offset)) return
    if (disposed || epoch !== saveEpoch || requestedBook !== bookId.value ||
        session !== getSessionGeneration() || conflict.value !== remote) return
    localBeforeRemote = undefined
  }
  recovery.value = undefined; recoveryDraft.value = undefined; recoveryTrusted.value = false; draftIdentityAmbiguous.value = false
  needsLiveDirectoryVerify.value = false; preservedDraftChapter = undefined; userMovedSinceRestore = true; cancelRecoveryTasks()
  baseProgress.value = remote; conflict.value = undefined; uncertain.value = false; dirty.value = true; revision++
  await flush()
}
async function useRemote() {
  if (!remoteChapterAvailable.value || !conflict.value || reviewing.value || saving.value || loading.value || restoring.value) return
  const remote = conflict.value, epoch = saveEpoch, requestedBook = bookId.value, session = getSessionGeneration()
  const sameReader = () => !disposed && epoch === saveEpoch && requestedBook === bookId.value
  const current = () => sameReader() && session === getSessionGeneration() && getSession()?.user.id === owner && conflict.value === remote
  if (remote.book_id !== requestedBook || !current()) return
  const previousError = saveError.value
  clearTimeout(timer)
  if (!recovery.value) localBeforeRemote ??= { index: index.value, offset: offset.value }
  reviewing.value = true
  try {
    if (!await openChapter(remote.chapter_index, remote.char_offset) || !current()) return
    preservedDraftChapter = undefined; draftIdentityAmbiguous.value = false; needsLiveDirectoryVerify.value = false
    remotePositionWrite = persistLocal(remote)
    await remotePositionWrite
    if (!current()) return
    baseProgress.value = remote; dirty.value = false; uncertain.value = false
    conflict.value = undefined; localBeforeRemote = undefined; recovery.value = undefined
    recoveryDraft.value = undefined; recoveryTrusted.value = false; cancelRecoveryTasks()
    if (saveError.value === previousError) saveError.value = ''
  } catch (e) {
    if (current()) saveError.value = e instanceof NewerReadingCheckpoint
      ? '另一标签页已更新本机阅读记录，请重新打开核对。'
      : '本机记录更新失败，请保持页面打开并重试选择'
  } finally {
    if (sameReader()) { reviewing.value = false; remotePositionWrite = undefined }
  }
}
async function leave() {
  if (!sameSession(ownerSession)) return
  cancelRecoveryTasks()
  clearTimeout(timer); capture()
  const epoch = saveEpoch, requestedBook = bookId.value, session = getSessionGeneration()
  if (departure?.epoch === epoch) {
    try { await departure.checkpoint } catch { if (dirty.value || uncertain.value) return false }
    return
  }
  const leaving: Departure = { epoch, checkpoint: persistLocal(), hadPut: saving.value }
  departure = leaving
  try { await leaving.checkpoint }
  catch {
    if (dirty.value || uncertain.value) {
      if (departure === leaving) departure = undefined
      saveError.value = '本机记录未保存，请先重试保存后再离开'; return false
    }
  }
  if(!disposed&&saveEpoch===epoch&&sameSession(session)&&(loading.value||restoring.value)){
    const target=activeChapter, restartBoot=booting.value
    leaving.resume=()=>{if(disposed||saveEpoch!==epoch||!sameSession(session))return
      if(restartBoot)void boot();else if(target)void openChapter(target.index,target.offset,target.options)
      else {loading.value=false;restoring.value=false}
    }
    bookController.abort();controller.abort()
  }
  if (disposed || saveEpoch !== epoch || !sameSession(session) || session !== ownerSession ||
      leaving.hadPut || saving.value || !dirty.value || uncertain.value || conflict.value ||
      !canSyncProgress() || !baseProgress.value || !book.value) return
  const version = baseProgress.value.version, sentRevision = revision
  const data = progressData(index.value, offset.value)
  saving.value = true; departurePutEpoch = epoch
  // No second IDB wait: begin the bounded request before the guard resolves.
  // Its acknowledgement may reach only the original writer/account checkpoint.
  void withDeadline(signal => {
    if (!sameSession(session)) throw new DOMException('Aborted','AbortError')
    return api.saveProgress(requestedBook, data, version, signal)
  }).then(async next => {
    if (!sameSession(session)) return
    if (next.book_id !== requestedBook || next.version <= version) throw new Error('invalid progress acknowledgement')
    let checkpointError: unknown
    try { await saveCheckpoint(requestedBook, session, version, next) } catch (e) { checkpointError = e }
    // A later guard can still cancel navigation after this acknowledgement.
    // Update only a still-mounted original view; never an unloaded one.
    if (!disposed && saveEpoch === epoch && requestedBook === bookId.value && sameSession(session)) {
      applyConfirmedProgress(next, sentRevision, checkpointError)
    }
  }).catch(e => {
    if (!disposed && saveEpoch === epoch && requestedBook === bookId.value && sameSession(session)) {
      if (e instanceof ApiError && e.status === 409) { conflict.value = conflictProgress(e); uncertain.value = !conflict.value }
      else uncertain.value = !(e instanceof ApiError && e.status >= 400 && e.status < 500)
      if (uncertain.value) rememberPut(version, data)
      saveError.value = '阅读位置已保存在本机，请核对同步结果'
    }
  }).finally(() => {
    if (!disposed && saveEpoch === epoch && sameSession(session) && departurePutEpoch === epoch) {
      departurePutEpoch = undefined; saving.value = false
    }
  })
  await Promise.resolve()
}
function online() {
  const epoch = saveEpoch, requestedBook = bookId.value
  void saveProgressTask.afterPending(async () => {
    if (disposed || epoch !== saveEpoch || requestedBook !== bookId.value || getSession()?.user.id !== owner || !navigator.onLine) return false
    if (rulesState.value !== 'confirmed') {
      try {
        const rules = await boundDeadline(bookController.signal, 8_000, sig => api.replaceRules(sig))
        if (disposed || epoch !== saveEpoch || requestedBook !== bookId.value || getSession()?.user.id !== owner) return false
        if (Array.isArray(rules)) {
          const nextRulesVersion = contentRulesVersion(rules)
          rulesVersion.value = nextRulesVersion
          rulesState.value = 'confirmed'
          if (book.value) {
            await persistBookRulesVersion(
              owner,
              toRaw(book.value),
              nextRulesVersion,
              () => !disposed && epoch === saveEpoch && requestedBook === bookId.value && getSession()?.user.id === owner,
            ).catch(() => undefined)
          }
        }
      } catch { /* Remain unconfirmed until rules endpoint recovers. */ }
    }
    if (needsLiveDirectoryVerify.value && dirty.value && !conflict.value && !recovery.value) {
      try {
        const liveToc = await boundDeadline(bookController.signal, 8_000, sig => api.chapters(requestedBook, false, undefined, sig))
        if (disposed || epoch !== saveEpoch || requestedBook !== bookId.value || getSession()?.user.id !== owner) return false
        const currentBook = toRaw(book.value)
        const updatedBook = currentBook ? { ...currentBook, total_chapters: liveToc.total } : undefined
        if (updatedBook) {
          const persistedRules = rulesState.value === 'confirmed' && rulesVersion.value ? rulesVersion.value : undefined
          await persistCachedBook(
            {
              key: bookKey(owner, requestedBook),
              owner,
              book: updatedBook,
              toc: liveToc,
              ...(persistedRules ? { rulesVersion: persistedRules } : {}),
            },
            {
              requireSameBookContext: true,
              isCurrent: () => !disposed && epoch === saveEpoch && requestedBook === bookId.value && getSession()?.user.id === owner,
            },
          ).catch(() => undefined)
        }
        if (disposed || epoch !== saveEpoch || requestedBook !== bookId.value || getSession()?.user.id !== owner) return false
        toc.value = liveToc
        if (updatedBook) book.value = updatedBook
        liveDirectory.value = true
        const resolution = resolveDraftChapter(index.value, preservedDraftChapter, liveToc)
        if (resolution.status === 'ambiguous') {
          draftIdentityAmbiguous.value = true
          needsLiveDirectoryVerify.value = false
          recoveryDraft.value = { index: index.value, offset: offset.value }
          saveError.value = '目录已变化，无法自动确认离线阅读草稿对应的章节，已暂停自动同步；请手动选择章节或采用服务器进度'
          if (baseProgress.value) askForChapter(baseProgress.value, true, conflict.value)
          return false
        }
        if (resolution.status === 'relocated') {
          index.value = resolution.index
          revision++
          if (content.value) {
            const readable = liveToc.items.filter(c => !c.is_volume)
            const pos = readable.findIndex(c => c.chapter_index === resolution.index)
            const relocatedRow = pos >= 0 ? readable[pos] : undefined
            content.value = {
              ...content.value,
              chapter: relocatedRow
                ? { ...content.value.chapter, ...relocatedRow }
                : { ...content.value.chapter, chapter_index: resolution.index },
              prev_chapter_index: pos > 0 ? readable[pos - 1]!.chapter_index : null,
              next_chapter_index: pos >= 0 && pos + 1 < readable.length ? readable[pos + 1]!.chapter_index : null,
            }
          }
        }
        needsLiveDirectoryVerify.value = false
        preservedDraftChapter = undefined
      } catch {
        return false
      }
    }
    if (uncertain.value) { syncChecks = 0; scheduleSyncCheck(1_000) }
    return flush()
  })
}
function checkpoint(pageHide = false) {
  if (!sameSession(ownerSession) || disposed || chapterIdentityUnverified.value) return
  clearTimeout(timer); capture()
  const epoch = saveEpoch
  if (pageHide) hidingEpoch = epoch
  // A slow in-flight PUT must not delay the newest local checkpoint.
  void persistLocal().catch(() => { if (!disposed && epoch === saveEpoch) saveError.value = '本机记录未保存，请保持页面打开并重试保存' })
  void flush()
}
const stopCheckpoint = watchPageCheckpoint(checkpoint)
window.addEventListener('online', online)
const removeDepartureHook = router.afterEach((_to, _from, failure) => {
  if (failure && departure?.epoch === saveEpoch) {const resume=departure.resume;departure=undefined;resume?.()}
})
onBeforeUnmount(removeDepartureHook)
onBeforeRouteLeave(leave)
onBeforeRouteUpdate((to, from) => { if (String(to.params.bookId) !== String(from.params.bookId)) return leave() })
sessionEvents.addEventListener('change', cacheSessionChanged)
watch(bookId, () => { resetQuickCache(); directoryQuery.value = '' }, { flush: 'sync' })
watch(bookId, () => { void boot() }, { immediate: true })
onBeforeUnmount(() => { sessionEvents.removeEventListener('change', cacheSessionChanged); resetQuickCache() })
onBeforeUnmount(() => { disposed = true; cancelRecoveryTasks(); saveEpoch++; stopCheckpoint(); clearTimeout(timer); clearTimeout(syncCheckTimer); bookController.abort(); controller.abort(); window.removeEventListener('online', online) })
</script>
<template>
  <main class="reader" :data-theme="config.theme" :style="{ ...(config.theme === 'scroll' ? scrollPalette : {}), '--reader-family': fontAppearance.family.value, '--reader-size': config.fontSize + 'px', '--reader-line-height': lineHeight, '--reader-para-gap': paragraphGaps[paragraphGap].value, '--reader-text-indent': paragraphIndent ? '2em' : '0', '--reader-max-width': readerWidths[readerWidth].pixels + 'px', '--reader-footer-height': footerHeight ? footerHeight + 'px' : undefined }">
    <header ref="readerHeader" v-show="!immersive" class="reader-header">
      <RouterLink to="/bookshelf" aria-label="返回书架">
        <svg class="reader-icon" viewBox="0 0 24 24" aria-hidden="true"><path d="M14 6l-6 6 6 6" /></svg><span>书架</span>
      </RouterLink>
      <span class="reader-book-title" :title="book?.name">{{ book?.name ?? '阅读器' }}</span>
      <div class="reader-header-actions">
        <button ref="directoryTrigger" aria-haspopup="dialog" aria-controls="reader-directory" :disabled="booting || !toc" @click="openDirectory">
          <svg class="reader-icon" viewBox="0 0 24 24" aria-hidden="true"><path d="M4 6h1m4 0h11M4 12h1m4 0h11M4 18h1m4 0h11" /></svg><span>目录</span>
        </button>
        <button type="button" class="reader-day-night" :aria-label="config.theme === 'night' ? '切换到日间模式' : '切换到夜间模式'" :disabled="config.loading || booting || loading || restoring" @click="toggleDayNight">
          <svg class="reader-icon" viewBox="0 0 24 24" aria-hidden="true">
            <g v-if="config.theme === 'night'"><circle cx="12" cy="12" r="4" /><path d="M12 2v2m0 16v2M2 12h2m16 0h2M5 5l1 1m12 12 1 1M5 19l1-1M18 6l1-1" /></g>
            <path v-else d="M20.6 14.6A9 9 0 0 1 9.4 3.4a9 9 0 1 0 11.2 11.2Z" />
          </svg><span>{{ config.theme === 'night' ? '日间' : '夜间' }}</span>
        </button>
        <button ref="settingsToggle" type="button" class="reader-settings-toggle" :aria-expanded="settingsOpen" aria-controls="reader-settings" :disabled="booting || loading || restoring" @click="toggleSettings()">
          <svg class="reader-icon" viewBox="0 0 24 24" aria-hidden="true"><path d="M3 7h3m5 0h10M3 17h10m5 0h3" /><circle cx="8.5" cy="7" r="2.5" /><circle cx="15.5" cy="17" r="2.5" /></svg><span>设置</span>
        </button>
      </div>
    </header>
    <div class="reader-messages" :class="{ 'without-header': immersive }">
    <div v-if="conflict" class="reader-conflict" role="alert"><p>服务器当前位于第 {{ conflict.chapter_index + 1 }} 章。请选择要保留的位置。</p><button :disabled="reviewing || saving || loading || restoring || draftIdentityAmbiguous || (recovery?.draft && !recoveryDraftAvailable)" @click="keepMine">保留本机位置</button><button :disabled="reviewing || saving || loading || restoring || !remoteChapterAvailable" @click="useRemote">使用另一端位置</button></div>
    <p v-if="recovery && !doubleMissingConflict" class="reader-notice" role="status">
      {{ draftIdentityAmbiguous ? '目录已变化，无法自动确认原草稿对应的章节。' : '原章节不在当前目录中。' }}{{ conflict ? '请从目录选择可读章节前，先处理阅读进度冲突；原草稿未改动。' : draftIdentityAmbiguous ? '可从目录手动重定位章节，或采用服务器当前位置。' : recovery.draft ? '请从目录选择可读章节预览；原草稿不会被覆盖或同步。' : '请从目录选择可读章节；选择前不会改动原进度。' }}
      <button type="button" @click="openDirectory">打开目录</button>
      <button v-if="draftIdentityAmbiguous && !conflict && baseProgress && readableChapterIndices.has(baseProgress.chapter_index)" type="button" :disabled="reviewing || saving || loading || restoring" @click="adoptServerPosition">采用服务器位置</button>
    </p>
    <div v-if="doubleMissingConflict" class="reader-notice">
      <p role="status">两端原章节都不在当前目录。本机草稿和冲突将保留；预览不保存阅读进度。</p>
      <button type="button" :disabled="previewOpen" @click="startPreview">只读预览</button>
      <button type="button" :disabled="recheckBusy" @click="recheckMissingConflict">重新核对</button>
    </div>
    <div v-if="untrustedMissingConflict" class="reader-notice"><button type="button" :disabled="recheckBusy" @click="recheckMissingConflict">重新加载目录并核对</button></div>
    <p v-if="recheckMessage" class="reader-notice" role="status">{{ recheckMessage }}</p>
    <p v-if="uncertain && !conflict" class="reader-notice" role="status">保存结果待确认 <button :disabled="reviewing || saving || loading || restoring" @click="reviewProgress()">{{ reviewing ? '正在核对…' : '核对服务器进度' }}</button></p>
    <p v-if="cacheNotice" class="reader-notice" role="status">{{ cacheNotice }} <button type="button" @click="cacheNotice = ''">知道了</button></p>
    <p v-if="saveError" class="reader-notice" role="status">{{ saveError }}</p>
    <p v-if="config.error" class="reader-notice" role="status">{{ config.error }} <button :disabled="config.loading || config.saving" @click="config.retry">重试设置同步</button></p>
    </div>
    <section v-if="previewOpen && doubleMissingConflict" class="conflict-preview reader-notice" aria-label="只读章节预览">
      <h2>只读章节预览</h2>
      <p>请选择可读章节。这里的阅读位置不会记入本机或服务器。</p>
      <button type="button" @click="closePreview">关闭预览</button>
      <VirtualList :style="{ height: 'min(24vh, 12rem)' }" :items="previewRows" :selected="previewIndex" label="预览可读章节" @select="previewChapter" />
      <p v-if="previewLoading" role="status">正在载入预览…</p>
      <p v-if="previewError" role="alert">{{ previewError }} <button v-if="previewIndex != null" type="button" @click="previewChapter(previewIndex)">重试预览</button></p>
      <h3 v-if="previewContent">{{ previewContent.chapter.display_title ?? previewContent.chapter.title }}</h3>
      <pre v-if="previewContent">{{ previewContent.content }}</pre>
    </section>
    <section ref="viewport" class="reader-viewport" :aria-busy="booting || loading || restoring" aria-label="章节阅读区" tabindex="0" @scroll="scroll" @touchstart.passive="onTouchStart" @touchend.passive="onTouchEnd" @click="onReaderTap">
      <div v-if="loading" class="reader-state" role="status">正在翻开这一页…</div>
      <div v-else-if="error" class="reader-state" role="alert">
        <p>{{ error }}</p>
        <p v-if="unsyncedDraftBeforeReselect">本机未同步草稿：第 {{ unsyncedDraftBeforeReselect.index + 1 }} 章<template v-if="unsyncedDraftBeforeReselect.chapter?.title"> · {{ unsyncedDraftBeforeReselect.chapter.title }}</template>（偏移 {{ unsyncedDraftBeforeReselect.offset }}）</p>
        <div class="reader-error-actions">
          <button type="button" @click="reloadChapter">重新加载</button>
          <button v-if="unsyncedDraftBeforeReselect && canSwitchSource" type="button" class="reader-error-switch" :disabled="saving || discardingDraft" @click="discardUnsyncedDraftAndReselect">放弃本机草稿并继续选源</button>
          <button v-else-if="canSwitchSource" type="button" class="reader-error-switch" :disabled="saving" @click="openSwitcher">换源</button>
        </div>
        <RouterLink to="/bookshelf">返回书架</RouterLink>
      </div>
      <div v-else-if="needsSourceState" class="reader-state" role="status">
        <p>{{ unsyncedDraftBeforeReselect ? '本机存在未同步的离线阅读草稿，需先处理草稿后才能切换书源。' : '当前书籍尚无可用书源，请选择新书源后继续阅读。' }}</p>
        <p v-if="unsyncedDraftBeforeReselect">本机草稿：第 {{ unsyncedDraftBeforeReselect.index + 1 }} 章<template v-if="unsyncedDraftBeforeReselect.chapter?.title"> · {{ unsyncedDraftBeforeReselect.chapter.title }}</template>（偏移 {{ unsyncedDraftBeforeReselect.offset }}）</p>
        <div class="reader-error-actions">
          <button v-if="unsyncedDraftBeforeReselect" type="button" class="reader-error-switch" :disabled="saving || discardingDraft" @click="discardUnsyncedDraftAndReselect">放弃本机草稿并继续选源</button>
          <button type="button" class="reader-error-switch" :disabled="saving || Boolean(unsyncedDraftBeforeReselect)" @click="openSwitcher">选择书源</button>
        </div>
        <RouterLink to="/bookshelf">返回书架</RouterLink>
      </div>
      <article ref="article" v-show="!loading && !error && !needsSourceState && (!recovery || content)" class="reader-article">
        <h1>{{ title }}</h1>
        <div class="reader-kicker">{{ chapterDetails }}</div>
        <div ref="body" class="chapter-body">
          <p v-for="(para, i) in paragraphs" :key="i + ':' + para.start" class="chapter-paragraph" :data-start="para.start">{{ para.text }}</p>
        </div>
        <p v-if="content" class="chapter-end">本章完<template v-if="content.next_chapter_index == null"> · 已是最后一章</template></p>
      </article>
    </section>
    <p v-if="immersive" class="reader-chapter-mark" aria-hidden="true">
      <span class="reader-chapter-mark-title">{{ title }}</span>
      <span v-if="chapterProgressVisible" class="reader-chapter-mark-percent">· {{ scrollPercent }}%</span>
    </p>
    <section
      v-if="settingsOpen && !immersive"
      id="reader-settings"
      ref="settingsSheet"
      class="reader-settings"
      :class="{ dragging: sheetDragging }"
      :style="sheetDragOffset > 0 ? { transform: 'translateY(' + sheetDragOffset + 'px)' } : undefined"
      aria-label="阅读设置"
      @pointerdown="onSheetPointerDown"
      @pointermove="onSheetPointerMove"
      @pointerup="onSheetPointerUp"
      @pointercancel="onSheetPointerCancel"
      @lostpointercapture="onSheetLostPointerCapture"
    >
      <div class="reader-settings-handle" aria-hidden="true"><span /></div>
      <div class="reader-settings-head"><h2>阅读设置</h2><button ref="settingsClose" type="button" @click="toggleSettings(false)">完成</button></div>
      <div ref="settingsScroll" class="reader-settings-scroll"><div class="reader-settings-grid">
        <section class="reader-setting-card reader-quick-card" aria-label="书签与进度"><h3>书签与进度</h3>
        <div v-if="book?.book_type === 'online'" class="reader-setting-group">
          <div class="reader-setting-actions">
            <button v-if="canSwitchSource" type="button" :disabled="loading || saving" @click="openSwitcherFromSettings">换源</button>
            <button v-if="book?.book_type === 'online'" type="button" :disabled="loading || restoring || !content" @click="openOverrideFromSettings">{{ content?.is_overridden ? '单章覆盖中' : '单章换源' }}</button>
          </div>
        </div>
        <div class="reader-setting-group">
          <div class="reader-setting-actions">
            <button v-if="book?.book_type === 'online'" type="button" :disabled="loading || restoring || !content || !!error" @click="reloadChapter">刷新本章</button>
            <button ref="bookmarkTrigger" :disabled="loading || restoring || !book" @click="openBookmarks">书签</button>
            <button :disabled="loading || restoring || saving || reviewing" @click="capture(); flush(true)">保存进度</button>
          </div>
        </div>
        <div v-if="canQuickCache" class="reader-setting-group">
          <span class="reader-setting-label">缓存章节</span>
          <div class="reader-setting-actions">
            <button :disabled="loading || restoring || cachePending(15)" @click="cacheChapters(15)">15 章</button>
            <button :disabled="loading || restoring || cachePending(50)" @click="cacheChapters(50)">50 章</button>
            <button :disabled="loading || restoring || cachePending(100)" @click="cacheChapters(100)">100 章</button>
          </div>
        </div>
        </section>
        <section class="reader-setting-card reader-layout-card" aria-label="排版"><h3>排版</h3>
        <div class="reader-setting-group">
          <span class="reader-setting-label">字号 {{ config.fontSize }}px</span>
          <div class="reader-setting-actions">
            <button aria-label="缩小字号" :disabled="config.loading || loading || restoring || config.fontSize <= 14" @click="changeAppearance(() => config.changeFont(-1))">A−</button>
            <button aria-label="放大字号" :disabled="config.loading || loading || restoring || config.fontSize >= 32" @click="changeAppearance(() => config.changeFont(1))">A＋</button>
          </div>
        </div>
        <div class="reader-setting-group">
          <span class="reader-setting-label">行距 {{ lineHeight.toFixed(1) }}</span>
          <div class="reader-setting-actions">
            <button :disabled="loading || restoring || lineHeight <= 1.4" @click="changeLineHeight(-0.1)">行距−</button>
            <button :disabled="loading || restoring || lineHeight >= 2.4" @click="changeLineHeight(0.1)">行距＋</button>
          </div>
        </div>
        <div class="reader-setting-group">
          <span class="reader-setting-label">栏宽</span>
          <div class="reader-setting-actions reader-segments" aria-label="正文栏宽">
            <button v-for="(preset, key) in readerWidths" :key="key" type="button" :aria-pressed="readerWidth === key" :class="{ active: readerWidth === key }" :disabled="config.loading || loading || restoring" @click="changeWidth(key)">{{ preset.label }}</button>
          </div>
        </div>
        <div class="reader-setting-group">
          <span class="reader-setting-label">段间距</span>
          <div class="reader-setting-actions reader-segments" aria-label="段间距">
            <button v-for="(preset, key) in paragraphGaps" :key="key" type="button" :aria-label="'段间距 ' + preset.label" :aria-pressed="paragraphGap === key" :class="{ active: paragraphGap === key }" :disabled="config.loading || loading || restoring" @click="changeParagraphGap(key)">{{ preset.label }}</button>
          </div>
        </div>
        <div class="reader-setting-group">
          <span class="reader-setting-label">首行缩进</span>
          <div class="reader-setting-actions">
            <button type="button" aria-label="首行缩进" :aria-pressed="paragraphIndent" :class="{ active: paragraphIndent }" :disabled="config.loading || loading || restoring" @click="changeParagraphIndent(!paragraphIndent)">{{ paragraphIndent ? '开启' : '关闭' }}</button>
          </div>
        </div>
        <div class="reader-setting-group">
          <span class="reader-setting-label">点击翻屏</span>
          <div class="reader-setting-actions reader-segments" aria-label="点击翻屏">
            <button v-for="(label, key) in tapZones" :key="key" type="button" :aria-label="'点击翻屏 ' + label" :aria-pressed="tapZone === key" :class="{ active: tapZone === key }" @click="changeTapZone(key)">{{ label }}</button>
          </div>
        </div>
        </section>
        <section class="reader-setting-card" aria-label="主题与字体"><h3>主题与字体</h3>
        <div class="reader-setting-group">
          <span class="reader-setting-label">主题</span>
          <div class="reader-setting-actions">
            <select :value="config.theme" :disabled="config.loading || loading || restoring" aria-label="阅读主题" @change="changeAppearance(() => config.setTheme(($event.target as HTMLSelectElement).value))"><option value="day">日间</option><option value="night">夜间</option><option value="paper">羊皮纸</option><option value="green">护眼</option><option value="scroll">书卷</option></select>
          </div>
        </div>
        <ReaderFontPicker :appearance="fontAppearance" :disabled="config.loading || loading || restoring" />
        </section>
      </div></div>
    </section>
    <footer ref="readerFooter" v-show="!immersive || atChapterBottom" class="reader-footer">
      <div v-if="chapterProgressVisible" class="reader-chapter-track" role="progressbar" aria-label="本章阅读进度" aria-valuemin="0" aria-valuemax="100" :aria-valuenow="scrollPercent"><span :style="{ transform: 'scaleX(' + (scrollPercent / 100) + ')' }" /></div>
      <div class="reader-nav">
        <button class="reader-nav-button" :disabled="booting || loading || restoring || Boolean(conflict) || !content || content.prev_chapter_index == null" @click="changeChapter(content!.prev_chapter_index!)">
          <svg class="reader-icon" viewBox="0 0 24 24" aria-hidden="true"><path d="M14 6l-6 6 6 6" /></svg><span>上一章</span>
        </button>
        <span v-if="chapterProgressVisible" class="reader-progress">阅读进度 {{ scrollPercent }}%</span><span v-else class="reader-progress">阅读进度暂不可用</span>
        <button class="reader-nav-button" :disabled="booting || loading || restoring || Boolean(conflict) || !content || content.next_chapter_index == null" @click="changeChapter(content!.next_chapter_index!)">
          <span>下一章</span><svg class="reader-icon" viewBox="0 0 24 24" aria-hidden="true"><path d="M10 6l6 6-6 6" /></svg>
        </button>
      </div>
      <span class="reader-status" role="status">{{ status }}</span>
    </footer>
    <SourceSwitcher ref="switcher" :book-id="bookId" :active-source="book?.active_source_id" :active-book-url="book?.active_book_url" :book-name="book?.name" :book-author="book?.author" :active-latest-chapter="book?.latest_chapter_title" :active-total-chapters="book?.total_chapters" @switched="switched" />
    <BookmarksPanel ref="bookmarks" :book-id="bookId" :total="book?.total_chapters ?? 0" :readable-indices="readableChapterIndices" :directory-complete="directoryComplete" @navigate="visitBookmark" />
    <ChapterOverrideDialog ref="overrideDialog" :book-id="bookId" :chapter-index="index" :chapter-title="title" :is-overridden="Boolean(content?.is_overridden)" :stale="staleOverride" :override-revision="content?.chapter.override_revision ?? chapterForProgress(index)?.override_revision" :active-source-id="book?.active_source_id ?? toc?.source_id" :active-chapter-url="chapterForProgress(index)?.url" @updated="overrideUpdated" />
    <dialog id="reader-directory" ref="drawer" class="toc-dialog" aria-labelledby="toc-title" @close="onDirectoryClose">
      <div class="toc-heading"><h2 id="toc-title">章节目录</h2><button type="button" autofocus @click="drawer?.close()">关闭</button></div>
      <div class="toc-search-row">
        <input v-model="directoryQuery" class="toc-search" type="search" aria-label="搜索章节" @keydown.enter="jumpOnlyMatch" placeholder="按章节名称搜索">
        <button v-if="directoryQuery" type="button" class="toc-clear" @click="clearDirectoryQuery">清空</button>
      </div>
      <div class="toc-summary">
        <p class="toc-count" role="status">{{ directoryUnavailable ? `目录暂不可用，已知共 ${toc?.total} 章` : directoryQuery.trim() ? `匹配 ${matchedChapterCount} / ${readableChapterCount} 章` : `共 ${readableChapterCount} 章` }}{{ offline ? '（离线模式：仅搜索当前已加载目录）' : '' }}</p>
        <p v-if="currentDirectoryPosition && readableChapterCount" class="toc-count" role="status">当前{{ directoryComplete ? '' : '已加载目录' }}第 {{ currentDirectoryPosition.number }} / {{ readableChapterCount }} 章（{{ currentDirectoryPosition.percent }}%）</p>
      </div>
      <p v-if="conflict" role="status">请先处理阅读进度冲突，再切换章节。</p>
      <div class="toc-actions">
        <button type="button" @click="directoryNewestFirst = !directoryNewestFirst">{{ directoryNewestFirst ? '倒序' : '正序' }}</button>
        <button type="button" @click="locateCurrentChapter">定位当前</button>
      </div>
      <VirtualList v-if="entries.length" ref="directory" :items="entries" :selected="index" label="章节目录列表" @select="changeChapter" />
      <p v-else role="status">{{ directoryUnavailable ? '当前正文仍可阅读，联网后可重新打开书籍查看目录。' : '没有匹配的章节' }}</p>
    </dialog>
  </main>
</template>
<style scoped>
.reader {
  --reader-bg: rgb(246, 241, 231);
  --reader-ink: #423c30;
  --reader-muted: #6e624d;
  background: var(--reader-bg);
  color: var(--reader-ink);
  --reader-line: color-mix(in srgb, var(--reader-ink) 16%, transparent);
  --reader-subtle: color-mix(in srgb, var(--reader-ink) 6%, var(--reader-bg));
  --reader-active: color-mix(in srgb, var(--reader-ink) 13%, var(--reader-bg));
  color-scheme: light;
  height: 100dvh;
  display: flex;
  flex-direction: column;
  overflow: hidden;
  overscroll-behavior-y: contain;
}
.reader[data-theme=day] {
  --reader-bg: #fbfbf7;
  --reader-ink: #303930;
  --reader-muted: #566757;
}
.reader[data-theme=night] {
  --reader-bg: #1d2422;
  --reader-ink: #c6cfc7;
  --reader-muted: #a2b0a8;
  color-scheme: dark;
}
.reader[data-theme=green] {
  --reader-bg: #dce8d8;
  --reader-ink: #334831;
  --reader-muted: #4d684a;
}
.reader[data-theme=paper] {
  --reader-bg: rgb(246, 241, 231);
  --reader-ink: #423c30;
  --reader-muted: #6e624d;
}
.reader[data-theme=scroll] {
  --reader-bg: #EAE4DA;
  --reader-ink: #313131;
  --reader-muted: #60594F;
}

.reader button, .reader select {
  background: transparent;
  color: inherit;
  border: 1px solid var(--reader-line);
  border-radius: var(--radius-control, 10px);
  padding: 7px 12px;
  cursor: pointer;
  font-size: 14px;
}
.reader button:disabled {
  opacity: .35;
  cursor: default;
}
.reader :is(button, a, select):focus-visible {
  outline: 2px solid var(--reader-ink);
  outline-offset: 3px;
}

/* Shared fixed reader chrome. The settings drawer sits above it. */
.reader-header, .reader-footer, .reader-settings, .reader-messages {
  position: fixed;
  inset-inline: 0;
  background: var(--reader-bg);
  z-index: 20;
}
.reader-header {
  top: 0;
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 16px;
  min-height: 64px;
  padding-block: max(9px, env(safe-area-inset-top)) 9px;
  padding-inline: max(16px, (100% - 1080px) / 2, env(safe-area-inset-left)) max(16px, (100% - 1080px) / 2, env(safe-area-inset-right));
  border-bottom: 1px solid var(--reader-line);
  font-size: 14px;
}
.reader-icon {
  width: 18px;
  height: 18px;
  flex: none;
  fill: none;
  stroke: currentColor;
  stroke-width: 1.8;
  stroke-linecap: round;
  stroke-linejoin: round;
}
.reader-header button, .reader-header a, .reader .reader-nav-button {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: none;
  min-width: 44px;
  min-height: 44px;
  gap: 6px;
  white-space: nowrap;
  border: 0;
}
.reader-header a { gap: 2px; }
.reader-header-actions { display: flex; gap: 4px; }
.reader-header-actions button { padding-inline: 10px; }
.reader-book-title {
  flex: 1;
  min-width: 0;
  padding-left: 16px;
  border-left: 1px solid var(--reader-line);
  color: var(--reader-muted);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.reader-header-actions button[aria-expanded=true] { background: var(--reader-active); }
@media (hover: hover) {
  .reader-header button:enabled:hover, .reader .reader-nav-button:enabled:hover,
  .toc-dialog button:enabled:hover { background: var(--reader-active); }
  .reader-header a:hover { text-decoration: underline; text-underline-offset: 4px; }
}
.reader-messages {
  top: calc(64px + env(safe-area-inset-top));
}
.reader-messages.without-header {
  top: env(safe-area-inset-top);
}

.reader-viewport {
  box-sizing: border-box;
  flex: none;
  min-height: 0;
  height: 100dvh;
  overflow-y: auto;
  overscroll-behavior: contain;
  -webkit-overflow-scrolling: touch;
  touch-action: pan-y;
  scroll-behavior: auto;
  padding-bottom: var(--reader-footer-height, calc(84px + env(safe-area-inset-bottom)));
}
.reader-article {
  width: min(100%, var(--reader-max-width, 800px));
  padding-top: calc(104px + env(safe-area-inset-top));
  padding-inline: max(22px, env(safe-area-inset-left)) max(22px, env(safe-area-inset-right));
  padding-bottom: 0;
  margin: auto;
}
.reader h1 {
  font-family: var(--reader-family, system-ui);
  font-size: 30px;
  font-weight: 600;
  line-height: 1.4;
  overflow-wrap: anywhere;
  text-wrap: balance;
  margin: 0;
}
.reader-kicker {
  color: var(--reader-muted);
  font-size: 13px;
  line-height: 1.6;
  margin: 10px 0 30px;
  font-variant-numeric: tabular-nums;
}
.chapter-body {
  font-family: var(--reader-family, system-ui);
  font-size: var(--reader-size);
  line-height: var(--reader-line-height, 1.7);
  overflow-wrap: anywhere;
  word-break: normal;
  margin: 0;
  line-break: strict;
}
.chapter-paragraph {
  text-indent: var(--reader-text-indent, 2em);
  margin: 0 0 var(--reader-para-gap, 0.9em);
}
.chapter-paragraph:last-child {
  margin-bottom: 0;
}
.chapter-end {
  text-align: center;
  font-size: 12px;
  color: var(--reader-muted);
  padding: 32px 12px;
}
.reader-state {
  text-align: center;
  padding: 90px 24px;
}
.reader-state a {
  display: block;
  margin: 20px;
}
.reader-error-actions {
  display: flex;
  flex-wrap: wrap;
  justify-content: center;
  gap: 8px;
}
.reader .reader-error-switch {
  border-color: currentColor;
  font-weight: 600;
}
.reader-notice, .reader-conflict {
  padding: 12px 24px;
  margin: 0;
  font-size: 12px;
  background: #b9842720;
}
.reader-conflict p {
  margin: 0 0 8px;
}
.reader-conflict button {
  margin-right: 12px;
}
.conflict-preview {
  max-height: 64vh;
  overflow: auto;
}
.conflict-preview pre {
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  font: inherit;
}

.reader-footer {
  bottom: 0;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 8px;
  padding: 0 max(14px, env(safe-area-inset-right)) calc(8px + env(safe-area-inset-bottom)) max(14px, env(safe-area-inset-left));
  border-top: 1px solid var(--reader-line);
}
.reader-chapter-track {
  width: min(100%, var(--reader-max-width, 800px));
  height: 3px;
  border-radius: 999px;
  background: var(--reader-line);
  overflow: hidden;
}
.reader-chapter-track > span {
  display: block;
  width: 100%;
  height: 100%;
  transform-origin: left center;
  background: var(--reader-muted);
}
@media (prefers-reduced-motion: no-preference) {
  .reader-chapter-track > span { transition: transform var(--dur-press, 120ms) var(--ease-out-ui, cubic-bezier(0.23, 1, 0.32, 1)); }
  .reader button {
    transition: transform var(--dur-press, 120ms) var(--ease-out-ui, cubic-bezier(0.23, 1, 0.32, 1)), background-color var(--dur-ui, 160ms) var(--ease-out-ui, cubic-bezier(0.23, 1, 0.32, 1)), border-color var(--dur-ui, 160ms) var(--ease-out-ui, cubic-bezier(0.23, 1, 0.32, 1));
  }
  .reader button:active:not(:disabled) { transform: scale(0.97); }
  .reader-header, .reader-footer {
    transition: transform var(--dur-ui, 160ms) var(--ease-out-ui, cubic-bezier(0.23, 1, 0.32, 1)), opacity var(--dur-ui, 160ms) var(--ease-out-ui, cubic-bezier(0.23, 1, 0.32, 1)), display var(--dur-ui, 160ms) allow-discrete;
  }
  .reader-header[style*="display: none"] { transform: translateY(-100%); opacity: 0; }
  .reader-footer[style*="display: none"] { transform: translateY(100%); opacity: 0; }
  .reader-settings {
    transition: transform var(--dur-sheet, 220ms) var(--ease-out-ui, cubic-bezier(0.23, 1, 0.32, 1)), opacity var(--dur-ui, 160ms) var(--ease-out-ui, cubic-bezier(0.23, 1, 0.32, 1));
  }
  @starting-style {
    .reader-header { transform: translateY(-100%); opacity: 0; }
    .reader-footer { transform: translateY(100%); opacity: 0; }
    .reader-settings { transform: translateY(16px); opacity: 0; }
  }
}
.reader-nav {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  width: min(100%, var(--reader-max-width, 800px));
}
.reader .reader-nav-button {
  background: var(--reader-subtle);
  padding-inline: 14px;
}
.reader-progress {
  color: var(--reader-muted);
  font-size: 13px;
  font-variant-numeric: tabular-nums;
  text-align: center;
}
.reader-status {
  color: var(--reader-muted);
  position: absolute;
  width: 1px;
  height: 1px;
  overflow: hidden;
  clip: rect(0 0 0 0);
  white-space: nowrap;
}
.reader-chapter-mark {
  position: fixed;
  top: max(10px, env(safe-area-inset-top));
  left: max(14px, env(safe-area-inset-left));
  z-index: 15;
  display: inline-flex;
  align-items: baseline;
  gap: 4px;
  max-width: calc(100vw - max(14px, env(safe-area-inset-left)) - max(14px, env(safe-area-inset-right)));
  margin: 0;
  padding: 2px 0;
  font-size: 12px;
  letter-spacing: 1px;
  color: var(--reader-ink);
  opacity: .38;
  pointer-events: none;
}
.reader-chapter-mark-title {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.reader-chapter-mark-percent {
  flex: 0 0 auto;
  white-space: nowrap;
  font-variant-numeric: tabular-nums;
}

.reader-settings {
  bottom: var(--reader-footer-height, calc(90px + env(safe-area-inset-bottom)));
  z-index: 21;
  width: min(100%, 830px);
  box-sizing: border-box;
  margin-inline: auto;
  display: flex;
  flex-direction: column;
  max-block-size: min(60dvh, calc(100dvh - var(--reader-footer-height, 90px) - max(12px, env(safe-area-inset-top))));
  overflow: hidden;
  border: 1px solid var(--reader-line);
  border-radius: 16px 16px 0 0;
  box-shadow: 0 -8px 24px #121c1914;
  font-size: 13px;
}
.reader-settings.dragging {
  transition: none !important;
  user-select: none;
}
.reader-settings-handle {
  display: flex;
  flex: none;
  justify-content: center;
  padding: 10px 0 4px;
  touch-action: none;
  cursor: grab;
}
.reader-settings-handle > span {
  width: 36px;
  height: 4px;
  border-radius: 999px;
  background: color-mix(in srgb, var(--reader-ink) 26%, transparent);
}
.reader-settings-head {
  display: flex;
  flex: none;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 4px max(14px, env(safe-area-inset-right)) 6px max(14px, env(safe-area-inset-left));
  border-bottom: 1px solid var(--reader-line);
  touch-action: none;
}
.reader-settings-head h2 {
  margin: 0;
  font-size: 14px;
  font-weight: 650;
}
.reader-settings-scroll {
  min-height: 0;
  overflow: auto;
  overscroll-behavior-y: contain;
  padding: 8px max(12px, env(safe-area-inset-right)) 10px max(12px, env(safe-area-inset-left));
}
.reader-settings-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 300px), 1fr));
  gap: 8px;
  align-items: start;
}
.reader-setting-card {
  min-width: 0;
  display: grid;
  gap: 6px;
  border-radius: 10px;
  background: color-mix(in srgb, var(--reader-ink) 5%, var(--reader-bg));
  padding: 9px 10px;
}
.reader-setting-card h3 { font-size: 12.5px; margin: 0; }
.reader-setting-group {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
}
.reader-setting-label {
  color: var(--reader-ink);
  font-size: 12px;
  white-space: nowrap;
  font-variant-numeric: tabular-nums;
}
.reader-setting-actions { display: inline-flex; flex-wrap: wrap; gap: 6px; }
.reader-quick-card { grid-column: 1 / -1; }
.reader-quick-card .reader-setting-actions {
  display: grid;
  grid-auto-flow: column;
  grid-auto-columns: minmax(0, 1fr);
  width: 100%;
}
.reader-quick-card .reader-setting-label + .reader-setting-actions {
  width: auto;
  gap: 3px;
  padding: 2px;
  border-radius: var(--radius-control, 10px);
  background: color-mix(in srgb, var(--reader-ink) 8%, var(--reader-bg));
}
.reader-settings :deep(button), .reader-settings :deep(select) {
  min-height: 34px;
  min-width: 0;
  padding: 4px 8px;
  border-radius: 8px;
  border: 1px solid var(--reader-line);
  font-size: 12.5px;
  color: var(--reader-ink);
  background: color-mix(in srgb, var(--reader-ink) 4%, var(--reader-bg));
}
.reader-settings :deep(select) { min-height: 36px; font-size: 16px; }
.reader-settings-head button { min-height: 30px; padding: 4px 12px; border-radius: var(--radius-control, 10px); }
.reader-quick-card .reader-setting-label + .reader-setting-actions button { min-height: 30px; border-radius: var(--radius-control, 10px); }
.reader-setting-actions button.active {
  border-color: var(--reader-ink);
  color: var(--reader-ink);
  font-weight: 600;
}
.reader-segments {
  flex-wrap: nowrap;
  gap: 2px;
  padding: 2px;
  border-radius: 10px;
  background: color-mix(in srgb, var(--reader-ink) 9%, var(--reader-bg));
}
.reader-segments button { border-color: transparent; background: transparent; min-height: 32px; white-space: nowrap; }
.reader-segments button.active { background: var(--reader-bg); border-color: var(--reader-ink); font-weight: 600; box-shadow: 0 1px 3px #0002; }
@media (hover: hover) {
  .reader-setting-card :deep(button:enabled:not(.active):hover) { background: var(--reader-active); }
}
.toc-dialog {
  width: min(520px, 95vw);
  max-height: calc(100dvh - 32px);
  overflow: auto;
  border: 1px solid var(--reader-line);
  border-radius: 16px;
  color: var(--reader-ink);
  background: var(--reader-bg);
  padding: 18px;
}
.toc-dialog::backdrop {
  background: #10282077;
}
@media (prefers-reduced-motion: no-preference) {
  .toc-dialog {
    opacity: 0;
    transform: scale(0.96) translateY(6px);
    transition: opacity 180ms var(--ease-out-ui, cubic-bezier(0.23, 1, 0.32, 1)), transform 180ms var(--ease-out-ui, cubic-bezier(0.23, 1, 0.32, 1)), overlay 180ms allow-discrete, display 180ms allow-discrete;
  }
  .toc-dialog[open] { opacity: 1; transform: none; }
  .toc-dialog::backdrop {
    opacity: 0;
    transition: opacity 180ms var(--ease-out-ui, cubic-bezier(0.23, 1, 0.32, 1)), overlay 180ms allow-discrete, display 180ms allow-discrete;
  }
  .toc-dialog[open]::backdrop { opacity: 1; }
  @starting-style {
    .toc-dialog[open] { opacity: 0; transform: scale(0.96) translateY(6px); }
    .toc-dialog[open]::backdrop { opacity: 0; }
  }
}
.toc-heading {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-bottom: 12px;
}
.toc-heading h2 {
  font-size: 18px;
  font-weight: 600;
  margin: 0;
}
.toc-search-row {
  display: flex;
  align-items: center;
  gap: 8px;
}
.toc-search {
  flex: 1 1 auto;
  min-width: 0;
  width: 100%;
  padding: 8px 14px;
  border: 1px solid #8886;
  border-radius: var(--radius-control, 10px);
  font-size: 16px;
  background: var(--reader-bg);
  color: var(--reader-ink);
}
.toc-search::placeholder { color: var(--reader-muted); }
.toc-search:focus-visible { outline: 2px solid var(--reader-ink); outline-offset: 1px; }
.toc-clear {
  flex-shrink: 0;
  white-space: nowrap;
}
.toc-summary {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  gap: 4px 10px;
  margin: 12px 0;
}
.toc-count {
  margin: 0;
  font-variant-numeric: tabular-nums;
  font-size: 13px;
  color: var(--reader-muted);
}
.toc-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  margin: 8px 0 12px;
}
.toc-actions button:last-child { margin-left: auto; }
.toc-dialog :deep(.virtual-list button) { font-size: 15px; }
.toc-dialog :deep(.virtual-list button[aria-current]) {
  background: var(--reader-active);
  border-radius: 8px;
  border-color: transparent;
  font-weight: 600;
}
.toc-dialog :deep(.virtual-list button[aria-current]::before) {
  content: "";
  display: inline-block;
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: currentColor;
  margin-right: 8px;
  vertical-align: middle;
}
@media (min-width: 651px) {
  .reader-article {
    padding-inline: max(42px, env(safe-area-inset-left)) max(42px, env(safe-area-inset-right));
  }
}
@media (max-width: 650px), (pointer: coarse) {
  .reader :is(button, select):not(.reader-settings *) { min-height: 44px; }
  .reader-settings :deep(button),
  .reader-settings :deep(select),
  .reader-settings-head button,
  .reader-quick-card .reader-setting-label + .reader-setting-actions button,
  .reader-segments button {
    min-width: 44px;
    min-height: 44px;
  }
}
@media (max-width: 650px) {
  .reader-settings { max-block-size: min(44dvh, calc(100dvh - var(--reader-footer-height, 84px) - 72px - env(safe-area-inset-top))); }
  .reader select, .reader input { font-size: 16px; }
  .reader-header { gap: 10px; padding-inline: max(12px, env(safe-area-inset-left)) max(12px, env(safe-area-inset-right)); }
  .reader-book-title { padding-left: 10px; font-size: 13px; }
  .reader-header-actions button { padding-inline: 6px; }
  .reader-header-actions .reader-icon { display: none; }
  .reader-article { padding-top: calc(88px + env(safe-area-inset-top)); }
  .reader h1 { font-size: 25px; }
  .reader-kicker { margin: 6px 0 22px; }
  .reader .reader-nav-button { padding-inline: 8px; gap: 2px; }
  .toc-dialog { padding: 14px; }
}
@media (max-width: 360px) {
  .reader-header { gap: 6px; }
  .reader-header-actions { gap: 0; }
  .reader-book-title { padding-left: 6px; }
  .reader-settings-scroll { padding-inline: max(10px, env(safe-area-inset-left)) max(10px, env(safe-area-inset-right)); }
  .reader-settings :deep(button) { padding-inline: 6px; font-size: 12px; }
  .reader .reader-nav-button { padding-inline: 6px; }
}
@media (max-height: 450px) and (orientation: landscape) {
  .reader-settings {
    max-block-size: min(70dvh, calc(100dvh - var(--reader-footer-height, 90px) - max(8px, env(safe-area-inset-top))));
  }
}
</style>
