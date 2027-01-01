<script setup lang="ts">
import { computed, nextTick, onScopeDispose, ref, watch } from 'vue'
import { api } from '@/api/reader'
import { anySignal, RequestDeadlineError, withDeadline } from '@/api/deadline'
import { ApiError, errorText, getSession, sessionEvents, type Model } from '@/api/client'
import VirtualList from '@/components/VirtualList.vue'
import { canonicalAuthorKey, canonicalBookKey, cleanSearchBookTitle } from '@/views/bookshelf/searchResults'
import { createMutationFence, definiteMutationRejection, type PendingMutation } from './mutationFence'
const fence=createMutationFence(), blocked=ref(false)
const unlockOffer = ref<PendingMutation>()
const unresolved='操作结果未确认，请关闭后重新核对'

const props = defineProps<{
  bookId: string
  activeSource?: string | null
  activeBookUrl?: string | null
  bookName?: string
  bookAuthor?: string
  activeLatestChapter?: string | null
  activeTotalChapters?: number
}>()
const emit = defineEmits<{ switched: [] }>()

interface SearchMatch {
  key: string
  sourceId: string
  name: string
  host?: string
  bookUrl: string
  tocUrl?: string
  elapsedMs?: number
  latestChapter?: string | null
}
interface PreparedSwitch {
  rowId: string
  sourceId: string
  bookUrl: string
  result: Model<'SwitchSourceResult'>
}
interface SourceRow {
  id: string
  sourceId: string
  bookUrl?: string
  tocUrl?: string
  urlHint?: string
  origin: 'current' | 'bound' | 'candidate'
  label: string
  host: string
  elapsedMs?: number
  latestChapter?: string | null
  total?: number
  current: boolean
  ambiguous: boolean
  missingUrl: boolean
  disabled: boolean
}
const fastLimit = 1500
const sorts = [{ id: 'default', label: '默认' }, { id: 'latest', label: '最新' }, { id: 'fastest', label: '最快' }] as const
const rowHeight = 96
const sort = ref<(typeof sorts)[number]['id']>('default')
const dialog = ref<HTMLDialogElement>()
const confirmButton = ref<HTMLButtonElement>()
const mappings = ref<Model<'BookSourceMapping'>[]>([])
const discovered = ref(new Map<string, SearchMatch>())
const searchFailures = ref<Model<'SearchFailure'>[]>([])
const activeDetails = ref<Model<'Source'>>()
const selected = ref('')
const preview = ref<PreparedSwitch>()
const error = ref('')
const notice = ref('')
const busy = ref(false), initialLoading = ref(false)
const refreshing = ref(false)
const scanState = ref<'idle' | 'scanning' | 'done' | 'stopped' | 'partial_error' | 'error'>('idle')
const searched = ref(0)
const version = ref<number>()
let controller = new AbortController()
let scan: AbortController | undefined
let openedOwner = ''
let sessionGen = 0
let openedSessionGen = -1

function candidateKey(sourceId: string, bookUrl?: string | null) {
  const cleanUrl = bookUrl?.trim()
  return cleanUrl ? `${sourceId}\0${cleanUrl}` : `${sourceId}\0`
}

function isActiveCandidate(sourceId: string, bookUrl?: string | null) {
  if (!props.activeSource || sourceId !== props.activeSource) return false
  const activeUrl = props.activeBookUrl?.trim()
  if (activeUrl) return bookUrl?.trim() === activeUrl
  return true
}

function safeUrlHint(url?: string | null) {
  const raw = url?.trim()
  if (!raw) return ''
  try {
    const parsed = new URL(raw)
    if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') return ''
    const path = parsed.pathname && parsed.pathname !== '/' ? parsed.pathname : '/'
    return path
  } catch {
    return ''
  }
}

const activeMapping = computed(() => {
  if (!props.activeSource) return undefined
  const activeUrl = props.activeBookUrl?.trim()
  const sameSource = mappings.value.filter(row => row.source_id === props.activeSource)
  if (activeUrl) {
    const exact = sameSource.find(row => row.book_url?.trim() === activeUrl)
    if (exact) return exact
    const unlabeled = sameSource.filter(row => !row.book_url?.trim())
    return sameSource.length === 1 && unlabeled.length === 1 ? unlabeled[0] : undefined
  }
  return sameSource.length === 1 ? sameSource[0] : undefined
})
const currentName = computed(() => activeMapping.value?.source_name || activeDetails.value?.book_source_name
  || [...discovered.value.values()].find(item => isActiveCandidate(item.sourceId, item.bookUrl))?.name
  || '未知书源')

function hostname(url?: string | null) {
  try { return url ? new URL(url).hostname : '' } catch { return '' }
}

