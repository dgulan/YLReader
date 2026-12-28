<script setup lang="ts">
import { searchCompletionMessage, searchErrorMessage, searchFailureSummary } from './searchFeedback'
import 'element-plus/dist/index.css'
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { ElButton, ElInput, ElAlert, ElEmpty, ElPagination, ElTabs, ElTabPane, ElSkeleton, ElMessageBox, ElDialog } from 'element-plus'
import { api } from '@/api/reader'
import { errorText, getSession, getSessionGeneration, sessionEvents, type Model } from '@/api/client'
import BookCover from './BookCover.vue'
import BookEditorView from './BookEditorView.vue'
import { invalidateBookCover } from './coverCache'
import { bookKey, clearBookCache, db, type CachedJob } from '@/db/chapters'
import { isCacheJobId } from '@/views/admin/cacheTask'
import { bookGroupIdentity, uniqueSourceCount, filterMultiSource, groupSearchResults, normalizedBookTitle, pickPreferredVariant, searchBookIdentity, sortSearchResults, type SearchResultSort } from './searchResults'
import { createSearchHistory } from './searchHistory'
import { buildSearchScopeOptions, resolveSearchScope, SEARCH_SOURCE_LIMIT } from './searchScope'
import { createShelfOrganization, orderShelf, observeChapters, acknowledgeBook, chapterDelta, shelfUpdateTargets, checkShelfUpdates, type ShelfSort, type ShelfOrganization, type ShelfUpdateProgress } from './shelfOrganization'
import { detectTabSwipe, type TouchPoint } from '@/views/reader/touchNavigation'
const router = useRouter(), books = ref<Model<'BookPage'>>(), search = ref<Model<'SearchResponse'>>()
const page = ref(1), query = ref(''), keyword = ref(''), tab = ref('shelf'), busy = ref(false), searching = ref(false), importing = ref(false), adding = ref(''), error = ref(''), notice = ref('')
const noticeFloating = ref(false)
let noticeTimer: ReturnType<typeof setTimeout> | undefined, noticeToken = 0
function clearNoticeTimer() {
  if (noticeTimer !== undefined) clearTimeout(noticeTimer)
  noticeTimer = undefined
}
function dismissNotice() {
  clearNoticeTimer()
  ++noticeToken
  notice.value = ''
  noticeFloating.value = false
}
function showNotice(text: string, floating: boolean) {
  clearNoticeTimer()
  const token = ++noticeToken
  notice.value = text
  noticeFloating.value = floating
  if (floating) noticeTimer = setTimeout(() => {
    if (!disposed && token === noticeToken && notice.value === text) dismissNotice()
  }, 3000)
}
const importProgress = ref(''), importedBook = ref<Model<'Book'>>(), importNotice = ref(''), draggingFiles = ref(false)
let importSerial = 0, dragDepth = 0
function resetImport() {
  ++importSerial; importing.value = false; importProgress.value = ''; importedBook.value = undefined; importNotice.value = ''
  dragDepth = 0; draggingFiles.value = false
}
const searchState = ref<'idle' | 'running' | 'stopped' | 'done' | 'failed'>('idle')
const resultSource = ref(''), resultSort = ref<SearchResultSort>('relevance'), onlyMulti = ref(false)
const activeSearchKeyword = ref('')
const searchScope = ref('all'), activeSearchScopeLabel = ref('')
const scopeSources = ref<Model<'Source'>[]>([]), scopeTotal = ref(0)
const scopeState = ref<'idle' | 'loading' | 'ready' | 'error'>('idle'), scopeNotice = ref('')
const scopeOptions = computed(() => buildSearchScopeOptions(scopeSources.value))
const selectedScopeLabel = computed(() => {
  const scope = resolveSearchScope(scopeSources.value, searchScope.value)
  return scope.sourceIds ? scope.label + '（' + scope.count + ' 个书源' + (scope.truncated ? '，最多前 200 个' : '') + '）' : scope.label
})
let scopeController: AbortController | undefined, scopeSerial = 0
function cancelScopeLoad() {
  ++scopeSerial; scopeController?.abort(); scopeController = undefined
  if (scopeState.value === 'loading') scopeState.value = 'idle'
}
function resetScope() {
  cancelScopeLoad(); scopeSources.value = []; scopeTotal.value = 0
  scopeState.value = 'idle'; searchScope.value = 'all'; activeSearchScopeLabel.value = ''; scopeNotice.value = ''
}
function selectAllSources() { searchScope.value = 'all'; scopeNotice.value = '' }
async function loadScopeSources() {
  const owner = getSession()?.user.id, session = getSessionGeneration()
  if (!owner || disposed || pageHidden || searching.value || scopeState.value === 'loading') return
  cancelScopeLoad()
  const serial = ++scopeSerial, controller = new AbortController()
  scopeController = controller; scopeState.value = 'loading'; scopeNotice.value = ''
  const current = () => !disposed && !pageHidden && scopeController === controller && serial === scopeSerial &&
    !controller.signal.aborted && getSession()?.user.id === owner && getSessionGeneration() === session
  try {
    const first = await api.sources(1, '', { enabled: true, signal: controller.signal })
    if (!current()) return
    const items = [...first.items]
    if (first.total > items.length && items.length > 0 && items.length < SEARCH_SOURCE_LIMIT) {
      const second = await api.sources(2, '', { enabled: true, signal: controller.signal })
      if (!current()) return
      items.push(...second.items)
    }
    const unique = new Map<string, Model<'Source'>>()
    for (const source of items) if (!unique.has(source.id) && unique.size < SEARCH_SOURCE_LIMIT) unique.set(source.id, source)
    scopeSources.value = [...unique.values()]; scopeTotal.value = first.total; scopeState.value = 'ready'
    if (searchScope.value !== 'all' && (resolveSearchScope(scopeSources.value, searchScope.value).empty ||
        (searchScope.value === 'healthy' && !scopeOptions.value.failingCount))) {
      searchScope.value = 'all'; scopeNotice.value = '原搜索范围已失效，已切回全部启用书源，请重新选择。'
    }
  } catch {
    if (!current()) return
    scopeSources.value = []; scopeTotal.value = 0; scopeState.value = 'error'; searchScope.value = 'all'
  } finally {
    if (scopeController === controller) scopeController = undefined
  }
}
watch(tab, next => { if (next === 'search' && scopeState.value === 'idle') void loadScopeSources() })
const history = createSearchHistory(), historyOwner = ref(getSession()?.user.id)
const searchHistory = ref(history.read(historyOwner.value))
function syncHistoryOwner() {
  const owner = getSession()?.user.id
  if (historyOwner.value !== owner) {
    historyOwner.value = owner
    searchHistory.value = history.read(owner)
  }
}
function clearHistory() {
  const owner = getSession()?.user.id
  if (owner && owner === historyOwner.value) searchHistory.value = history.clear(owner)
}
function repeatSearch(term: string) {
  if (searching.value || !historyOwner.value || getSession()?.user.id !== historyOwner.value) return
  keyword.value = term
  void findBooks()
}
const addedBook = ref<Model<'Book'>>(), addNotice = ref('')
let addNoticeSerial = 0, addToken=0
function resetAddedBook() {
  ++addNoticeSerial; addedBook.value = undefined; addNotice.value = ''
}
watch(notice, value => {
  if (addedBook.value && value !== addNotice.value) resetAddedBook()
  if (importedBook.value && value !== importNotice.value) {
    importedBook.value = undefined; importNotice.value = ''
  }
}, { flush: 'sync' })
const searched = ref<number>()
const searchProblem = ref('')
const failureSummary = computed(() => searchFailureSummary(search.value?.failures ?? []))
const addedUrls = ref<Record<string, string>>({})
const partialGroups = ref<Model<'SearchGroup'>[]>([])
const selectedVariants = ref<Record<string, string>>({})
const allResults = computed(() => {
  const arrivals = groupSearchResults(partialGroups.value)
  if (!search.value) return arrivals
  // The final result remains authoritative; keep the order already seen on the stream.
  const positions = new Map(arrivals.map((result, index) => [result.key, index]))
  return groupSearchResults(search.value.groups).sort((a, b) =>
    (positions.get(a.key) ?? arrivals.length) - (positions.get(b.key) ?? arrivals.length))
})
const resultSources = computed(() => [...new Map(allResults.value.flatMap(result => result.variants.map(v => [v.book.source_id, v.source] as const)))])
const hasMultiResults = computed(() => allResults.value.some(result => uniqueSourceCount(result) > 1))
const results = computed(() => sortSearchResults(filterMultiSource(allResults.value, onlyMulti.value), activeSearchKeyword.value, resultSort.value).flatMap(result => {
  const variants = resultSource.value ? result.variants.filter(v => v.book.source_id === resultSource.value) : result.variants
  if (!variants.length) return []
  return [{
  ...result,
  variants,
  current: variants.find(variant => variant.key === selectedVariants.value[result.key]) ?? pickPreferredVariant(variants)!,
  }]
}))
const removing = ref(false)
let removeSerial = 0
function resetRemoval() { ++removeSerial; removing.value = false }
const bookGrid = ref<HTMLElement>(), editingBook = ref<Model<'Book'>>()
const editor = ref<InstanceType<typeof BookEditorView>>(), editorOpen = ref(false)
function readingChapter(book: Model<'Book'>) {
  return book.progress ? Math.min(book.progress.chapter_index + 1, book.total_chapters || Infinity) : 0
}
function readChapters(book: Model<'Book'>) {
  if (!book.progress) return 0
  const { chapter_index, chapter_ratio } = book.progress
  // A count cannot rank a sparse or stale index; don't represent it as a finished book.
  if (chapter_index >= book.total_chapters) return undefined
  const fraction = Number.isFinite(chapter_ratio) ? Math.max(0, Math.min(1, chapter_ratio)) : 0
  return Math.max(0, Math.min(book.total_chapters, chapter_index + fraction))
}
async function remove(book: Model<'Book'>) {
  if (removing.value || disposed || pageHidden) return
  const owner = getSession()?.user.id, session = getSessionGeneration()
  if (!owner || owner !== listOwner) return
  const serial = ++removeSerial
  const current = () => !disposed && !pageHidden && serial === removeSerial &&
    getSession()?.user.id === owner && getSessionGeneration() === session
  removing.value = true
  error.value = ''; dismissNotice()
  try {
    try {
      await ElMessageBox.confirm('将从书架移除《' + book.name + '》及其阅读记录。', '删除书籍', { type: 'warning', confirmButtonText: '确认删除', cancelButtonText: '取消' })
    } catch { return }
    if (!current()) return
    await api.deleteBook(book.id)
    if (getSession()?.user.id!==owner) return
    invalidateBookCover(owner, book.id)
    // Retire pre-deletion GETs as soon as the server confirms, before local cleanup.
    if (current()) forgetBook(book.id)
    let cacheFailed = false
    try { await clearBookCache(owner, book.id, { deletedBook: true }) }
    catch { cacheFailed = true }
    if (!current()) return
    // load() performs authoritative last-page fallback even after the filter changed.
    showNotice(cacheFailed ? '书籍已删除，本机缓存清理失败' : '书籍已删除', !cacheFailed)
    if (recoveryOpen.value) void loadRecovery()
    await load()
  } catch (e) { if (current()) error.value = errorText(e) }
  finally { if (current()) removing.value = false }
}
function dismissCardMenu(event: MouseEvent) {
  const menu = bookGrid.value?.querySelector<HTMLDetailsElement>('.book-menu[open]')
  if (menu && event.target instanceof Node && !menu.contains(event.target)) menu.open = false
}
function closeActionMenu(event: MouseEvent) {
  const menu = (event.currentTarget as HTMLButtonElement).closest('details')
  menu?.querySelector('summary')?.focus()
  if (menu) menu.open = false
}
function manageBook(book: Model<'Book'>, event: MouseEvent) {
  editingBook.value = book
  editorOpen.value = true
  closeActionMenu(event)
}
async function closeEditor(done: () => void) {
  if (!editor.value || await editor.value.canClose()) done()
}
function forgetBook(id: string) {
  cancelLoad()
  for (const [identity, bookId] of Object.entries(addedUrls.value)) {
    if (bookId === id) delete addedUrls.value[identity]
  }
  if (addedBook.value?.id === id) { resetAddedBook(); if (noticeFloating.value) dismissNotice() }
  if (importedBook.value?.id === id) dismissNotice()
  const shelf = books.value
  if (!shelf?.items.some(book => book.id === id)) return
  shelf.items = shelf.items.filter(book => book.id !== id)
  shelf.total--
}
function editorClosed() {
  editingBook.value = undefined
  if (getSession()?.user.id) void load()
  if (recoveryOpen.value) void loadRecovery()
}
let touchStart: TouchPoint | null = null
function onTouchStart(event: TouchEvent) {
  if (event.touches.length !== 1 || (event.target instanceof Element && event.target.closest('input, textarea, select, [contenteditable], .book-menu[open], .el-dialog'))) { touchStart = null; return }
  const t = event.touches[0]!
  touchStart = { x: t.clientX, y: t.clientY, time: Date.now() }
}
function onTouchEnd(event: TouchEvent) {
  if (!touchStart || event.changedTouches.length !== 1) { touchStart = null; return }
  const t = event.changedTouches[0]!
  const hasSelection = Boolean(window.getSelection?.()?.toString().trim())
  const dir = detectTabSwipe(touchStart, { x: t.clientX, y: t.clientY, time: Date.now() }, hasSelection)
  touchStart = null
  if (dir === 'next' && tab.value === 'shelf') tab.value = 'search'
  else if (dir === 'prev' && tab.value === 'search') tab.value = 'shelf'
}
let shelfFilterTimer: ReturnType<typeof setTimeout> | undefined
function cancelShelfFilter() {
  clearTimeout(shelfFilterTimer); shelfFilterTimer = undefined
}
function submitShelfFilter() {
  stopUpdateCheck(); cancelShelfFilter(); page.value = 1; void load()
}
function clearShelfFilter() {
  // Only a nonblank previous value triggers the synchronous watcher below.
  const willReload = Boolean(query.value.trim())
  query.value = ''
  if (!willReload) submitShelfFilter()
}
watch(query, (next, prev) => {
  cancelShelfFilter()
  if (importing.value || disposed || pageHidden || !getSession() || getSession()?.user.id !== listOwner) return
  if (!next.trim()) {
    if (prev.trim()) submitShelfFilter()
    return
  }
  cancelLoad()
  const owner = getSession()?.user.id, session = getSessionGeneration()
  shelfFilterTimer = setTimeout(() => {
    shelfFilterTimer = undefined
    if (!importing.value && !disposed && !pageHidden && owner && getSession()?.user.id === owner &&
        getSessionGeneration() === session && query.value === next) submitShelfFilter()
  }, 300)
}, { flush: 'sync' })
function isBookInShelf(item: Model<'SearchBook'>): boolean {
  if (addedUrls.value[searchBookIdentity(item.source_id, item.book_url)]) return true
  const list = books.value?.items ?? []
  const title = normalizedBookTitle(item.name)
  const identity = bookGroupIdentity(item.name, item.author)
  return list.some(b => (b.active_source_id === item.source_id && b.active_book_url === item.book_url)
    || (Boolean(title) && bookGroupIdentity(b.name, b.author) === identity))
}
let listOwner = getSession()?.user.id
const organization = createShelfOrganization(), shelfOrg = ref(organization.read(listOwner))
const orderedBooks = computed(() => orderShelf(books.value?.items ?? [], shelfOrg.value))
function persistOrganization(mutate:(latest:ShelfOrganization)=>ShelfOrganization) {
  const owner=getSession()?.user.id
  if(owner&&owner===listOwner&&!disposed)shelfOrg.value=organization.update(owner,mutate)
}
function changeShelfSort(sort:ShelfSort){persistOrganization(latest=>({...latest,sort}))}
function togglePin(book:Model<'Book'>,event:MouseEvent){
  closeActionMenu(event)
  const pin=!shelfOrg.value.pinned.includes(book.id)
  persistOrganization(latest=>({...latest,pinned:pin?[...new Set([...latest.pinned,book.id])]:latest.pinned.filter(id=>id!==book.id)}))
}
function markBookRead(book:Model<'Book'>){persistOrganization(latest=>acknowledgeBook(latest,book))}
function shelfStorageChanged(event:StorageEvent){
  const owner=getSession()?.user.id
  if(owner&&owner===listOwner&&(event.key===null||event.key==='ylreader:shelf-organization:'+owner))shelfOrg.value=organization.read(owner)
}
const updateTargets = computed(()=>shelfUpdateTargets(books.value?.items ?? []))
const checkingUpdates=ref(false), updateProgress=ref<ShelfUpdateProgress>(), updateStatus=ref('')
let updateController: AbortController | undefined
let updateReloading=false
watch([query,page],()=>{if(checkingUpdates.value)stopUpdateCheck()}, {flush:'sync'})
function stopUpdateCheck(message='') {
  const active=!!updateController
  if(updateReloading){updateReloading=false;cancelLoad()}
  updateController?.abort();updateController=undefined;checkingUpdates.value=false;updateProgress.value=undefined
  updateStatus.value=active?message:''
}
async function checkUpdates() {
  const owner=getSession()?.user.id, generation=getSessionGeneration()
  if (!owner||owner!==listOwner||disposed||pageHidden||checkingUpdates.value||busy.value||!updateTargets.value.length) return
  const controller=new AbortController(), targets=[...updateTargets.value], initialPage=page.value, filter=query.value
  updateController=controller;checkingUpdates.value=true;updateStatus.value=''
  updateProgress.value={done:0,total:targets.length,updated:0,failed:0}
  const current=()=>!disposed&&!pageHidden&&updateController===controller&&!controller.signal.aborted&&
    getSession()?.user.id===owner&&getSessionGeneration()===generation&&page.value===initialPage&&query.value===filter
  try {
    const result=await checkShelfUpdates(targets,controller.signal,(id,signal)=>api.chapters(id,true,undefined,signal),progress=>{if(current())updateProgress.value=progress})
    if (!current()) return
    updateReloading=true
    await load()
    if(updateController===controller)updateReloading=false
    if (current()) updateStatus.value=`检查完成：${result.updated} 本有新增章节，${result.failed} 本失败。`
  } finally {
    if(updateController===controller){updateReloading=false;updateController=undefined;checkingUpdates.value=false;updateProgress.value=undefined}
  }
}
let loadSerial = 0
const loadedQuery = ref<string>()
const shelfCount = computed(() => {
  if (!books.value) return busy.value ? '正在读取藏书…' : '藏书数量暂不可用'
  return loadedQuery.value?.trim() ? `匹配 ${books.value.total} 本` : `${books.value.total} 本藏书`
})
let loadController: AbortController | undefined
let disposed = false, pageHidden = false
function cancelLoad() { ++loadSerial; loadController?.abort(); loadController = undefined; busy.value = false; window.removeEventListener('beforeunload', cancelLoad) }
async function load() {
  if (disposed || pageHidden) return
  cancelLoad()
  const serial = ++loadSerial, controller = new AbortController()
  loadController = controller; busy.value = true; error.value = ''
  const owner = listOwner, session = getSessionGeneration(), filter = query.value, initialPage = page.value
  const current = () => serial === loadSerial && !controller.signal.aborted &&
    getSession()?.user.id === owner && getSessionGeneration() === session && query.value === filter && page.value === initialPage
  // Only pending GETs need this early teardown hook; never prompt or block leaving.
  window.addEventListener('beforeunload', cancelLoad)
  try {
    let requested = initialPage
    while (current()) {
      const result = await api.books(requested, filter, controller.signal)
      if (!current()) return
      const lastPage = Math.max(1, Math.ceil(result.total / result.page_size))
      if (result.total > 0 && requested > lastPage) {
        requested = lastPage
        continue
      }
      page.value = result.total ? requested : 1
      books.value = result
      loadedQuery.value = filter
      persistOrganization(latest=>observeChapters(latest,result.items))
      return
    }
  } catch (e) { if (current()) error.value = errorText(e) }
  finally { if (serial === loadSerial) { busy.value = false; loadController = undefined; window.removeEventListener('beforeunload', cancelLoad) } }
}
const recoveryOpen = ref(false), recoveryRows = ref<CachedJob[]>([])
const recoveryOwner = ref(getSession()?.user.id)
const recoveryState = ref<'idle' | 'loading' | 'ready' | 'error'>('idle')
let recoverySession = getSessionGeneration(), recoverySerial = 0
function resetRecovery() {
  ++recoverySerial
  recoveryRows.value = []
  recoveryState.value = 'idle'
}
async function loadRecovery() {
  const owner = getSession()?.user.id, session = getSessionGeneration()
  resetRecovery()
  if (!owner || !recoveryOpen.value || disposed || pageHidden) return
  const serial = recoverySerial
  const current = () => !disposed && !pageHidden && recoveryOpen.value &&
    recoverySerial === serial && getSession()?.user.id === owner && getSessionGeneration() === session
  recoveryState.value = 'loading'
  try {
    const rows = await db.jobs.where('owner').equals(owner).toArray()
    if (!current()) return
    recoveryRows.value = rows.filter(row => row.owner === owner && row.bookId &&
      row.key === bookKey(owner, row.bookId) && isCacheJobId(row.job?.id))
    recoveryState.value = 'ready'
  } catch {
    if (current()) recoveryState.value = 'error'
  }
}
function toggleRecovery() {
  recoveryOpen.value = !recoveryOpen.value
  if (recoveryOpen.value) void loadRecovery()
  else resetRecovery()
}
function shelfSessionChanged() {
  if (noticeFloating.value) dismissNotice()
  syncHistoryOwner()
  const session = getSessionGeneration()
  if (session !== recoverySession) {
    recoverySession = session
    ++addToken;adding.value=''
    stopUpdateCheck(); resetRemoval()
    cancelShelfFilter()
    resetImport(); dismissNotice(); error.value = ''
    resetScope(); clearSearch()
    recoveryOwner.value = getSession()?.user.id
    resetRecovery()
    if (recoveryOpen.value && recoveryOwner.value) void loadRecovery()
  }
  const owner = getSession()?.user.id
  if (owner === listOwner) return
  query.value = ''
  listOwner = owner
  shelfOrg.value=organization.read(owner)
  resetScope(); clearSearch()
  cancelLoad()
  books.value = undefined
  loadedQuery.value = undefined
  editingBook.value = undefined
  editorOpen.value = false
  page.value = 1
  error.value = ''
  dismissNotice()
  if (owner) void load()
}
function hidePage() { pageHidden = true; if (noticeFloating.value) dismissNotice(); stopUpdateCheck(); resetRemoval(); cancelScopeLoad(); resetAddedBook(); cancelShelfFilter(); resetImport(); cancelLoad(); stopSearch(); resetRecovery() }
function showPage(event: PageTransitionEvent) {
  pageHidden = false
  if (!event.persisted) return
  void load()
  if (recoveryOpen.value) void loadRecovery()
}
function importLocal(event: Event) {
  const input = event.target as HTMLInputElement
  const files = Array.from(input.files ?? []); input.value = ''
  void importFiles(files)
}
function isFileDrag(event: DragEvent) { return Array.from(event.dataTransfer?.types ?? []).includes('Files') }
function onDragEnter(event: DragEvent) {
  if (!isFileDrag(event)) return
  event.preventDefault()
  if (!importing.value) { dragDepth++; draggingFiles.value = true }
}
function onDragOver(event: DragEvent) {
  if (!isFileDrag(event)) return
  event.preventDefault()
  if (event.dataTransfer) event.dataTransfer.dropEffect = importing.value ? 'none' : 'copy'
}
function onDragLeave(event: DragEvent) {
  if (!isFileDrag(event) && !draggingFiles.value) return
  if (--dragDepth <= 0) { dragDepth = 0; draggingFiles.value = false }
}
function onDrop(event: DragEvent) {
  dragDepth = 0; draggingFiles.value = false
  const transfer = event.dataTransfer
  if (!transfer || (!isFileDrag(event) && !transfer.files.length)) return
  event.preventDefault()
  if (importing.value) return
  const files: File[] = [], unsupported: string[] = []
  // File input and drop share exactly the same serial validation/upload path.
  const items = Array.from(transfer.items ?? []).filter(item => item.kind === 'file')
  if (items.length) {
    for (const item of items) {
      const entry = item.webkitGetAsEntry?.()
      const file = item.getAsFile()
      if (entry?.isDirectory || !file) unsupported.push((entry?.name || file?.name || '目录') + '：不支持的格式或目录')
      else files.push(file)
    }
  } else files.push(...Array.from(transfer.files))
  void importFiles(files, unsupported)
}
async function importFiles(files: File[], initialFailures: string[] = []) {
  const owner = getSession()?.user.id, session = getSessionGeneration()
  if (importing.value || disposed || pageHidden || !owner || !(files.length || initialFailures.length)) return
  cancelShelfFilter()
  const serial = ++importSerial
  const current = () => !disposed && !pageHidden && serial === importSerial &&
    getSession()?.user.id === owner && getSessionGeneration() === session
  resetAddedBook(); importing.value = true; error.value = ''; dismissNotice(); importedBook.value = undefined; importNotice.value = ''
  const failures = [...initialFailures], successes: Model<'Book'>[] = [], warnings: string[] = []
  const total = files.length + initialFailures.length
  try {
    for (const [index, file] of files.entries()) {
      if (!current()) return
      importProgress.value = `正在导入 ${index + initialFailures.length + 1} / ${total}…`
      if (!/\.(txt|epub)$/i.test(file.name)) { failures.push(file.name + '：不支持的格式'); continue }
      const limit = /\.txt$/i.test(file.name) ? 64 : 100
      if (file.size > limit * 1024 * 1024) { failures.push(file.name + `：文件不能超过 ${limit} MiB`); continue }
      try {
        const result = await api.importBook(file)
        if (!current()) return
        successes.push(result.book)
        if (result.warnings?.length) warnings.push(`《${result.book.name}》：${result.warnings.join('；')}`)
      } catch (e) {
        if (!current()) return
        failures.push(file.name + '：' + errorText(e))
      }
    }
    if (!current()) return
    if (successes.length) {
      page.value = 1; query.value = ''; tab.value = 'shelf'
      await load()
      if (!current()) return
      let text = total === 1 ? `《${successes[0]!.name}》已加入书架` : `已导入 ${successes.length} 本，失败 ${failures.length} 本`
      if (warnings.length) text += ' · ' + warnings.join('；')
      showNotice(text, total === 1 && !warnings.length && !failures.length)
      if (total === 1 && successes[0]?.id) importedBook.value = successes[0]
      importNotice.value = text
    }
    if (failures.length) error.value = [error.value, `失败 ${failures.length} 本：${failures.join('；')}`].filter(Boolean).join('；')
  } finally {
    if (current()) {
      importing.value=false;importProgress.value=''
      if(query.value!==loadedQuery.value){
        const importError=error.value;page.value=1;await load()
        if(current())error.value=[error.value,importError].filter(Boolean).join('；')
      }
    }
  }
}
let searchController: AbortController | undefined
function cancelSearch() {
  searchController?.abort()
  searchController = undefined
  searching.value = false
}
function stopSearch() {
  if (searching.value) searchState.value = 'stopped'
  cancelSearch()
}
function resetSearchResults() {
  cancelSearch()
  searchState.value = 'idle'; search.value = undefined; partialGroups.value = []
  searched.value = undefined; searchProblem.value = ''
  selectedVariants.value = {}; resultSource.value = ''; resultSort.value = 'relevance'; onlyMulti.value = false; activeSearchKeyword.value = ''; activeSearchScopeLabel.value = ''
}
function clearSearch() {
  resetSearchResults()
  keyword.value = ''; addedUrls.value = {}; resetAddedBook()
  if (noticeFloating.value) dismissNotice()
}
async function findBooks() {
  const term = keyword.value.trim()
  if (!term || disposed || pageHidden || searching.value) return
  if (searchScope.value !== 'all' && scopeState.value !== 'ready') {
    scopeNotice.value = '请先加载有效书源范围，或切回全部启用书源。'; return
  }
  const selectedScope = resolveSearchScope(scopeSources.value, searchScope.value)
  if (selectedScope.empty) {
    scopeNotice.value = '所选搜索范围没有可搜书源，请重新选择或切回全部启用书源。'; return
  }
  resetSearchResults(); resetAddedBook()
  scopeNotice.value = ''
  if (selectedScope.sourceIds?.length) activeSearchScopeLabel.value =
    selectedScope.label + '（' + selectedScope.count + ' 个书源' + (selectedScope.truncated ? '，最多前 200 个' : '') + '）'
  activeSearchKeyword.value = term
  syncHistoryOwner()
  if (historyOwner.value) searchHistory.value = history.remember(historyOwner.value, term)
  const session = getSessionGeneration()
  const controller = new AbortController()
  searchController = controller
  searching.value = true; searchState.value = 'running'; error.value = ''; dismissNotice()
  const current = () => searchController === controller && session === getSessionGeneration()
  try {
    const onGroup = (group: Model<'SearchGroup'>) => {
      if (current()) partialGroups.value.push(group)
    }
    const onProbe = (count: number) => {
      if (current() && count > (searched.value ?? -1)) searched.value = count
    }
    const result = selectedScope.sourceIds?.length
      ? await api.search(term, controller.signal, onGroup, onProbe, selectedScope.sourceIds)
      : await api.search(term, controller.signal, onGroup, onProbe)
    if (current()) {
      search.value = result; searchState.value = 'done'
      if (!hasMultiResults.value) onlyMulti.value = false
      if (resultSource.value && !resultSources.value.some(([id]) => id === resultSource.value)) resultSource.value = ''
    }
  } catch (cause) {
    if (current()) {
      searchProblem.value = searchErrorMessage(cause)
      searchState.value = 'failed'
    }
  } finally {
    if (searchController === controller) cancelSearch()
  }
}