const sourceUrlSets = computed(() => {
  const bySource = new Map<string, Set<string>>()
  const record = (sourceId?: string | null, bookUrl?: string | null) => {
    if (!sourceId) return
    let set = bySource.get(sourceId)
    if (!set) {
      set = new Set<string>()
      bySource.set(sourceId, set)
    }
    set.add(bookUrl?.trim() || '')
  }
  if (props.activeSource) record(props.activeSource, props.activeBookUrl || activeMapping.value?.book_url)
  for (const mapping of mappings.value) {
    const url = mapping.book_url?.trim() || (mapping === activeMapping.value ? props.activeBookUrl?.trim() : '')
    record(mapping.source_id, url)
  }
  for (const found of discovered.value.values()) record(found.sourceId, found.bookUrl)
  return bySource
})

const sourceRows = computed(() => {
  const rows = new Map<string, SourceRow>()
  const isMultiUrlSource = (sourceId: string) => (sourceUrlSets.value.get(sourceId)?.size ?? 0) > 1
  const addBoundRow = (sourceId: string, mapping?: Model<'BookSourceMapping'>, forcedBookUrl?: string | null) => {
    const cleanUrl = (mapping?.book_url || forcedBookUrl || '').trim()
    const key = candidateKey(sourceId, cleanUrl)
    const found = discovered.value.get(key)
      ?? (cleanUrl ? undefined : [...discovered.value.values()].find(item => item.sourceId === sourceId))
    const current = isActiveCandidate(sourceId, cleanUrl || undefined)
    const multi = isMultiUrlSource(sourceId)
    const ambiguous = !current && multi
    const missingUrl = !current && !cleanUrl
    const total = mapping?.total_chapters || (current ? props.activeTotalChapters : undefined)
    rows.set(key, {
      id: key,
      sourceId,
      bookUrl: cleanUrl || found?.bookUrl || undefined,
      tocUrl: found?.tocUrl,
      urlHint: multi ? safeUrlHint(cleanUrl || found?.bookUrl) : undefined,
      origin: current ? 'current' : 'bound',
      label: current ? currentName.value : mapping?.source_name || found?.name || '未命名书源',
      host: mapping?.source_host || found?.host || hostname(current ? activeDetails.value?.book_source_url : undefined)
        || hostname(cleanUrl || found?.bookUrl),
      elapsedMs: found?.elapsedMs,
      latestChapter: found?.latestChapter || mapping?.latest_chapter_title || (current ? props.activeLatestChapter : undefined),
      total: total || undefined,
      current,
      ambiguous,
      missingUrl,
      disabled: current || ambiguous || missingUrl || busy.value || blocked.value || version.value === undefined,
    })
  }
  if (props.activeSource) addBoundRow(props.activeSource, activeMapping.value, props.activeBookUrl)
  for (const mapping of mappings.value) {
    if (mapping === activeMapping.value) continue
    const key = candidateKey(mapping.source_id, mapping.book_url)
    if (!rows.has(key)) addBoundRow(mapping.source_id, mapping)
  }
  for (const [key, found] of discovered.value.entries()) {
    if (rows.has(key)) continue
    const cleanUrl = found.bookUrl.trim()
    const current = isActiveCandidate(found.sourceId, cleanUrl)
    const multi = isMultiUrlSource(found.sourceId)
    const ambiguous = !current && multi
    const missingUrl = !current && !cleanUrl
    rows.set(key, {
      id: key,
      sourceId: found.sourceId,
      bookUrl: cleanUrl || undefined,
      tocUrl: found.tocUrl,
      urlHint: multi ? safeUrlHint(cleanUrl) : undefined,
      origin: current ? 'current' : 'candidate',
      label: current ? currentName.value : found.name || '未命名书源',
      host: found.host || hostname(cleanUrl),
      elapsedMs: found.elapsedMs,
      latestChapter: found.latestChapter || (current ? props.activeLatestChapter : undefined),
      total: current ? props.activeTotalChapters || undefined : undefined,
      current,
      ambiguous,
      missingUrl,
      disabled: current || ambiguous || missingUrl || busy.value || blocked.value || version.value === undefined,
    })
  }
  return [...rows.values()]
})
const hasAmbiguousSameSource = computed(() => sourceRows.value.some(row => row.ambiguous))
const uniqueSourceCount = computed(() => new Set(sourceRows.value.map(row => row.sourceId)).size)
const alternatives = computed(() => sourceRows.value.filter(row => !row.current).length)
const measuredSources = computed(() => {
  const latency = new Map<string, number>()
  for (const row of sourceRows.value) {
    if (row.elapsedMs !== undefined) latency.set(row.sourceId, row.elapsedMs)
  }
  return [...latency.values()]
})
const fastCount = computed(() => measuredSources.value.filter(elapsed => elapsed < fastLimit).length)
const slowCount = computed(() => measuredSources.value.filter(elapsed => elapsed >= fastLimit).length)
const countSummary = computed(() => {
  const base = `快 ${fastCount.value} · 慢 ${slowCount.value} · 共 ${uniqueSourceCount.value} 源`
  return rows.value.length > uniqueSourceCount.value ? `${base}（${rows.value.length} 候选）` : base
})
const maximumTotal = computed(() => sourceRows.value.reduce((max, row) => Math.max(max, row.total ?? 0), 0))
const latestRanks = computed(() => {
  const chapterNumbers = sourceRows.value.map(row => Number(row.latestChapter?.normalize('NFKC').trimStart().match(/^第\s*(\d+)\s*(?:[章节節回]|[话話](?=$|[\s:：·・—]))/)?.[1] ?? 0))
  const useNumbers = chapterNumbers.some(Boolean)
  return new Map(sourceRows.value.map((row, index) => [row.id, useNumbers ? chapterNumbers[index]! : row.total ?? 0]))
})
const latestRank = computed(() => sourceRows.value.reduce((max, row) => Math.max(max, latestRanks.value.get(row.id) ?? 0), 0))
const rows = computed(() => {
  if (sort.value === 'fastest') {
    const latency = (row: SourceRow) => row.elapsedMs ?? Number.MAX_SAFE_INTEGER
    return [...sourceRows.value].sort((a, b) => latency(a) - latency(b))
  }
  if (sort.value === 'latest') return [...sourceRows.value].sort((a, b) => latestRanks.value.get(b.id)! - latestRanks.value.get(a.id)!)
  return sourceRows.value
})

function rowActionLabel(item: SourceRow) {
  if (item.current) return '✓'
  if (item.ambiguous) return '同源多址受限'
  if (item.missingUrl) return '缺少书址'
  return '预览切换'
}

function stopScan() {
  const wasRefreshing = refreshing.value
  scan?.abort()
  scan = undefined
  refreshing.value = false
  if (wasRefreshing && scanState.value === 'scanning') scanState.value = 'stopped'
}
function reset() {
  unlockOffer.value = undefined
  stopScan()
  controller.abort()
  controller = new AbortController()
  openedOwner = ''
  openedSessionGen = -1
  version.value = undefined
  activeDetails.value = undefined
  mappings.value = []
  discovered.value.clear()
  searchFailures.value = []
  selected.value = ''
  preview.value = undefined
  error.value = ''
  notice.value = ''
  busy.value = false; initialLoading.value=false; blocked.value=false
  scanState.value = 'idle'
  searched.value = 0
  sort.value = 'default'
}
function close() { reset(); dialog.value?.close() }
function sessionChanged() {
  sessionGen++
  if (openedOwner) close()
}
watch(() => props.bookId, close, { flush: 'sync' })
sessionEvents.addEventListener('change', sessionChanged)
onScopeDispose(() => { sessionEvents.removeEventListener('change', sessionChanged); close() })

function snapshot() {
  const book = props.bookId, owner = openedOwner, signal = controller.signal, gen = openedSessionGen
  return {
    book,
    key:fence.key(owner,book,'source'),
    signal,
    valid: () => Boolean(owner) && gen === sessionGen && owner === getSession()?.user.id && book === props.bookId && !signal.aborted,
  }
}

function releaseUnconfirmed() {
  const at = snapshot()
  const pending = unlockOffer.value
  if (!pending || busy.value || !at.valid() || fence.get(at.key)?.token !== pending.token) return
  fence.complete(at.key, pending)
  unlockOffer.value = undefined
  if (fence.get(at.key)) return
  blocked.value = false
  error.value = ''
  notice.value = '已解除锁定，请重新选择书源并预览。'
}

export interface SwitchPreselect {
  sourceId?: string
  bookUrl?: string
}