async function add(book: Model<'SearchBook'>) {
  if(adding.value||disposed||pageHidden||!getSession()||isBookInShelf(book))return
  const session=getSessionGeneration(),token=++addToken
  const identity=searchBookIdentity(book.source_id,book.book_url)
  resetAddedBook()
  const noticeSerial=addNoticeSerial
  const current=()=>token===addToken&&session===getSessionGeneration()
  const show=()=>current()&&noticeSerial===addNoticeSerial&&!disposed&&!pageHidden
  adding.value=identity;error.value=''
  try{
    const added=await api.addBook(book)
    if(!current()||disposed||pageHidden)return
    addedUrls.value[identity]=added.id
    if(show()){
      showNotice(`《${added.name}》已加入书架`, true)
      importedBook.value=undefined;importNotice.value=''
      addedBook.value=added;addNotice.value=notice.value
    }
    await load()
  }catch(e){if(show())error.value=errorText(e)}
  finally{if(current())adding.value=''}
}
function read(book: Model<'Book'>) { markBookRead(book); void router.push(`/reader/${book.id}`) }
onMounted(() => { window.addEventListener('storage',shelfStorageChanged); sessionEvents.addEventListener('change', shelfSessionChanged); document.addEventListener('click', dismissCardMenu); window.addEventListener('pagehide', hidePage); window.addEventListener('pageshow', showPage); void load() })
onBeforeUnmount(() => { window.removeEventListener('storage',shelfStorageChanged); sessionEvents.removeEventListener('change', shelfSessionChanged); disposed = true; dismissNotice(); stopUpdateCheck(); resetRemoval(); cancelScopeLoad(); cancelShelfFilter(); resetImport(); resetRecovery(); cancelLoad(); cancelSearch(); document.removeEventListener('click', dismissCardMenu); window.removeEventListener('pagehide', hidePage); window.removeEventListener('pageshow', showPage) })
</script>
<template>
  <main class="library page-width" :class="{ 'dragging-files': draggingFiles }" @dragenter="onDragEnter" @dragover="onDragOver" @dragleave="onDragLeave" @drop="onDrop" @touchstart.passive="onTouchStart" @touchend.passive="onTouchEnd" @touchcancel.passive="touchStart = null"><div class="page-heading"><div><h1>我的书房</h1></div><div class="shelf-heading-actions"><label class="file-button" :class="{ disabled: importing }">{{ importing ? (importProgress || '正在导入…') : '＋ 导入本地书' }}<input aria-label="导入本地书" type="file" accept=".txt,.epub" multiple :disabled="importing" @change="importLocal"></label><ElButton :aria-expanded="recoveryOpen" aria-controls="local-cache-tasks" @click="toggleRecovery">本机缓存任务</ElButton></div></div>
    <ElAlert v-if="error" :title="error" type="error" :closable="false" show-icon />
    <p v-if="importing" role="status" class="muted">{{ importProgress }}</p>
    <div v-if="notice" :key="noticeToken" :class="{ 'shelf-toast': noticeFloating }">
      <ElAlert :title="notice" type="success" closable @close="dismissNotice()" />
      <button v-if="importedBook && notice === importNotice" type="button" class="file-button import-read" @click="read(importedBook)">立即阅读</button>
      <button v-if="addedBook && notice === addNotice" type="button" class="file-button import-read added-read" @click="read(addedBook)">立即阅读</button>
    </div>
    <section v-if="recoveryOpen" id="local-cache-tasks" class="surface" aria-label="本机缓存任务">
      <p v-if="!recoveryOwner" role="status">登录后可查看本机缓存任务。</p>
      <template v-else>
        <p class="muted">本机最近登记，任务状态待核实。</p>
        <ElButton :disabled="recoveryState === 'loading'" @click="loadRecovery">刷新本机缓存任务</ElButton>
        <p v-if="recoveryState === 'loading'" role="status">正在读取本机缓存任务…</p>
        <p v-else-if="recoveryState === 'error'" role="alert">无法读取本机缓存任务，请重试。</p>
        <p v-else-if="recoveryState === 'ready' && !recoveryRows.length" role="status">本机没有缓存任务登记。</p>
        <ul v-else-if="recoveryRows.length">
          <li v-for="row in recoveryRows" :key="row.key">
            <RouterLink :to="{ name: 'cache-task', params: { bookId: row.bookId }, query: { jobId: row.job.id } }">
              书籍 {{ row.bookId }} · 任务 {{ row.job.id }}
            </RouterLink>
            <span v-if="row.job.target_source_id"> · 书源 {{ row.job.target_source_id }}</span>
          </li>
        </ul>
      </template>
    </section>
    <ElTabs v-model="tab"><ElTabPane label="我的书架" name="shelf">
      <div class="shelf-toolbar">
        <form class="search-row shelf-filter-row" @submit.prevent="submitShelfFilter">
          <ElInput v-model="query" aria-label="筛选书架" placeholder="按书名或作者筛选" clearable>
            <template #prefix>
              <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true">
                <circle cx="10.5" cy="10.5" r="6.5" /><path d="m16 16 5 5" />
              </svg>
            </template>
          </ElInput>
          <ElButton type="primary" native-type="submit" :loading="busy">筛选</ElButton>
        </form>
        <div class="shelf-organization">
          <span class="muted count" role="status">{{ shelfCount }}</span>
          <template v-if="books">
            <label><span>排序</span>
              <select aria-label="书架排序" :value="shelfOrg.sort" @change="changeShelfSort(($event.target as HTMLSelectElement).value as ShelfSort)">
                <option value="default">默认顺序</option><option value="last_read">最近阅读</option><option value="latest_update">最近更新</option><option value="title">书名排序</option>
              </select>
            </label>
            <button v-if="checkingUpdates" type="button" @click="stopUpdateCheck('已停止检查。')">停止检查</button>
            <button v-else type="button" :disabled="busy || !updateTargets.length" @click="checkUpdates">检查更新</button>
          </template>
        </div>
      </div>
      <div v-if="books && (books.total > 20 || updateProgress || updateStatus)" class="shelf-status muted">
        <span v-if="books.total > 20">排序和置顶仅当前页</span>
        <span v-if="updateProgress" role="status">正在检查更新 {{ updateProgress.done }} / {{ updateProgress.total }}…</span>
        <span v-else-if="updateStatus" role="status">{{ updateStatus }}</span>
      </div>
      <ElSkeleton v-if="busy && !books" :rows="6" animated />
      <ElEmpty v-else-if="books && !books.items.length && loadedQuery?.trim()" description="书架中没有匹配的书名或作者">
        <ElButton class="clear-shelf-filter" :disabled="busy" @click="clearShelfFilter">清除筛选</ElButton>
      </ElEmpty>
      <ElEmpty v-else-if="books && !books.items.length" description="书架还很安静。导入一本书，或去找书吧。" />
      <section v-else-if="books" ref="bookGrid" class="book-grid" aria-label="书架">
        <article v-for="book in orderedBooks" :key="book.id" class="book-card">
          <div class="cover-frame">
            <button type="button" class="book-open" :data-tone="(book.name.codePointAt(0) ?? 0) % 4" :title="book.name" :aria-label="book.progress ? '继续阅读' : '开始阅读'" :aria-description="book.name" @click="read(book)">
              <BookCover :title="book.name" :book-id="book.id" :revision="book.version" :shelf-owner="listOwner" :base="book.active_book_url" :url="book.custom_cover_url || book.cover_url" :local="book.book_type === 'local'" />
            </button>
            <span v-if="shelfOrg.pinned.includes(book.id)" class="book-pin-badge">置顶</span>
            <span v-if="chapterDelta(book,shelfOrg)>0" class="book-update-badge">+{{ Math.min(99,chapterDelta(book,shelfOrg)) }}</span>
            <details name="shelf-book-actions" class="book-menu" @click.stop @keydown.esc.stop.prevent="($event.currentTarget as HTMLDetailsElement).querySelector('summary')?.focus(); ($event.currentTarget as HTMLDetailsElement).open = false">
              <summary :aria-label="'书籍操作 ' + book.name">
                <svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true">
                  <circle cx="4" cy="10" r="1.5" /><circle cx="10" cy="10" r="1.5" /><circle cx="16" cy="10" r="1.5" />
                </svg>
              </summary>
              <div class="book-menu-items">
                <button type="button" @click.stop="manageBook(book, $event)">管理书籍</button>
                <button type="button" @click.stop="togglePin(book,$event)">{{ shelfOrg.pinned.includes(book.id) ? '取消置顶' : '置顶书架' }}</button>
                <button v-if="book.book_type === 'online'" type="button" @click.stop="closeActionMenu($event); router.push({ name: 'cache-task', params: { bookId: book.id } })">后台缓存</button>
                <button type="button" :disabled="removing" @click.stop="closeActionMenu($event); remove(book)">删除书籍</button>
              </div>
            </details>
          </div>
          <h2><RouterLink :title="book.name" :to="'/reader/' + book.id" @click="markBookRead(book)">{{ book.name }}</RouterLink></h2>
          <p class="book-author" :title="book.author">{{ book.author || '佚名' }}</p>
          <div class="book-meta">
            <span v-if="book.needs_source" class="needs-source">需要重新选源</span>
            <span v-else-if="book.progress" :title="'第 ' + readingChapter(book) + ' 章 / 共 ' + book.total_chapters + ' 章'">第 {{ readingChapter(book) }} 章 / {{ book.total_chapters }}</span>
            <span v-else>共 {{ book.total_chapters }} 章</span>
          </div>
          <progress v-if="book.total_chapters" class="shelf-progress" :max="book.total_chapters" :value="readChapters(book)" :aria-label="book.name + ' 的阅读进度'" />
          <span v-else class="shelf-progress shelf-progress-empty" aria-hidden="true"></span>
        </article>
      </section>
      <ElPagination v-if="books && books.total > 20" v-model:current-page="page" :page-size="20" :total="books.total" layout="prev, pager, next" @current-change="stopUpdateCheck(); load()" />
    </ElTabPane>
    <ElTabPane label="发现新书" name="search">
      <form class="search-row discovery-search-row" @submit.prevent="findBooks">
        <ElInput v-model="keyword" aria-label="搜索书籍" placeholder="输入书名或作者" clearable />
        <ElButton class="discovery-submit" type="primary" native-type="submit" :disabled="searching || !keyword.trim()">搜索</ElButton>
        <ElButton v-if="searching" native-type="button" @click="stopSearch">停止</ElButton>
        <ElButton v-else-if="keyword || searchState !== 'idle'" native-type="button" @click="clearSearch">清空</ElButton>
      </form>
      <details v-if="historyOwner" class="search-scope-panel">
        <summary>搜索范围：{{ selectedScopeLabel }}<span v-if="scopeState === 'error'">（加载失败）</span></summary>
        <div class="search-scope-row">
          <label class="result-filter search-scope-field">搜索范围
            <select v-model="searchScope" aria-label="搜书范围" :disabled="searching">
              <option value="all">全部启用书源</option>
              <option v-if="scopeOptions.healthyIds.length && scopeOptions.failingCount" value="healthy">仅搜健康书源（{{ scopeOptions.healthyIds.length }} 个，避开近期失败源）</option>
              <optgroup v-if="scopeOptions.groups.length" label="按书源分组">
                <option v-for="g in scopeOptions.groups" :key="g.value" :value="g.value">分组：{{ g.label }}（{{ g.count }} 个）</option>
              </optgroup>
              <optgroup v-if="scopeOptions.sources.length" label="指定单个书源">
                <option v-for="s in scopeOptions.sources" :key="s.value" :value="s.value">{{ s.name }}{{ s.failureCount >= 3 ? '（近期失败 ' + s.failureCount + ' 次）' : '' }}</option>
              </optgroup>
            </select>
          </label>
          <button type="button" class="scope-refresh" :disabled="searching || scopeState === 'loading'" @click="loadScopeSources">{{ scopeState === 'loading' ? '正在加载…' : scopeState === 'idle' ? '加载书源范围' : '刷新书源' }}</button>
          <button v-if="searchScope !== 'all'" class="scope-all" type="button" :disabled="searching" @click="selectAllSources">切回全部书源</button>
        </div>
        <p v-if="historyOwner && scopeState === 'error'" class="muted" role="status">书源范围加载失败，当前仍可搜索全部启用书源。</p>
        <p v-if="historyOwner && scopeState === 'ready' && scopeTotal > SEARCH_SOURCE_LIMIT" class="muted">已载入前 200 个启用书源范围（当前 {{ scopeSources.length }} 个唯一来源），全量请选「全部启用书源」。</p>
      </details>
      <p v-if="historyOwner && scopeNotice" class="muted" role="status">{{ scopeNotice }}</p>
      <p v-if="activeSearchScopeLabel" class="muted active-search-scope">本次搜索范围：{{ activeSearchScopeLabel }}</p>
      <div v-if="historyOwner && searchHistory.length" class="search-history" aria-label="最近搜索">
        <span class="muted">最近搜索</span>
        <button v-for="term in searchHistory" :key="term" type="button" class="history-term" :title="term" :disabled="searching" @click="repeatSearch(term)">{{ term }}</button>
        <button type="button" class="history-clear" @click="clearHistory">清空历史</button>
      </div>
      <p v-if="searching" class="muted" role="status">正在搜索书源…</p>
      <p v-else-if="searchState === 'stopped'" role="status">已停止搜索。{{ allResults.length ? '已收到的结果仍可查看。' : '停止前尚未收到匹配。' }}</p>
      <p v-else-if="searchState === 'failed'" role="alert">{{ searchProblem }}{{ allResults.length ? '已收到的结果仍可查看。' : '' }}</p>
      <p v-else-if="searchState === 'done' && search" role="status">{{ searchCompletionMessage(search, allResults.length) }}</p>
      <p v-if="searched !== undefined || (searching && allResults.length)" class="muted search-progress">
        <span v-if="searched !== undefined">已完成探测 {{ searched }} 个书源</span>
        <span v-if="searching && allResults.length">{{ searched !== undefined ? ' · ' : '' }}已收到 {{ allResults.length }} 本</span>
      </p>
      <div v-if="allResults.length > 1 || resultSources.length > 1 || hasMultiResults" class="result-filters">
      <label v-if="allResults.length > 1" class="result-filter">排序
        <select v-model="resultSort" aria-label="搜书结果排序">
          <option value="relevance">相关度优先</option>
          <option value="sources_desc">多源命中优先</option>
          <option value="arrival">返回顺序</option>
        </select>
      </label>
      <label v-if="resultSources.length > 1" class="result-filter">仅筛选已返回结果
        <select v-model="resultSource" aria-label="按来源筛选已返回结果">
          <option value="">全部 {{ resultSources.length }} 个已返回来源</option>
          <option v-for="[id,title] in resultSources" :key="id" :value="id">{{ title }}</option>
        </select>
      </label>
      <label v-if="hasMultiResults" class="result-filter multi-source-filter"><input v-model="onlyMulti" type="checkbox" aria-label="仅看多源命中" />仅看多源（≥2 源）</label>
      <span class="muted search-filter-count">显示 {{ results.length }} / {{ allResults.length }} 本</span>
      </div>
      <p v-if="allResults.length && !results.length && (onlyMulti || resultSource)" role="status">当前筛选条件下没有匹配结果，可放宽来源或取消仅看多源。</p>
      <details v-if="search?.failures?.length" class="failure-details" :open="search.failures.length <= 2">
        <summary class="error-note">{{ search.failures.length }} 个书源未成功（查看原因）</summary>
        <ul class="search-failure-list">
          <li v-for="{ label, count } in failureSummary" :key="label">{{ label }}：{{ count }} 个</li>
        </ul>
      </details>
      <section v-if="results.length" class="search-group" aria-label="搜书结果">
        <article v-for="result in results" :key="result.key" class="search-result">
          <BookCover class="search-cover" :title="result.current.book.name" :base="result.current.book.book_url" :url="result.current.book.cover_url" />
          <div class="search-copy">
            <h3>{{ result.current.book.name }}</h3>
            <p class="muted">{{ result.current.book.author || '佚名' }} · {{ result.current.book.latest_chapter || '暂无更新信息' }}</p>
            <p v-if="result.current.book.intro" class="intro">{{ result.current.book.intro }}</p>
            <select v-if="result.variants.length > 1" class="variant-picker" :value="result.current.key" :aria-label="result.current.book.name + ' 的书源'" @change="selectedVariants[result.key] = ($event.target as HTMLSelectElement).value">
              <option v-for="variant in result.variants" :key="variant.key" :value="variant.key">{{ variant.source }} · {{ result.variants.length }} 个匹配</option>
            </select>
            <small v-else class="muted">{{ result.current.source }}</small>
          </div>
          <ElButton class="discovery-add" :loading="adding === result.current.key" :disabled="!!adding || isBookInShelf(result.current.book)" @click="add(result.current.book)">{{ isBookInShelf(result.current.book) ? '已放入书架' : '加入书架' }}</ElButton>
        </article>
      </section>
    </ElTabPane></ElTabs>
    <ElDialog
      v-model="editorOpen"
      :title="editingBook ? `管理书籍 · ${editingBook.name}` : '管理书籍'"
      width="min(680px, calc(100% - 32px))"
      append-to-body
      destroy-on-close
      :close-on-click-modal="false"
      :before-close="closeEditor"
      @closed="editorClosed"
    >
      <BookEditorView v-if="editingBook" ref="editor" :book-id="editingBook.id" @deleted="forgetBook" />
    </ElDialog>
  </main>