async function open(preselect?: SwitchPreselect) {
  reset()
  openedOwner = getSession()?.user.id ?? ''
  openedSessionGen = sessionGen
  const at = snapshot()
  if (!at.valid()) { dialog.value?.close(); return }
  if (!dialog.value?.open) dialog.value?.showModal()
  const uncertain = fence.get(at.key)
  blocked.value=Boolean(uncertain); busy.value = true; initialLoading.value=true
  try {
    const readController=new AbortController(), readSignal=anySignal([at.signal,readController.signal])
    const pending=Promise.all([api.mappings(at.book,readSignal),api.progress(at.book,readSignal)])
    const [list,progress]=await withDeadline(signal=>{signal.addEventListener('abort',()=>readController.abort(signal.reason),{once:true});return pending})
    if (!at.valid()) return
    mappings.value = list
    version.value = progress.version
    if (fence.get(at.key)?.token !== uncertain?.token) {
      blocked.value = true
      error.value = unresolved
      return
    }
    if (uncertain) {
      blocked.value = true
      if (uncertain.kind === 'mapping' && list.some(m=>m.source_id===uncertain.source && m.book_url?.trim()===uncertain.url)) {
        fence.complete(at.key,uncertain); blocked.value=false
      } else if (uncertain.kind === 'switch') {
        const actual=await withDeadline(signal=>api.book(at.book,anySignal([at.signal,signal])))
        if (!at.valid()) return
        if (fence.get(at.key)?.token !== uncertain.token) {
          error.value = unresolved
          return
        }
        if (actual.active_source_id===uncertain.source && actual.active_book_url?.trim()===uncertain.url) {
          fence.complete(at.key,uncertain);close();emit('switched');return
        }
      }
      if (blocked.value) {
        error.value = unresolved
        if (uncertain.kind === 'mapping' || uncertain.kind === 'switch') unlockOffer.value = uncertain
      }
    }
    const sourceId = props.activeSource
    if (sourceId && !activeMapping.value?.source_name) {
      const source = await withDeadline(signal=>api.source(sourceId,anySignal([at.signal,signal]))).catch(()=>undefined)
      if (at.valid() && sourceId === props.activeSource) activeDetails.value = source
    }
  } catch (e) {
    if (at.valid()) error.value = blocked.value ? unresolved + '：' + errorText(e) : errorText(e)
  } finally {
    if (at.valid()) {busy.value=false;initialLoading.value=false}
  }
  if (at.valid() && !error.value && !blocked.value && version.value !== undefined && preselect?.sourceId?.trim()) {
    const wantSource = preselect.sourceId.trim()
    const wantUrl = preselect.bookUrl?.trim()
    const candidates = sourceRows.value.filter(row =>
      row.sourceId === wantSource
      && !row.current
      && !row.ambiguous
      && !row.missingUrl
      && (!wantUrl || row.bookUrl?.trim() === wantUrl),
    )
    if (candidates.length === 1) {
      await prepare(candidates[0]!.id)
    } else if (sourceRows.value.some(row => row.sourceId === wantSource && row.ambiguous)) {
      error.value = '同一书源存在多个书址候选；现行目录接口仅按书源编号预热，暂不支持同源异址预览与切换。'
    }
  }
}

function collectMatches(group: Model<'SearchGroup'>, keyword: string, author?: string): SearchMatch[] {
  const rawTitle = keyword.trim()
  const rawAuthor = author?.trim() ?? ''
  const wantTitle = canonicalBookKey(rawTitle)
  const wantAuthor = canonicalAuthorKey(rawAuthor)

  // Tier 1: exact raw title + exact raw author (when author is present) so a source returning
  // both an exact match and a bracketed/suffixed variant with different URLs keeps the exact match selectable.
  const exactTitleItems = group.items.filter(item => item.name.trim() === rawTitle)
  let matched: Model<'SearchBook'>[] = []
  if (exactTitleItems.length) {
    if (!rawAuthor) {
      matched = exactTitleItems
    } else {
      const exactBoth = exactTitleItems.filter(item => (item.author?.trim() ?? '') === rawAuthor)
      if (exactBoth.length) {
        matched = exactBoth
      } else if (wantAuthor) {
        // Tier 2: exact raw title + canonical author match before broadening to normalized titles.
        matched = exactTitleItems.filter(item => canonicalAuthorKey(item.author) === wantAuthor)
      }
    }
  }

  // Tier 3: normalized fallback when exact tiers produced no candidate.
  if (!matched.length) {
    const sameName = group.items.filter(item => {
      const itemTitle = canonicalBookKey(item.name)
      return wantTitle ? itemTitle === wantTitle : item.name.trim() === rawTitle
    })
    if (!sameName.length) return []
    matched = wantAuthor
      ? (() => {
          const matchedAuthor = sameName.filter(item => canonicalAuthorKey(item.author) === wantAuthor)
          return matchedAuthor.length ? matchedAuthor : sameName.filter(item => !canonicalAuthorKey(item.author))
        })()
      : sameName
  }

  const unique = new Map<string, SearchMatch>()
  for (const item of matched) {
    const cleanUrl = item.book_url?.trim() ?? ''
    const key = candidateKey(group.source_id, cleanUrl)
    if (!unique.has(key)) {
      unique.set(key, {
        key,
        sourceId: group.source_id,
        name: group.source_name,
        host: group.source_host,
        bookUrl: cleanUrl,
        tocUrl: item.toc_url,
        elapsedMs: group.elapsed_ms,
        latestChapter: item.latest_chapter,
      })
    }
  }
  return [...unique.values()]
}

async function refreshSources() {
  const at = snapshot()
  const rawTitle = props.bookName?.trim()
  const searchKeyword = cleanSearchBookTitle(rawTitle) || rawTitle
  const author = props.bookAuthor?.trim()
  if (!at.valid() || !rawTitle || !searchKeyword || busy.value || blocked.value || refreshing.value) return
  const request = new AbortController()
  scan = request
  refreshing.value = true
  scanState.value = 'scanning'
  error.value = ''
  notice.value = ''
  preview.value = undefined
  selected.value = ''
  searched.value = 0
  searchFailures.value = []
  discovered.value = new Map()
  const active = () => at.valid() && scan === request && !request.signal.aborted
  function accept(group: Model<'SearchGroup'>) {
    if (!active()) return
    const items = collectMatches(group, rawTitle!, author)
    if (!items.length) return
    const next = new Map(discovered.value)
    for (const item of items) next.set(item.key, item)
    discovered.value = next
  }
  try {
    const result = await api.search(searchKeyword, request.signal, accept, count => { if (active()) searched.value = count })
    if (active()) {
      const reconciled = new Map<string, SearchMatch>()
      for (const group of result.groups ?? []) {
        for (const item of collectMatches(group, rawTitle, author)) {
          reconciled.set(item.key, item)
        }
      }
      discovered.value = reconciled
      searchFailures.value = result.failures ?? []
      scanState.value = 'done'
      if (selected.value) {
        const currentRow = sourceRows.value.find(row => row.id === selected.value)
        if (!currentRow || currentRow.ambiguous || currentRow.missingUrl) {
          selected.value = ''
          preview.value = undefined
          notice.value = '所选候选在最终结果中已变更，请重新选择'
        }
      }
      // Old servers may return JSON or omit probe events.
      if (!searched.value) {
        searched.value = new Set([...(result.groups ?? []), ...(result.failures ?? [])].map(source => source.source_id)).size
      }
    }
  } catch (e) {
    if (active()) {
      const hasPartial = discovered.value.size > 0
      scanState.value = hasPartial ? 'partial_error' : 'error'
      error.value = hasPartial
        ? `未搜索完成，已保留部分结果，可重试（${errorText(e)}）`
        : errorText(e)
    }
  } finally {
    if (scan === request) { scan = undefined; refreshing.value = false }
  }
}

async function prepare(id: string | number) {
  const at = snapshot(), rowKey = String(id)
  const row = sourceRows.value.find(item => item.id === rowKey)
  if (!at.valid() || !row || row.current || busy.value || blocked.value || fence.get(at.key) || version.value === undefined) return
  if (row.ambiguous) {
    error.value = '同一书源存在多个书址候选；现行目录接口仅按书源编号预热，暂不支持同源异址预览与切换。'
    return
  }
  const bookUrl = row.bookUrl?.trim()
  if (row.missingUrl || !bookUrl) {
    error.value = '该候选缺少明确书址，暂不允许预览或切换。'
    return
  }
  stopScan()
  const target = { rowId: row.id, sourceId: row.sourceId, bookUrl }
  selected.value = target.rowId
  busy.value = true
  error.value = ''
  notice.value = ''
  preview.value = undefined
  let creating: ReturnType<typeof fence.begin> | undefined
  try {
    const bound = mappings.value.some(mapping =>
      mapping.source_id === target.sourceId && mapping.book_url?.trim() === target.bookUrl,
    )
    if (!bound) {
      const found = discovered.value.get(target.rowId)
      if (!found || found.bookUrl.trim() !== target.bookUrl) return
      const body: Model<'MappingCreate'> = { source_id: target.sourceId, book_url: target.bookUrl }
      if (found.tocUrl && found.tocUrl !== target.bookUrl) body.toc_url = found.tocUrl
      creating = fence.begin(at.key,{kind:'mapping',source:target.sourceId,url:target.bookUrl});blocked.value=true
      try {
        const created = await withDeadline(signal => api.addMapping(at.book, body, anySignal([at.signal, signal])))
        fence.complete(at.key,creating); creating = undefined
        if (!at.valid()) return
        blocked.value=false
        mappings.value = [...mappings.value, created]
      } catch (e) {
        if (e instanceof ApiError && e.status === 409) {
          if (creating) { fence.complete(at.key, creating); creating = undefined }
          blocked.value = false
          const verified = await withDeadline(signal => api.mappings(at.book, anySignal([at.signal, signal])))
          if (!at.valid()) return
          mappings.value = verified
          const verifiedSame = verified.filter(m => m.source_id === target.sourceId)
          const confirmedUnique = verifiedSame.length === 1 && verifiedSame[0]!.book_url?.trim() === target.bookUrl
          if (!confirmedUnique) {
            error.value = '该书已绑定同一书源的其他书址，请先核对现有书源绑定'
            return
          }
        } else {
          throw e
        }
      }
    }
    await withDeadline(signal => api.chapters(at.book, false, target.sourceId, anySignal([at.signal, signal])))
    if (!at.valid()) return
    const result = await withDeadline(signal => api.switchSource(at.book, { source_id: target.sourceId, book_url: target.bookUrl, dry_run: true }, anySignal([at.signal, signal])))
    if (at.valid() && selected.value === target.rowId && result.source_id === target.sourceId) {
      preview.value = { ...target, result }
    }
  } catch (e) {
    if (creating && definiteMutationRejection(e)) fence.complete(at.key,creating)
    if (at.valid()) {blocked.value=Boolean(fence.get(at.key));error.value=blocked.value?unresolved:e instanceof RequestDeadlineError?'预览超时，请重试':errorText(e)}
  } finally {
    if (at.valid()) busy.value = false
  }
  await nextTick()
  if (at.valid() && preview.value?.rowId === target.rowId) confirmButton.value?.focus()
}