</template>
<style scoped>
.library { padding-top: 18px; min-height: calc(100dvh - 80px); }
.search-row { display: flex; flex-wrap: wrap; gap: 8px; }
.search-row :deep(.el-input) { flex: 1 1 14rem; min-width: 0; }
.search-row :deep(.el-button), .result-filter select { min-height: 44px; }
.discovery-search-row :deep(.el-input__inner) { min-height: 44px; }
.discovery-search-row :deep(.el-input) { min-width: 72px; }
.discovery-search-row :deep(.el-button + .el-button) { margin-left: 0; }
.discovery-search-row :deep(.el-button), .discovery-add,
.result-filter select, .variant-picker, .failure-details summary {
  min-inline-size: 44px;
  min-block-size: 44px;
}
.discovery-submit {
  border-radius: var(--radius-control);
  --el-button-bg-color: #315d4d;
  --el-button-border-color: #315d4d;
  --el-button-hover-bg-color: #3a6b59;
  --el-button-hover-border-color: #3a6b59;
  --el-button-active-bg-color: #234838;
  --el-button-active-border-color: #234838;
}
.discovery-search-row :deep(button:focus-visible), .discovery-add:focus-visible,
.result-filter select:focus-visible, .variant-picker:focus-visible, .failure-details summary:focus-visible {
  outline: 2px solid #315d4d;
  outline-offset: 2px;
}
.discovery-search-row :deep(.el-input__wrapper:focus-within) {
  outline: 2px solid #315d4d;
  outline-offset: -2px;
}
.search-progress, .search-filter-count, .search-copy .muted { color: #596960; }
.result-filter { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
.result-filter select { max-width: 100%; min-width: 0; }
.result-filters, .search-history { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; min-width: 0; max-width: 100%; margin: 8px 0; }
.result-filters .result-filter { min-width: 0; max-width: 100%; }
.search-scope-panel { min-width: 0; max-width: 100%; }
.search-scope-panel > summary { min-height: 44px; align-content: center; cursor: pointer; overflow-wrap: anywhere; color: #315d4d; }
.search-scope-panel > summary:focus-visible, .book-menu > summary:focus-visible { outline: 2px solid #315d4d; outline-offset: 2px; }
.search-scope-row { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; min-width: 0; max-width: 100%; margin: 8px 0; }
.search-scope-field { min-width: 0; max-width: 100%; }
.search-scope-row button { max-width: 100%; min-width: 44px; min-height: 44px; border: 1px solid var(--btn-border); border-radius: var(--radius-control); padding: 6px 10px; color: var(--btn-ink); background: var(--btn-bg); cursor: pointer; white-space: normal; }
.search-scope-row button:disabled { opacity: .45; cursor: default; }
.search-scope-row button:focus-visible { outline: 2px solid #315d4d; outline-offset: 2px; }
.multi-source-filter { min-height: 44px; min-width: 44px; padding: 0 4px; cursor: pointer; }
.multi-source-filter input { width: 18px; height: 18px; flex: 0 0 auto; margin: 0; accent-color: #315d4d; }
.search-history button { max-width: 100%; min-width: 44px; min-height: 44px; border: 1px solid var(--btn-border); border-radius: var(--radius-control); padding: 6px 10px; color: var(--btn-ink); background: var(--btn-bg); cursor: pointer; }
.history-term { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.search-history button:disabled { opacity: .45; cursor: default; }
.search-history button:focus-visible, .multi-source-filter input:focus-visible, .added-read:focus-visible { outline: 2px solid #315d4d; outline-offset: 2px; }
.search-progress { overflow-wrap: anywhere; }
.search-failure-list { margin: 0 0 8px; padding-inline-start: 1.5em; }
.failure-details summary { min-height: 44px; align-content: center; }
@media (max-width: 390px) { .search-row :deep(.el-input) { flex-basis: 100%; } }

.page-heading { align-items: center; flex-wrap: wrap; margin: 0 0 16px; gap: 8px; }
.page-heading h1 { font-size: 30px; line-height: 1.3; margin: 0; }
.shelf-heading-actions { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; min-width: 0; }
.shelf-heading-actions .file-button, .shelf-heading-actions :deep(.el-button) {
  min-height: 44px; height: auto; margin: 0; display: inline-flex;
  align-items: center; justify-content: center; text-align: center;
  min-width: 0; max-width: 100%; padding: 8px 14px; line-height: 1.4; white-space: normal;
  border-radius: var(--radius-control); color: var(--btn-ink); background: var(--btn-bg); border: 1px solid var(--btn-border); box-shadow: var(--btn-shadow);
}
.book-grid {
  grid-template-columns: repeat(auto-fill, minmax(min(100%, 150px), 1fr));
  gap: 28px 24px;
  margin-top: 0;
}
.book-card {
  display: flex;
  flex-direction: column;
  min-width: 0;
  padding: 0;
  border: 0;
  background: transparent;
}
.cover-frame { position: relative; }
.cover-frame:has(.book-menu[open]) { z-index: 4; }
.book-open { display: block; container-type: inline-size; border-radius: 3px 7px 7px 3px; }
.book-open > .book-cover {
  position: relative;
  height: auto;
  aspect-ratio: 3 / 4;
  padding: 0;
  justify-content: center;
  border-radius: inherit;
  box-shadow: 0 4px 9px #24382f18, 0 1px 2px #24382f1a;
}
.book-open > .book-cover :deep(.book-cover-img) { position: absolute; inset: 0; width: 100%; height: 100%; object-fit: cover; }
.book-open[data-tone="1"] > .book-cover:not(.has-image) { background-color: #d4dfe3; color: #334f5d; }
.book-open[data-tone="2"] > .book-cover:not(.has-image) { background-color: #ebdad0; color: #734536; }
.book-open[data-tone="3"] > .book-cover:not(.has-image) { background-color: #dedbe5; color: #514967; }
/* A subtle binding and an inset title frame on generated jackets only. */
.book-open > .book-cover:not(.has-image) {
  background-image: linear-gradient(90deg, #19291c12, transparent 3%, #19291c17 5%, #ffffff40 6%, transparent 8%);
}
.book-open > .book-cover:not(.has-image)::before {
  content: "";
  position: absolute;
  inset: 8% 10% 24% 14%;
  border-block: 1px solid currentColor;
  opacity: .32;
}
.book-open > .book-cover :deep(span) {
  position: absolute;
  top: 42%;
  left: 52%;
  transform: translate(-50%, -50%);
  max-height: none;
  font-size: min(11.5cqw, 22px);
  line-height: 1.2;
  letter-spacing: .08em;
  white-space: nowrap;
}
.book-open > .book-cover :deep(small) {
  position: absolute;
  left: 10%;
  bottom: 9%;
  font-size: clamp(10px, 8cqw, 12px);
  line-height: 1;
  letter-spacing: .04em;
  opacity: 1;
}
.book-card h2 {
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  white-space: normal;
  overflow-wrap: anywhere;
  margin: 10px 0 3px;
  font-size: 15px;
  line-height: 1.4;
}
.book-card h2 a:is(:hover, :focus-visible) { color: var(--accent); text-decoration: underline; text-underline-offset: 3px; }
.book-card .book-author, .book-meta { color: var(--ink-muted); font-size: 13px; line-height: 1.5; }
.book-card .book-author { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; margin-bottom: 6px; }
.book-meta { display: block; margin: auto 0 6px; font-variant-numeric: tabular-nums; overflow-wrap: anywhere; }
.needs-source { color: #864320; }
.shelf-progress { display: block; flex-shrink: 0; height: 3px; width: 100%; border-radius: 999px; accent-color: var(--accent); }
progress.shelf-progress { appearance: none; border: 0; overflow: hidden; background: #dce3d9; }
progress.shelf-progress::-webkit-progress-bar { background: #dce3d9; border-radius: 999px; }
progress.shelf-progress::-webkit-progress-value { background: var(--accent, #315d4d); border-radius: 999px; }
progress.shelf-progress::-moz-progress-bar { background: var(--accent, #315d4d); border-radius: 999px; }
.book-menu summary {
  position: absolute;
  right: 0;
  bottom: 0;
  display: grid;
  place-items: center;
  width: 44px;
  height: 44px;
  cursor: pointer;
  color: var(--btn-ink);
}
.book-menu summary svg { width: 32px; height: 26px; padding: 3px; border-radius: 8px; background: var(--paper-surface); }
.book-menu[open] summary svg, .book-menu summary:hover svg { color: white; background: var(--accent); }
.book-menu summary:focus-visible, .book-open:focus-visible { outline: 2px solid var(--accent); outline-offset: 2px; }
.book-menu summary:focus-visible { outline-offset: -3px; border-radius: 10px; }
.book-menu summary::-webkit-details-marker { display: none; }
.book-menu-items { position: absolute; right: 4px; top: calc(100% - 4px); z-index: 3; display: grid; min-width: max-content; padding: 4px; border: 1px solid #dce1d8; border-radius: 10px; background: #fcfbf8; box-shadow: 0 3px 14px #17302025; }
.book-menu-items button { min-height: 44px; border: 0; background: transparent; text-align: left; padding: 6px 10px; border-radius: 6px; cursor: pointer; color: inherit; }
.book-menu-items button:last-child { color: #a33434; }
.book-menu-items button:is(:hover, :focus-visible) { background: #edf1ec; }
.search-cover { width: 50px; height: 70px; flex: 0 0 50px; padding: 0; justify-content: center; }
.search-cover :deep(span) { font-size: 12px; text-align: center; }
.search-copy { min-width: 0; flex: 1; overflow-wrap: anywhere; }
.search-copy p { margin: 3px 0; }
.variant-picker { max-width: 100%; min-height: 44px; font-size: 16px; }
.search-row { margin: 8px 0 14px; }
.search-row :deep(.el-input) { flex: 1 1 auto; min-width: 0; width: 100%; max-width: 430px; }
.search-row :deep(.el-input__wrapper) { border-radius: var(--radius-control); min-height: 44px; }
.search-row :deep(.el-input__inner) { font-size: 16px; }
.search-row :deep(.el-button), .search-result :deep(.el-button) { flex-shrink: 0; }
:deep(.el-alert) { margin-bottom: 16px; }
.library :deep(.el-tabs__content) { overflow: visible; }
.library :deep(.el-tabs__nav-wrap::after), .library :deep(.el-tabs__active-bar) { display: none; }
.library :deep(.el-tabs__nav) { background: #e9e7de; padding: 3px; border-radius: 10px; display: inline-flex; gap: 3px; }
.library :deep(.el-tabs__item) { height: 32px; border-radius: 8px; font-size: 13px; color: #4c6054; }
.library :deep(.el-tabs--top .el-tabs__item.is-top:nth-child(2)),
.library :deep(.el-tabs--top .el-tabs__item.is-top:last-child) { padding: 0 14px; }
.library :deep(.el-tabs__item.is-active) { background: #fcfbf8; color: #315d4d; font-weight: 600; box-shadow: 0 1px 3px #24382f1a; }
.library :deep(.el-tabs__item:focus-visible) { outline: 2px solid #315d4d; outline-offset: -2px; }
@media (max-width: 650px) {
  .library { padding-top: 8px; min-height: calc(100dvh - 64px); padding-inline: max(16px, env(safe-area-inset-left)) max(16px, env(safe-area-inset-right)); }
  .page-heading { margin-bottom: 10px; }
  .page-heading > div { flex: 0 1 auto; }
  .page-heading h1 { font-size: 22px; }
  .shelf-heading-actions { gap: 6px; margin-left: auto; }
  .shelf-heading-actions .file-button, .shelf-heading-actions :deep(.el-button) {
    padding: 6px 8px; font-size: 12px;
  }
  .library :deep(.el-tabs__header) { margin-bottom: 12px; }
  .book-grid { grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 22px 14px; }
  .book-card h2 { font-size: 14px; margin-top: 8px; }
  .book-card .book-author, .book-meta { font-size: 12px; }
  .search-row :deep(.el-input) { flex: 1 1 0%; max-width: 100%; }
  .discovery-search-row { flex-wrap: wrap; gap: 8px; }
  .discovery-search-row :deep(.el-input) { flex: 1 1 180px; min-width: 0; max-width: 100%; }
  .discovery-search-row :deep(.el-button) { min-height: 44px; }
  .search-result { display: grid; grid-template-columns: 50px minmax(0, 1fr); align-items: start; gap: 8px 10px; }
  .search-cover { grid-column: 1; grid-row: 1; }
  .search-copy { grid-column: 2; grid-row: 1; }
  .discovery-add { grid-column: 2; grid-row: 2; justify-self: start; min-height: 44px; max-width: 100%; margin: 0; }
}
@media (max-width: 650px) {
  .book-menu-items { right: 0; min-width: min(100%, 94px); }
  .book-menu-items button { padding-inline: 6px; }
  .book-card:nth-child(4n + 1) .book-menu-items { left: 0; right: auto; }
}
@media (max-width: 499px) {
  .book-grid { grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 20px 12px; }
  .book-card:nth-child(4n + 1) .book-menu-items { left: auto; right: 0; }
  .book-card:nth-child(3n + 1) .book-menu-items { left: 0; right: auto; }
}
@media (max-width: 359px) {
  .book-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .book-card:nth-child(3n + 1) .book-menu-items { left: auto; right: 0; }
  .book-card:nth-child(2n + 1) .book-menu-items { left: 0; right: auto; }
}
.library.dragging-files { outline: 2px dashed var(--accent, #315d4d); outline-offset: -2px; }
.import-read { min-height: 44px; }
.shelf-toast {
  position: fixed;
  left: 50%;
  bottom: max(20px, calc(12px + env(safe-area-inset-bottom)));
  transform: translateX(-50%);
  z-index: 40;
  width: min(calc(100vw - 24px), 440px);
  box-sizing: border-box;
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 6px 10px;
  border: 1px solid #c7d9cb;
  border-radius: 12px;
  background: #f3f9f4;
  box-shadow: 0 8px 24px #17302026;
}
.shelf-toast :deep(.el-alert) {
  flex: 1;
  min-width: 0;
  margin: 0;
  padding: 6px 24px 6px 0;
  border: 0;
  background: transparent;
}
.shelf-toast :deep(.el-alert__content) { min-width: 0; }
.shelf-toast :deep(.el-alert__title) {
  overflow-wrap: anywhere;
  font-size: 13px;
  line-height: 1.5;
  color: #315d4d;
}
.shelf-toast :deep(.el-alert__close-btn) { color: #315d4d; }
.shelf-toast .import-read { flex: 0 0 auto; white-space: nowrap; }
@media (prefers-reduced-motion: no-preference) {
  .shelf-toast { animation: shelf-toast-lifetime 3000ms ease-in-out; }
  @keyframes shelf-toast-lifetime { 0%, 100% { opacity: 0; } 5.333%, 94.667% { opacity: 1; } }
}
.shelf-heading-actions .file-button:not(.disabled):hover, .shelf-heading-actions :deep(.el-button:not(:disabled):hover) { background: #e8eee6; }
.shelf-heading-actions .file-button:not(.disabled):active, .shelf-heading-actions :deep(.el-button:not(:disabled):active) { background: #e2e9df; }
@media (prefers-reduced-motion: no-preference) {
  .shelf-heading-actions .file-button, .shelf-heading-actions :deep(.el-button) {
    transition: background-color 160ms cubic-bezier(0.22, 1, 0.36, 1), border-color 160ms ease-out, color 160ms ease-out, box-shadow 160ms ease-out;
  }
}
.shelf-toolbar, .shelf-organization, .shelf-organization label {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
}
.shelf-toolbar { justify-content: space-between; margin-bottom: 20px; }
.shelf-filter-row { flex: 1; flex-wrap: nowrap; max-width: 500px; margin: 0; }
.shelf-filter-row :deep(.el-input) { --el-input-placeholder-color: var(--ink-muted); --el-input-focus-border-color: var(--accent); }
.shelf-filter-row :deep(.el-input__prefix) { color: var(--ink-muted); }
.library :deep(.el-empty__description p) { color: var(--ink-muted); }
.clear-shelf-filter { min-height: 44px; }
.shelf-organization { flex-wrap: wrap; font-size: 14px; }
.shelf-organization .count { display: block; margin: 0 10px 0 0; color: var(--ink-muted); }
.shelf-organization label { gap: 6px; }
.shelf-organization :is(button,select) {
  min-height: 44px;
  padding: 6px 12px;
  border: 1px solid var(--btn-border);
  border-radius: var(--radius-control);
  color: var(--btn-ink);
  background: var(--btn-bg);
  cursor: pointer;
}
.shelf-organization :is(button,select):enabled:hover { background: #e8eee6; }
.shelf-organization button:disabled { opacity: .55; cursor: default; }
.shelf-status { display: flex; flex-wrap: wrap; gap: 4px 16px; margin: -8px 0 16px; color: var(--ink-muted); }
@media (max-width: 800px) {
  .shelf-toolbar { flex-direction: column; align-items: stretch; gap: 8px; margin-bottom: 16px; }
  .shelf-filter-row, .shelf-filter-row :deep(.el-input) { max-width: none; }
  .shelf-organization { font-size: 13px; gap: 8px; }
  .shelf-organization .count { margin-right: auto; }
  .shelf-organization select { font-size: 16px; }
}
@media (max-width: 380px) {
  .shelf-organization label span { display: none; }
  .shelf-organization :is(button,select) { padding-inline: 7px; }
  .page-heading h1 { font-size: 20px; }
  .shelf-heading-actions .file-button, .shelf-heading-actions :deep(.el-button) { padding-inline: 6px; }
}
.book-pin-badge,.book-update-badge { position:absolute; top:4px; pointer-events:none; padding:2px 4px; border-radius:5px; font-size:10px; line-height:1.2; color:#fcfbf8; background:#315d4d; font-weight:600; }
.book-pin-badge { left:4px; }
.book-update-badge { right:4px; background:#81522f; }

</style>