async function commit() {
  const at = snapshot(), prepared = preview.value
  const selectedRow = sourceRows.value.find(row => row.id === selected.value)
  if (
    !at.valid() || busy.value || blocked.value || fence.get(at.key) || !prepared || !selectedRow ||
    selectedRow.current || selectedRow.ambiguous || selectedRow.missingUrl ||
    prepared.rowId !== selectedRow.id ||
    prepared.sourceId !== selectedRow.sourceId ||
    prepared.bookUrl !== selectedRow.bookUrl?.trim() ||
    prepared.result.source_id !== prepared.sourceId
  ) return
  busy.value = true
  error.value = ''
  let switching: ReturnType<typeof fence.begin> | undefined
  try {
    const progress = await withDeadline(signal => api.progress(at.book, anySignal([at.signal, signal])))
    if (!at.valid()) return
    if (progress.version !== version.value) { preview.value = undefined; error.value = '阅读进度已更新，请关闭后重新预览'; return }
    // Consume the preview before the mutation: an uncertain response cannot authorize replay.
    preview.value = undefined
    switching=fence.begin(at.key,{kind:'switch',source:prepared.sourceId,url:prepared.bookUrl});blocked.value=true
    await withDeadline(signal => api.switchSource(at.book, { source_id: prepared.sourceId, book_url: prepared.bookUrl, dry_run: false, expected_progress_version: version.value }, anySignal([at.signal, signal])))
    fence.complete(at.key,switching)
    if (at.valid()) { close(); emit('switched') }
  } catch (e) {
    if (switching && definiteMutationRejection(e)) fence.complete(at.key,switching)
    if (at.valid()) {
      blocked.value=Boolean(fence.get(at.key))
      error.value=blocked.value?unresolved:e instanceof RequestDeadlineError?'读取进度超时，请重试':e instanceof ApiError && e.status===409 && e.code==='progress_conflict'?'阅读进度已更新，请关闭后重新预览':errorText(e)
    }
  } finally {
    if (at.valid()) busy.value = false
  }
}
defineExpose({ open })
</script>

<template>
  <dialog ref="dialog" class="switch-dialog" aria-labelledby="switch-title" @cancel="busy && !initialLoading ? $event.preventDefault() : close()" @close="!dialog?.open && reset()">
    <header>
      <h2 id="switch-title">切换书源</h2>
      <div class="header-actions">
        <button v-if="refreshing" type="button" @click="stopScan">停止</button>
        <button v-else-if="bookName" type="button" :disabled="busy" @click="refreshSources">刷新书源</button>
        <button type="button" autofocus :disabled="busy && !initialLoading" @click="close">关闭</button>
      </div>
    </header>
    <p class="current-source">当前源：{{ currentName }}</p>
    <div class="switch-summary">
      <div class="switch-sorts" role="group" aria-label="书源排序">
        <button v-for="item in sorts" :key="item.id" type="button" :aria-pressed="sort === item.id" @click="sort = item.id">{{ item.label }}</button>
      </div>
      <p class="source-counts" title="快源低于 1500ms">{{ countSummary }}</p>
      <p v-if="refreshing || searched" class="probe-count" role="status">已探 {{ searched }} 源</p>
    </div>
    <p v-if="hasAmbiguousSameSource" class="multi-url-note" role="status">同源多址受限：同一书源存在多个书址候选；现行目录接口仅按书源编号预热，暂不支持同源异址预览与切换。</p>
    <p v-if="error" role="alert">{{ error }}</p>
    <div v-if="unlockOffer" class="switch-unlock">
      <p>核对后仍未确认上次操作。原请求仍可能成功，解除锁定后需要重新选择并预览。</p>
      <button type="button" :disabled="busy" @click="releaseUnconfirmed">解除锁定</button>
    </div>
    <p v-if="notice" role="status">{{ notice }}</p>
    <p v-if="busy" role="status">正在处理…</p>
    <p v-if="scanState === 'done' && !error" class="scan-complete" role="status">搜索已完成</p>
    <p v-if="searchFailures.length" class="scan-failures" role="status">{{ searchFailures.length }} 个书源搜索失败</p>
    <p v-if="!busy && !refreshing && !alternatives">暂无备用源。可点击「刷新书源」搜索同名书籍。</p>
    <VirtualList v-if="rows.length" class="source-list" label="换源候选列表" :style="{ height: `${Math.min(rows.length, 4) * rowHeight}px` }"
      :items="rows" :selected="selected" :row-height="rowHeight" preserve-scroll @select="prepare">
      <template #default="{ item }">
        <span class="source-primary">
          <span class="source-identity">
            <strong class="source-name" :title="item.label">{{ item.label }}</strong>
            <small v-if="item.host" class="source-host" :title="item.host">{{ item.host }}</small>
            <small v-if="item.urlHint" class="source-path" :title="item.urlHint">{{ item.urlHint }}</small>
          </span>
          <span class="source-flags">
            <span v-if="item.current" class="source-badge">当前源</span>
            <span v-if="latestRank && latestRanks.get(item.id) === latestRank" class="source-badge newest">最新</span>
          </span>
          <span v-if="item.elapsedMs !== undefined" class="source-latency" :class="item.elapsedMs < fastLimit ? 'fast' : 'slow'">{{ item.elapsedMs }}ms</span>
          <span class="source-action">{{ rowActionLabel(item) }}</span>
        </span>
        <span class="source-secondary">
          <span v-if="!item.current" class="source-origin" :class="item.origin">{{ item.origin === 'bound' ? '已绑定' : '搜索候选' }}</span>
          <span class="source-chapter" :title="item.latestChapter || undefined">{{ item.latestChapter || '暂无最新章节' }}</span>
          <small v-if="item.total && item.total < maximumTotal" class="source-lag">落后 {{ maximumTotal - item.total }} 章</small>
        </span>
      </template>
    </VirtualList>
    <p v-if="refreshing" class="scan-footer">正在持续扫描其他书源…</p>
    <section v-if="preview" class="switch-preview">
      <p>预计第 {{ preview.result.chapter_index + 1 }} 章 · 置信度 {{ Math.round(preview.result.confidence * 100) }}%</p>
      <p v-if="preview.result.confidence === 0" role="alert">服务端尚未完成可靠重定位，切换后请打开目录核对章节。</p>
      <p v-else-if="preview.result.strategy === 'ratio'" role="alert">按整书位置比例回退，章节可能不精确，请核对目录。</p>
      <p v-else-if="preview.result.strategy">定位策略：{{ preview.result.strategy }}</p>
      <button ref="confirmButton" type="button" :disabled="busy || blocked" @click="commit">确认切换并清除单章覆盖</button>
    </section>
  </dialog>
</template>

<style scoped>
.switch-dialog { width: min(620px, calc(100% - 24px)); max-height: 90dvh; overflow: auto; background: var(--reader-bg); color: var(--reader-ink); border: 1px solid #8885; border-radius: 16px; padding: clamp(12px, 4vw, 22px); }
.switch-dialog::backdrop { background: #10282077; }
@media (prefers-reduced-motion: no-preference) {
  .switch-dialog {
    opacity: 0;
    transform: scale(0.96) translateY(6px);
    transition: opacity 180ms var(--ease-out-ui, cubic-bezier(0.23, 1, 0.32, 1)), transform 180ms var(--ease-out-ui, cubic-bezier(0.23, 1, 0.32, 1)), overlay 180ms allow-discrete, display 180ms allow-discrete;
  }
  .switch-dialog[open] { opacity: 1; transform: none; }
  .switch-dialog::backdrop {
    opacity: 0;
    transition: opacity 180ms var(--ease-out-ui, cubic-bezier(0.23, 1, 0.32, 1)), overlay 180ms allow-discrete, display 180ms allow-discrete;
  }
  .switch-dialog[open]::backdrop { opacity: 1; }
  @starting-style {
    .switch-dialog[open] { opacity: 0; transform: scale(0.96) translateY(6px); }
    .switch-dialog[open]::backdrop { opacity: 0; }
  }
  button {
    transition: transform var(--dur-press, 120ms) var(--ease-out-ui, cubic-bezier(0.23, 1, 0.32, 1)), background-color var(--dur-ui, 160ms) var(--ease-out-ui, cubic-bezier(0.23, 1, 0.32, 1)), border-color var(--dur-ui, 160ms) var(--ease-out-ui, cubic-bezier(0.23, 1, 0.32, 1));
  }
  button:active:not(:disabled) { transform: scale(0.97); }
  .source-list :deep(button[data-row]) {
    transition: transform var(--dur-press, 120ms) var(--ease-out-ui, cubic-bezier(0.23, 1, 0.32, 1)), background-color var(--dur-ui, 160ms) var(--ease-out-ui, cubic-bezier(0.23, 1, 0.32, 1)), border-color var(--dur-ui, 160ms) var(--ease-out-ui, cubic-bezier(0.23, 1, 0.32, 1));
  }
  .source-list :deep(button[data-row]:active:not(:disabled)) { transform: scale(0.985); }
}
header, .switch-summary { display: flex; flex-wrap: wrap; justify-content: space-between; align-items: center; gap: 8px 12px; }
.header-actions, .switch-sorts { display: flex; flex-wrap: wrap; gap: 6px; }
h2 { margin: 0; font-size: 18px; }
p { font-size: 13px; line-height: 1.6; }
button { min-height: 40px; border: 1px solid #8885; border-radius: 8px; padding: 6px 10px; cursor: pointer; background: transparent; color: inherit; }
button:disabled { opacity: .55; cursor: default; }
.switch-sorts button { min-height: 34px; font-size: 12px; }
.switch-sorts [aria-pressed=true] { border-color: currentColor; background: #8882; font-weight: 650; }
[role=alert] { color: #b06437; }
.current-source { margin: 14px 0 8px; font-weight: 650; overflow-wrap: anywhere; }
.source-counts, .probe-count { margin: 0; font-variant-numeric: tabular-nums; }
.probe-count, .scan-footer, .scan-complete, .scan-failures, .multi-url-note { color: var(--reader-muted); }
.scan-complete, .scan-failures, .multi-url-note { margin: 6px 0 0; }
.source-list { margin-top: 10px; }
.source-list :deep(button[data-row]) { border: 1px solid #8884; border-radius: 10px; height: calc(100% - 6px); padding: 8px 10px; }
.source-list :deep(button[data-row]:disabled) { opacity: .75; }
.source-primary, .source-secondary { display: flex; align-items: center; gap: clamp(4px, 1.4vw, 10px); }
.source-primary { min-height: 32px; }
.source-secondary { margin-top: 6px; color: var(--reader-muted); font-size: 12px; }
.source-identity { display: flex; align-items: baseline; flex-wrap: wrap; column-gap: 8px; min-width: 0; flex: 1; }
.source-name, .source-host, .source-path, .source-chapter { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.source-name { font-size: 14px; }
.source-host, .source-path { color: var(--reader-muted); font-size: 12px; }
.source-flags { display: grid; gap: 2px; flex-shrink: 0; }
.source-badge { border-radius: 4px; padding: 2px 5px; background: #8882; font-size: 11px; white-space: nowrap; }
.source-badge.newest { background: #3d9a6229; }
.source-origin { flex-shrink: 0; border-radius: 4px; padding: 1px 5px; font-size: 11px; background: #8882; color: var(--reader-ink); }
.source-origin.bound { background: #315d4d26; }
.source-latency { font-size: 12px; font-variant-numeric: tabular-nums; flex-shrink: 0; }
.source-latency.fast { color: var(--switch-fast, #27754a); }
.source-latency.slow { color: var(--switch-slow, #a94425); }
:global(.reader[data-theme="night"] .switch-dialog) { --switch-fast: #8dd5a4; --switch-slow: #ffab85; }
.source-action { flex-shrink: 0; padding: 4px 6px; border-radius: 5px; background: #8882; font-size: 12px; font-weight: 650; }
.source-lag { flex-shrink: 0; margin-left: auto; }
.switch-preview { border-top: 1px solid #8884; margin-top: 12px; }
@media (max-width: 650px) {
  .switch-dialog { width: calc(100% - 16px); padding: 14px; }
}
@media (max-width: 650px), (pointer: coarse) {
  button, .switch-sorts button { min-height: 44px; }
}
</style>
