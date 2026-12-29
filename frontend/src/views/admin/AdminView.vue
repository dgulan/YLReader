<script setup lang="ts">
import 'element-plus/dist/index.css'
import { ref, reactive, onMounted, onBeforeUnmount, computed, watch } from 'vue'
import { ElMessageBox, ElButton, ElInput, ElAlert, ElCheckbox, ElPagination, ElForm, ElFormItem, ElSelect, ElOption, ElInputNumber, ElSwitch } from 'element-plus'
import { useRouter } from 'vue-router'
import { api } from '@/api/reader'
import { ApiError, errorText, getSession, getSessionGeneration, sessionEvents, type Model } from '@/api/client'
import { useSourceImport } from './sourceImport'
import { healthTargetIds, classifySourceHealth, failedHealthIds, type SourceHealthRow } from './sourceHealthCheck'
import {
  buildSourceCreate, deleteSelectedSources, exportSourcesBundle, sourcePageGroups,
  sourceFailureCount, filterSourcePage, enabledFailedSourceIds,
  type SourceStatusFilter, type SourceFailureFilter, type SourcePageSort,
} from './sourceManage'
const router = useRouter()
const sources = ref<Model<'SourcePage'>>(), page = ref(1)
let importConfirmationGen: number | undefined
const { reset: resetSourceImport, text, sourceUrl, fileLabel, dryRun, result, busy, error, canPreview, canPreviewUrl, canCommitText, canCommitUrl, readFile, importText, importUrl } = useSourceImport(load, async report => {
  const gen = sessionGeneration
  importConfirmationGen = gen
  const samples = report.duplicates?.slice(0, 3).map(source => source.book_source_name).join('、')
  try {
    await ElMessageBox.confirm(
      `检测到 ${report.duplicate_count ?? report.skipped} 条重复书源${samples ? '（例如：' + samples + '）' : ''}，是否用新导入的书源覆盖已有旧书源？`,
      '检测到重复书源',
      { confirmButtonText: '覆盖旧书源', cancelButtonText: '跳过重复', type: 'warning' },
    )
    return !disposed && gen === sessionGeneration
  } catch { return false }
  finally { if (importConfirmationGen === gen) importConfirmationGen = undefined }
})
function closeImportConfirmation() {
  if (importConfirmationGen === undefined) return
  importConfirmationGen = undefined
  ElMessageBox.close?.()
}
const showImport = ref(false)
watch([busy, dryRun, result, error, fileLabel], values => {
  if (values.some(Boolean)) showImport.value = true
})
const creating = ref(false), exporting = ref(false), showCreate = ref(false), manageNotice = ref(''), manageError = ref(''), listError = ref('')
const draft = reactive({ url: '', name: '', group: '默认', type: 0, enabled: true, enabledExplore: true, weight: 0, rules: '{}', header: '{}' })
const filterText = ref(''), filter = ref(''), selecting = ref(false), deleting = ref(false), loading = ref(false)
const selected = ref<string[]>([]), toggling = reactive(new Set<string>())
const statusFilter = ref<SourceStatusFilter>('all'), batchUpdating = ref(false)
const groupFilter = ref('all'), failureFilter = ref<SourceFailureFilter>('all'), pageSort = ref<SourcePageSort>('default')
const activePageFilters = computed(() => [statusFilter.value !== 'all', groupFilter.value !== 'all',
  failureFilter.value !== 'all', pageSort.value !== 'default'].filter(Boolean).length)
const bulkStatus = ref(''), bulkError = ref('')
const groupOptions = computed(() => sourcePageGroups(sources.value?.items ?? []))
watch(groupOptions, groups => {
  if (groupFilter.value !== 'all' && !groups.some(group => group.value === groupFilter.value)) groupFilter.value = 'all'
}, { flush: 'sync' })
const loadedPage=ref<number>(),loadedFilter=ref<string>()
const pageReady=computed(()=>loadedPage.value===page.value&&loadedFilter.value===filter.value)
const visibleSources = computed(() => filterSourcePage(
  pageReady.value ? sources.value?.items ?? [] : [], statusFilter.value, groupFilter.value, failureFilter.value, pageSort.value))
const failedSelectionIds = computed(() => enabledFailedSourceIds(visibleSources.value))
const selectable = computed(() => visibleSources.value.filter(source => source.book_source_type !== 3))
watch(selectable, rows => {
  const visible = new Set(rows.map(source => source.id))
  selected.value = selected.value.filter(id => visible.has(id))
}, { flush: 'sync' })
const allSelected = computed(() => selectable.value.length > 0 && selectable.value.every(source => selected.value.includes(source.id)))
const togglingAny = computed(() => toggling.size > 0)
function isToggling(id: string) { return toggling.has(id) }
function editSource(id: string) { void router.push('/admin/sources/' + id) }
let loadVersion = 0
let disposed = false
let sessionGeneration = 0
let loadedSessionGen = -1; loadedPage.value=undefined;loadedFilter.value=undefined
let activeDeleteGen = 0, activeUpdateGen = 0
const healthOpen=ref(false), healthKeyword=ref('斗破'), healthRunning=ref(false), healthConfirming=ref(false)
const healthRows=ref<SourceHealthRow[]>([]), healthNotice=ref(''), healthSearched=ref(0), healthTotal=ref(0), healthMatched=ref(0)
const healthBusy=computed(()=>healthRunning.value||healthConfirming.value)
const healthTargets=computed(()=>healthTargetIds(pageReady.value?sources.value?.items??[]:[]))
const healthStartBlocked=computed(()=>healthBusy.value||selecting.value||deleting.value||batchUpdating.value||loading.value||togglingAny.value||busy.value||creating.value||exporting.value||!healthTargets.value.length)
let healthController: AbortController|undefined
let healthVersions=new Map<string,number>()
const healthById=computed(()=>new Map(healthRows.value.map(row=>[row.id,row])))
const healthFailures=computed(()=>failedHealthIds(healthRows.value,pageReady.value?sources.value?.items??[]:[]).filter(id=>
  sources.value?.items.some(row=>row.id===id&&row.version===healthVersions.get(id))))
const healthCounts=computed(()=>({hit:healthRows.value.filter(r=>r.status==='hit').length,nohit:healthRows.value.filter(r=>r.status==='nohit').length,failed:healthRows.value.filter(r=>r.status==='failed').length}))
const healthReasonCounts=computed(()=>{
  const groups=new Map<string,number>()
  for(const row of healthRows.value)if(row.status==='failed'){const reason=row.reason??'探测失败';groups.set(reason,(groups.get(reason)??0)+1)}
  return [...groups].map(([reason,count])=>({reason,count}))
})
function resetHealth(message='') {
  healthController?.abort();healthController=undefined;healthRunning.value=false
  if(healthConfirming.value){healthConfirming.value=false;ElMessageBox.close?.()}
  healthRows.value=[];healthVersions=new Map();healthNotice.value=message;healthSearched.value=0;healthTotal.value=0;healthMatched.value=0
}
async function startHealthCheck() {
  const term=healthKeyword.value.trim(), owner=getSession()?.user.id
  if(!owner||!term||term.length>100||disposed||loadedSessionGen!==sessionGeneration||healthStartBlocked.value)return
  resetHealth()
  const ids=[...healthTargets.value], controller=new AbortController(), startedGen=sessionGeneration,browserGen=getSessionGeneration(), initialPage=page.value, initialFilter=filter.value
  healthVersions=new Map((sources.value?.items??[]).filter(s=>ids.includes(s.id)).map(s=>[s.id,s.version]))
  healthController=controller;healthRunning.value=true;healthTotal.value=ids.length
  const matched=new Set<string>()
  const current=()=>!disposed&&healthController===controller&&!controller.signal.aborted&&sessionGeneration===startedGen&&
    getSessionGeneration()===browserGen&&getSession()?.user.id===owner&&page.value===initialPage&&filter.value===initialFilter
  try{
    const result=await api.search(term,controller.signal,group=>{
      if(current()&&ids.includes(group.source_id)&&group.items.length){matched.add(group.source_id);healthMatched.value=matched.size}
    },count=>{if(current())healthSearched.value=Math.min(ids.length,Math.max(healthSearched.value,count))},ids)
    if(!current())return
    healthRows.value=classifySourceHealth(ids,result);healthSearched.value=ids.length;healthMatched.value=healthCounts.value.hit
    healthNotice.value='体检完成。无命中不代表失效。'
    await load()
  }catch(e){if(current()){healthRows.value=[];healthNotice.value='体检未完整结束，未生成可禁用清单。'+errorText(e)}}
  finally{if(healthController===controller){healthController=undefined;healthRunning.value=false}}
}
function selectHealthFailures(ids=healthFailures.value) {
  if(healthBusy.value||loading.value||deleting.value||batchUpdating.value||togglingAny.value||disposed||!getSession()||loadedSessionGen!==sessionGeneration||!ids.length)return
  // Reveal every confirmed current-page target before using the existing
  // selection/update path (which deliberately works on visible rows only).
  statusFilter.value='all';groupFilter.value='all';failureFilter.value='all';pageSort.value='default'
  selecting.value=true;selected.value=[...ids]
}
async function disableHealthFailures() {
  if(healthBusy.value||loading.value||deleting.value||batchUpdating.value||togglingAny.value||!healthFailures.value.length||!getSession()||loadedSessionGen!==sessionGeneration)return
  const ids=[...healthFailures.value], owner=getSession()?.user.id,browserGen=getSessionGeneration(), startedGen=sessionGeneration, initialPage=page.value, initialFilter=filter.value
  healthConfirming.value=true
  try{
    await ElMessageBox.confirm(`仅禁用本次报告失效且仍启用的 ${ids.length} 个书源？无命中书源不会禁用。`,'确认禁用失效源',{type:'warning',confirmButtonText:'确认禁用',cancelButtonText:'取消'})
    if(!healthConfirming.value||disposed||sessionGeneration!==startedGen||getSession()?.user.id!==owner||getSessionGeneration()!==browserGen||page.value!==initialPage||filter.value!==initialFilter||loading.value||batchUpdating.value)return
    const current=healthFailures.value
    if(ids.length!==current.length||!ids.every(id=>current.includes(id))){healthNotice.value='书源状态已变化，请重新体检。';return}
    healthConfirming.value=false
    selectHealthFailures(ids)
    await updateSelection(false)
  }catch{ /* cancelled; no update */ }
  finally{if(sessionGeneration===startedGen)healthConfirming.value=false}
}
function sessionFingerprint(session: ReturnType<typeof getSession>) {
  if (!session) return ''
  return session.user.id + ':' + getSessionGeneration()
}
let activeSessionFingerprint = sessionFingerprint(getSession())
function onSessionChanged() {
  const next = getSession()
  const nextFingerprint = sessionFingerprint(next)
  if (nextFingerprint === activeSessionFingerprint) return
  activeSessionFingerprint = nextFingerprint
  sessionGeneration++
  resetHealth();healthOpen.value=false;healthKeyword.value='斗破'
  loadVersion++
  activeDeleteGen++
  activeUpdateGen++
  batchUpdating.value = false
  closeImportConfirmation()
  resetSourceImport()
  filter.value = ''; filterText.value = ''
  Object.assign(draft, { url: '', name: '', group: '默认', type: 0, enabled: true, enabledExplore: true, weight: 0, rules: '{}', header: '{}' })
  showCreate.value = false; showImport.value = false
  creating.value = false; exporting.value = false
  statusFilter.value = 'all'
  groupFilter.value = 'all'
  failureFilter.value = 'all'
  pageSort.value = 'default'
  sources.value = undefined
  loadedSessionGen = -1; loadedPage.value=undefined;loadedFilter.value=undefined
  loading.value = false
  deleting.value = false
  selecting.value = false
  selected.value = []
  toggling.clear()
  bulkStatus.value = ''
  bulkError.value = ''
  error.value = ''
  listError.value = ''
  manageError.value = ''
  manageNotice.value = ''
  page.value = 1
  if (next && !disposed) void load(true)
}
function sourceStatusLabel(source: Model<'Source'>) {
  if (source.book_source_type === 3) return '内置只读'
  return source.enabled ? '已启用' : '已禁用'
}
async function load(clearSelection = false) {
  if (disposed) return
  if (!getSession()) {
    sources.value = undefined
    listError.value = ''
    loadedSessionGen = -1; loadedPage.value=undefined;loadedFilter.value=undefined
    loading.value = false
    return
  }
  if (clearSelection) {
    selected.value = []
    bulkStatus.value = ''
    bulkError.value = ''
  }
  const startedGen = sessionGeneration
  const version = ++loadVersion
  const requestedPage = page.value, requestedFilter=filter.value
  listError.value = ''
  loading.value = true
  try {
    const result = await api.sources(requestedPage, requestedFilter)
    if (disposed || version !== loadVersion || sessionGeneration !== startedGen || requestedPage!==page.value || requestedFilter!==filter.value) return
    const lastPage = Math.max(1, Math.ceil(result.total / 100))
    if (requestedPage > lastPage) {
      page.value = lastPage
      await load(clearSelection)
      return
    }
    listError.value = ''
    if(pageReady.value) {
      const known=new Map((sources.value?.items??[]).map(row=>[row.id,row]))
      result.items=result.items.map(row=>{const old=known.get(row.id);return old&&old.version>row.version?old:row})
    }
    sources.value = result
    loadedSessionGen = startedGen;loadedPage.value=requestedPage;loadedFilter.value=requestedFilter
    const ids = new Set(selectable.value.map(source => source.id))
    selected.value = clearSelection ? [] : selected.value.filter(id => ids.has(id))
  } catch (e) {
    if (!disposed && version === loadVersion && sessionGeneration === startedGen) listError.value = errorText(e)
  } finally {
    if (!disposed && version === loadVersion && sessionGeneration === startedGen) loading.value = false
  }
}
function refreshList() { if (!batchUpdating.value && !healthBusy.value && !togglingAny.value) { resetHealth(); void load(true) } }
function applyFilter() {
  if (batchUpdating.value || healthBusy.value || togglingAny.value) return
  resetHealth(); selected.value = []
  page.value = 1
  filter.value = filterText.value.trim()
  void load()
}
function changePage() { if (!batchUpdating.value && !healthBusy.value && !togglingAny.value) { resetHealth(); selected.value = []; void load() } }
function toggleSelection() { if (!batchUpdating.value && !healthBusy.value) { selecting.value = !selecting.value; selected.value = [] } }
function cancelSelection() { if (!batchUpdating.value && !healthBusy.value) { selecting.value = false; selected.value = [] } }
function setSelected(id: string, checked: boolean) {
  if (batchUpdating.value || healthBusy.value || !selectable.value.some(source => source.id === id)) return
  selected.value = checked ? [...new Set([...selected.value, id])] : selected.value.filter(value => value !== id)
}
function selectAll() { if (!batchUpdating.value && !healthBusy.value) selected.value = allSelected.value ? [] : selectable.value.map(source => source.id) }
function selectFailedSources() {
  if (healthBusy.value || disposed || !getSession() || loadedSessionGen !== sessionGeneration || loading.value ||
      deleting.value || batchUpdating.value || togglingAny.value || !failedSelectionIds.value.length) return
  selecting.value = true
  selected.value = [...failedSelectionIds.value]
}
function domain(value: string) {
  try { return new URL(value).hostname } catch { return '' }
}
async function toggleSource(source: Model<'Source'>, enabled: boolean) {
  if (!pageReady.value || healthBusy.value || source.book_source_type === 3 || toggling.has(source.id) || deleting.value || batchUpdating.value || loading.value || loadedSessionGen !== sessionGeneration) return
  const startedGen = sessionGeneration
  toggling.add(source.id)
  manageError.value = ''
  try {
    const updated = await api.updateSource(source.id, { enabled, version: source.version })
    if (disposed || sessionGeneration !== startedGen || loadedSessionGen !== startedGen) return
    if (sources.value) sources.value.items = sources.value.items.map(row => row.id === source.id ? updated : row)
  } catch (e) {
    if (disposed || sessionGeneration !== startedGen) return
    manageError.value = errorText(e)
    await load()
  } finally {
    if (sessionGeneration === startedGen) toggling.delete(source.id)
  }
}
async function deleteSelection() {
  if (!pageReady.value || healthBusy.value || !selected.value.length || deleting.value || batchUpdating.value || togglingAny.value || loading.value || loadedSessionGen !== sessionGeneration) return
  const startedSession = getSession()
  if (!startedSession) {
    bulkError.value = errorText(new ApiError(401, 'unauthorized', null))
    return
  }
  const startedGen = sessionGeneration
  const myDeleteGen = ++activeDeleteGen
  const isBatchValid = () => {
    if (disposed || sessionGeneration !== startedGen || loadedSessionGen !== startedGen || activeDeleteGen !== myDeleteGen) return false
    const current = getSession()
    return Boolean(
      current &&
      current.user.id === startedSession.user.id,
    )
  }
  deleting.value = true
  bulkError.value = ''; bulkStatus.value = ''
  try {
    const targets = selectable.value.filter(source => selected.value.includes(source.id))
    try {
      await ElMessageBox.confirm(
        '将删除当前页选中的 ' + targets.length + ' 个书源（仅限当前可见页已勾选项）。使用这些书源的书籍可能需要重新选源。',
        '确认删除书源',
        { confirmButtonText: '确认删除', cancelButtonText: '取消', type: 'warning' },
      )
    } catch { return }
    if (!isBatchValid()) return
    let stopReason: 'aborted' | 'unauthorized' | undefined
    let stopError: unknown
    const { deleted, failed } = await deleteSelectedSources(targets, api.deleteSource, {
      shouldContinue: isBatchValid,
      onStop: (reason, err) => {
        stopReason = reason
        stopError = err
      },
    })
    if (disposed) return
    if (stopReason === 'unauthorized') {
      if (sessionGeneration === startedGen || !getSession()) {
        selected.value = failed.map(source => source.id)
        bulkError.value = errorText(stopError ?? new ApiError(401, 'unauthorized', null))
      }
      return
    }
    if (!isBatchValid()) return
    selected.value = failed.map(source => source.id)
    if (deleted) bulkStatus.value = '已删除 ' + deleted + ' 个书源'
    if (failed.length) bulkError.value = failed.length + ' 个书源删除失败，仍保持选中。'
    await load()
  } finally {
    if (!disposed && activeDeleteGen === myDeleteGen) deleting.value = false
  }
}
async function updateSelection(target: boolean) {
  if (!pageReady.value || healthBusy.value || !selected.value.length || deleting.value || batchUpdating.value || togglingAny.value || loading.value || loadedSessionGen !== sessionGeneration) return
  const owner = getSession()?.user.id
  if (!owner) return
  const startedGen = sessionGeneration, browserGen = getSessionGeneration(), myGen = ++activeUpdateGen
  const current = () => !disposed && activeUpdateGen === myGen && sessionGeneration === startedGen &&
    loadedSessionGen === startedGen && getSessionGeneration() === browserGen && getSession()?.user.id === owner
  const targets = selectable.value.filter(source => selected.value.includes(source.id))
  if (!targets.length) return
  batchUpdating.value = true; bulkStatus.value = ''; bulkError.value = ''
  let updated = 0, skipped = 0
  const failed: string[] = [], conflicts:string[]=[]
  try {
    for (const item of targets) {
      if (!current()) return
      if (item.enabled === target) { skipped++; continue }
      try {
        const result = await api.updateSource(item.id, { enabled: target, version: item.version })
        if (!current()) return
        if (result.id !== item.id) throw new Error('书源返回身份不一致')
        updated++
        if (sources.value) sources.value.items = sources.value.items.map(row => row.id === item.id ? result : row)
      } catch (e) {
        if (!current()) return
        if(e instanceof ApiError && e.status===409) conflicts.push(item.id);else failed.push(item.id)
        if (e instanceof ApiError && e.status === 401) {
          bulkError.value = errorText(e)
          return
        }
      }
    }
    if (!current()) return
    selected.value = failed
    bulkStatus.value = '已' + (target ? '启用' : '禁用') + ' ' + updated + ' 个（跳过 ' + skipped + ' 个已' + (target ? '启用' : '禁用') + '）'
    bulkError.value=[failed.length ? failed.length+' 个书源更新失败，当前可见失败项仍保持选中。':'',conflicts.length ? '部分书源已被修改（版本冲突），已取消勾选，请重新核对/体检后再操作。':''].filter(Boolean).join(' ')
    await load()
  } finally {
    if (!disposed && activeUpdateGen === myGen) batchUpdating.value = false
  }
}
async function chooseFile(event: Event) { const input = event.target as HTMLInputElement, file = input.files?.[0]; input.value = ''; if (file) await readFile(file) }
async function createOne() {
  if (healthBusy.value || creating.value || disposed || !getSession()) return
  const gen = sessionGeneration, browserGen = getSessionGeneration()
  const current = () => !disposed && gen === sessionGeneration && browserGen === getSessionGeneration()
  manageError.value = ''; manageNotice.value = ''
  let payload: Model<'SourceCreate'>
  try { payload = buildSourceCreate(draft) } catch (e) { if (current()) manageError.value = errorText(e); return }
  creating.value = true
  try {
    const created = await api.createSource(payload)
    if (!current()) return
    manageNotice.value = `已创建书源《${created.book_source_name}》`
    draft.url = ''; draft.name = ''; draft.group = '默认'; draft.rules = '{}'; draft.header = '{}'
    showCreate.value = false
    page.value = 1
    await load()
  } catch (e) { if (current()) manageError.value = errorText(e) }
  finally { if (current()) creating.value = false }
}
async function exportAll() {
  if (healthBusy.value || exporting.value || disposed || !getSession()) return
  const gen = sessionGeneration, browserGen = getSessionGeneration()
  const current = () => !disposed && gen === sessionGeneration && browserGen === getSessionGeneration()
  manageError.value = ''; manageNotice.value = ''; exporting.value = true
  try {
    const bundle = await exportSourcesBundle()
    if (!current()) return
    const blob = new Blob([bundle.json], { type: 'application/json;charset=utf-8' })
    const href = URL.createObjectURL(blob)
    const link = document.createElement('a')
    link.href = href; link.download = bundle.filename
    try { document.body.append(link); if (current()) link.click() }
    finally { link.remove(); setTimeout(() => URL.revokeObjectURL(href), 1000) }
    if (current()) manageNotice.value = `已导出 ${bundle.count} 个书源`
  } catch (e) { if (current()) manageError.value = errorText(e) }
  finally { if (current()) exporting.value = false }
}
onMounted(() => {
  activeSessionFingerprint = sessionFingerprint(getSession())
  sessionEvents.addEventListener('change', onSessionChanged)
  if (getSession()) void load()
})
onBeforeUnmount(() => {
  disposed = true
  resetHealth()
  closeImportConfirmation()
  sessionGeneration++
  loadVersion++
  activeDeleteGen++
  activeUpdateGen++
  sessionEvents.removeEventListener('change', onSessionChanged)
})
</script>
<template>
  <main class="page-width settings-density admin-page"><div class="page-heading"><div><h1>我的书源</h1></div></div><ElAlert v-if="error" :title="error" type="error" :closable="false" /><ElAlert v-if="listError" :title="listError" type="error" :closable="false" /><ElAlert v-if="manageError" :title="manageError" type="error" :closable="false" /><ElAlert v-if="manageNotice" :title="manageNotice" type="success" closable @close="manageNotice = ''" />
    <section class="surface">
      <div class="section-heading source-list-heading">
        <h2>书源列表 <small class="muted">{{ sources?.total ?? 0 }} 个</small></h2>
        <div class="button-row source-tools">
          <ElButton :disabled="healthBusy || deleting || batchUpdating" @click="toggleSelection">{{ selecting ? '退出多选' : '多选' }}</ElButton>
          <ElButton :disabled="healthBusy" :loading="exporting" @click="exportAll">导出 JSON</ElButton>
          <ElButton :disabled="healthBusy || deleting || batchUpdating || togglingAny" @click="refreshList">刷新</ElButton>
          <ElButton :aria-expanded="healthOpen" aria-controls="source-health-panel" :disabled="!pageReady || healthBusy || selecting || deleting || batchUpdating || loading" @click="healthOpen=!healthOpen">健康体检</ElButton>
        </div>
      </div>
      <section v-if="healthOpen" id="source-health-panel" class="source-health-panel" aria-label="书源健康体检">
        <p class="muted">仅体检当前页 {{ healthTargets.length }} 个已启用非内置书源；无命中不代表失效。</p>
        <div class="source-health-tools">
          <label>探测关键词 <input v-model="healthKeyword" aria-label="体检关键词" maxlength="100" :disabled="healthBusy" /></label>
          <ElButton v-if="healthRunning" @click="resetHealth('已停止体检，未生成可禁用清单。')">停止体检</ElButton>
          <ElButton v-else :disabled="healthStartBlocked || !healthKeyword.trim()" @click="startHealthCheck">开始体检</ElButton>
        </div>
        <p v-if="healthRunning" role="status">已探测 {{ healthSearched }} / {{ healthTotal }} 个书源 · 命中 {{ healthMatched }} 个</p>
        <p v-if="healthNotice" role="status">{{ healthNotice }}</p>
        <template v-if="healthRows.length">
          <p role="status">正常 {{ healthCounts.hit }} 个 · 无命中 {{ healthCounts.nohit }} 个 · 失效 {{ healthCounts.failed }} 个</p>
          <ul v-if="healthReasonCounts.length"><li v-for="item in healthReasonCounts" :key="item.reason">{{ item.reason }}：{{ item.count }} 个</li></ul>
          <div class="source-health-tools">
            <ElButton :disabled="healthBusy || loading || deleting || batchUpdating || togglingAny || !healthFailures.length" @click="selectHealthFailures()">选中失效源（{{ healthFailures.length }} 个）</ElButton>
            <ElButton type="danger" :disabled="healthBusy || loading || deleting || batchUpdating || togglingAny || !healthFailures.length" @click="disableHealthFailures">一键禁用失效源（{{ healthFailures.length }} 个）</ElButton>
          </div>
        </template>
      </section>
      <form class="search-row source-filter" @submit.prevent="applyFilter">
        <ElInput v-model="filterText" aria-label="筛选书源" placeholder="按书源名称或网址筛选" maxlength="100" clearable :disabled="healthBusy || deleting || batchUpdating" @clear="applyFilter" />
        <ElButton native-type="submit" :loading="loading" :disabled="healthBusy || deleting || batchUpdating">筛选</ElButton>
      </form>
      <details class="source-filter-panel">
        <summary>{{ activePageFilters ? '筛选与排序（已启用 ' + activePageFilters + ' 项）' : '筛选与排序（当前页）' }}</summary>
        <p class="source-page-scope muted">以下筛选、排序及勾选仅作用于当前已加载页（每页最多 100 个）。</p>
        <div class="source-page-filters">
          <label class="source-status-filter">状态
            <select v-model="statusFilter" aria-label="当前页书源状态" :disabled="healthBusy || deleting || batchUpdating || loading">
              <option value="all">全部</option><option value="enabled">已启用</option><option value="disabled">已禁用</option>
            </select>
          </label>
          <label class="source-status-filter">分组
            <select v-model="groupFilter" aria-label="当前页书源分组" :disabled="healthBusy || deleting || batchUpdating || loading">
              <option value="all">全部分组</option>
              <option v-for="group in groupOptions" :key="group.value" :value="group.value">{{ group.label }}</option>
            </select>
          </label>
          <label class="source-status-filter">失败次数
            <select v-model="failureFilter" aria-label="当前页失败筛选" :disabled="healthBusy || deleting || batchUpdating || loading">
              <option value="all">全部</option><option value="failing">仅失败</option><option value="repeated">多次失败（≥3）</option>
            </select>
          </label>
          <label class="source-status-filter">排序
            <select v-model="pageSort" aria-label="当前页书源排序" :disabled="healthBusy || deleting || batchUpdating || loading">
              <option value="default">默认顺序</option><option value="failures_desc">失败最多</option><option value="weight_desc">权重最高</option>
            </select>
          </label>
          <div class="source-tools">
            <ElButton :disabled="healthBusy || !failedSelectionIds.length || loading || togglingAny || deleting || batchUpdating" @click="selectFailedSources">选中本页失败源</ElButton>
          </div>
        </div>
      </details>
      <div v-if="selecting" class="selection-bar">
        <p class="selection-summary muted" role="status">已选 {{ selected.length }} / 本页可选 {{ selectable.length }} 个（仅当前页）</p>
        <div class="button-row source-tools">
          <ElButton :disabled="healthBusy || !selectable.length || loading || deleting || batchUpdating" @click="selectAll">{{ allSelected ? '取消全选' : '全选本页' }}</ElButton>
          <ElButton :disabled="healthBusy || deleting || batchUpdating" @click="cancelSelection">取消选择</ElButton>
          <ElButton :disabled="healthBusy || !selected.length || loading || togglingAny || deleting || batchUpdating" @click="updateSelection(true)">批量启用</ElButton>
          <ElButton :disabled="healthBusy || !selected.length || loading || togglingAny || deleting || batchUpdating" @click="updateSelection(false)">批量禁用</ElButton>
          <ElButton type="danger" :disabled="healthBusy || !selected.length || loading || togglingAny || deleting || batchUpdating" :loading="deleting" @click="deleteSelection">删除所选 ({{ selected.length }})</ElButton>
        </div>
      </div>
      <p v-if="!loading && !visibleSources.length" class="muted">没有匹配的书源。</p>
      <p v-if="batchUpdating" role="status">正在逐条更新书源…</p>
      <p v-if="bulkStatus" role="status">{{ bulkStatus }}</p>
      <p v-if="bulkError" class="error-note" role="alert">{{ bulkError }}</p>
      <ul class="source-list" aria-label="书源列表" :aria-busy="loading || batchUpdating">
        <li v-for="source in visibleSources" :key="source.id" class="source-row">
          <div class="source-main">
            <ElCheckbox v-if="selecting" class="source-check" :model-value="selected.includes(source.id)" @change="setSelected(source.id, $event === true)" :aria-label="'选择 ' + source.book_source_name" :disabled="healthBusy || source.book_source_type === 3 || loading || deleting || batchUpdating" />
            <div class="source-copy">
              <div class="source-headline">
                <strong class="source-name" :title="source.book_source_name">{{ source.book_source_name }}</strong>
                <span class="source-status" :class="{ enabled: source.enabled && source.book_source_type !== 3, builtin: source.book_source_type === 3 }">{{ sourceStatusLabel(source) }}</span>
                <span v-if="healthById.has(source.id)" class="source-health-status" :class="healthById.get(source.id)?.status">{{ healthById.get(source.id)?.status==='hit'?'正常':healthById.get(source.id)?.status==='nohit'?'无命中':healthById.get(source.id)?.reason }}</span>
                <span v-if="sourceFailureCount(source) > 0" class="source-failures">失败 {{ sourceFailureCount(source) }} 次</span>
              </div>
              <small class="source-meta" :title="source.book_source_url">{{ [domain(source.book_source_url), source.book_source_group].filter(Boolean).join(' · ') || '未分组' }}</small>
            </div>
          </div>
          <div class="source-actions">
            <ElSwitch :model-value="source.enabled" :aria-label="'启用 ' + source.book_source_name" :loading="isToggling(source.id)" :disabled="healthBusy || source.book_source_type === 3 || deleting || batchUpdating" @change="toggleSource(source, $event === true)" />
            <ElButton size="small" :disabled="healthBusy || source.book_source_type === 3 || deleting || batchUpdating" @click="editSource(source.id)">编辑</ElButton>
          </div>
        </li>
      </ul>
      <ElPagination v-if="sources && sources.total > 100" v-model:current-page="page" :disabled="healthBusy || deleting || batchUpdating || togglingAny" :page-size="100" :total="sources.total" layout="prev, pager, next" @current-change="changePage" />
    </section>
    <section class="surface"><div class="section-heading"><h2>导入书源</h2><ElButton :aria-expanded="showImport" aria-controls="source-import-body" :disabled="healthBusy || busy" @click="showImport = !showImport">{{ showImport ? '收起导入' : '展开导入' }}</ElButton></div>
      <div id="source-import-body" v-show="showImport"><label class="file-button secondary">选择 JSON 文件<input aria-label="选择书源文件" type="file" accept=".json,application/json" :disabled="healthBusy || busy" @change="chooseFile"></label>
      <div class="search-row"><ElInput v-model="sourceUrl" :disabled="healthBusy || busy" aria-label="在线书源网址" placeholder="粘贴在线书源网址（http/https），直接抓取导入" clearable /><ElButton :disabled="healthBusy || !canPreviewUrl" :loading="busy" @click="importUrl(true)">网址预检</ElButton><ElButton type="primary" :disabled="healthBusy || !canCommitUrl" :loading="busy" @click="importUrl(false)">导入在线书源</ElButton></div>
      <p v-if="fileLabel" role="status">已加载文件：{{ fileLabel }}，可预检后导入。</p><ElInput v-model="text" :disabled="healthBusy || busy" type="textarea" :rows="5" aria-label="书源 JSON" placeholder="粘贴 Legado 书源 JSON 数组或选择文件" /><div class="button-row"><ElButton :disabled="healthBusy || !canPreview" :loading="busy" @click="importText(true)">预检</ElButton><ElButton type="primary" :disabled="healthBusy || !canCommitText" @click="importText(false)">确认导入</ElButton></div>
      <p v-if="dryRun" role="status">预检：可导入 {{ dryRun.imported }}，跳过 {{ dryRun.skipped }}，失败 {{ dryRun.failed.length }}。确认后才会保存。</p>
      <p v-if="result" role="status">已导入 {{ result.imported }}，跳过 {{ result.skipped }}，失败 {{ result.failed.length }}。</p>
      <p v-if="result && (result.overwritten_count ?? result.updated) > 0" class="muted">覆盖更新 {{ result.overwritten_count ?? result.updated }} 条。</p>
      <p v-for="failure in (dryRun ?? result)?.failed" :key="failure.index" class="error-note">第 {{ failure.index + 1 }} 条：{{ failure.reason }}</p>
      </div>
    </section>
    <section class="surface"><div class="section-heading"><h2>新建书源</h2><ElButton @click="showCreate = !showCreate">{{ showCreate ? '收起表单' : '新建单个书源' }}</ElButton></div>
      <ElForm v-if="showCreate" label-position="top" :disabled="creating" @submit.prevent="createOne">
        <ElFormItem label="书源地址"><ElInput v-model="draft.url" aria-label="新建书源地址" placeholder="https://example.com" /></ElFormItem>
        <ElFormItem label="书源名称"><ElInput v-model="draft.name" aria-label="新建书源名称" maxlength="128" /></ElFormItem>
        <ElFormItem label="分组"><ElInput v-model="draft.group" aria-label="新建书源分组" maxlength="64" /></ElFormItem>
        <ElFormItem label="类型"><ElSelect v-model="draft.type" aria-label="新建书源类型"><ElOption :value="0" label="文本 (0)" /><ElOption :value="1" label="音频 (1)" /><ElOption :value="2" label="图片 (2)" /></ElSelect></ElFormItem>
        <ElFormItem label="权重"><ElInputNumber v-model="draft.weight" aria-label="新建书源权重" :step="1" /></ElFormItem>
        <ElFormItem label="启用"><ElSwitch v-model="draft.enabled" aria-label="新建启用书源" /></ElFormItem>
        <ElFormItem label="解析规则 JSON"><ElInput v-model="draft.rules" aria-label="新建书源规则 JSON" type="textarea" :rows="4" /></ElFormItem>
        <ElFormItem label="请求头 JSON"><ElInput v-model="draft.header" aria-label="新建书源请求头 JSON" type="textarea" :rows="2" /></ElFormItem>
        <ElButton type="primary" native-type="submit" :loading="creating">创建书源</ElButton>
      </ElForm>
    </section>
  </main>
</template>
<style scoped>
:deep(.el-alert) { margin-bottom: 16px; }
.source-filter { margin: 8px 0; }
.source-filter :deep(.el-input__wrapper) { border-radius: var(--radius-control); min-height: 32px; }
.source-filter :deep(.el-input__inner) { font-size: 14px; }
.selection-bar { display: flex; flex-direction: column; gap: 6px; padding: 10px 12px; margin: 8px 0 12px; border: 1px solid var(--paper-border); border-radius: var(--radius-control); background: var(--paper-surface); }
.selection-summary { margin: 0; font-size: 13px; }
.source-tools { gap: 6px; margin: 4px 0; }
.source-tools :deep(.el-button + .el-button) { margin-left: 0; }
.admin-page :deep(.el-button) {
  min-height: 28px;
  height: auto;
  padding: 4px 10px;
  font-size: 12px;
  line-height: 1.25;
  border-radius: var(--radius-control);
}
.source-list { margin: 0; padding: 0; list-style: none; }
.source-row { display: flex; align-items: center; justify-content: space-between; gap: 10px; min-height: 54px; padding: 8px 0; border-bottom: 1px solid #e3e5dc; }
.source-main { display: flex; align-items: flex-start; gap: 10px; flex: 1 1 0; min-width: 0; }
.source-check { flex-shrink: 0; padding-top: 2px; }
.source-copy { display: flex; flex-direction: column; gap: 3px; flex: 1 1 0; min-width: 0; }
.source-headline { display: flex; align-items: baseline; flex-wrap: wrap; gap: 6px 8px; min-width: 0; }
.source-name { font-size: 14px; line-height: 1.35; overflow-wrap: anywhere; }
.source-status { flex-shrink: 0; padding: 1px 6px; border-radius: 999px; font-size: 11px; line-height: 1.45; background: #e9ece7; color: #556358; }
.source-status.enabled { background: #e3f1e8; color: #24573d; }
.source-status.builtin { background: #efe9dc; color: #6e5938; }
.source-meta { color: #657569; font-size: 12px; line-height: 1.35; overflow-wrap: anywhere; }
.source-actions { display: flex; gap: 8px; align-items: center; flex-shrink: 0; }

.source-filter-panel { min-width: 0; max-width: 100%; }
.source-filter-panel > summary { min-height: 30px; align-content: center; cursor: pointer; overflow-wrap: anywhere; color: #315d4d; font-size: 13px; }
.source-filter-panel > summary:focus-visible { outline: 2px solid #315d4d; outline-offset: 2px; }
.source-page-scope { margin: 6px 0 0; font-size: 12px; }
.source-page-filters { display: flex; flex-wrap: wrap; align-items: center; gap: 6px 10px; margin: 6px 0; min-width: 0; }
.source-status-filter { display: flex; align-items: center; flex-wrap: wrap; gap: 6px; min-width: 0; max-width: 100%; font-size: 12px; }
.source-status-filter select { min-height: 30px; font: inherit; min-width: 0; max-width: 100%; padding: 2px 8px; border: 1px solid var(--btn-border); border-radius: var(--radius-control); background: var(--paper-surface); color: var(--btn-ink); }
.source-page-filters .source-tools { max-width: 100%; }
.source-page-filters .source-tools :deep(.el-button) { max-width: 100%; white-space: normal; }
.source-failures { padding: 1px 6px; border-radius: 999px; font-size: 11px; line-height: 1.45; background: #f6e8d9; color: #805028; }
@media (max-width: 650px) {
  .admin-page { gap: 8px; }
  .source-list-heading { gap: 4px; }
  .source-list-heading > .source-tools { flex-wrap: wrap; gap: 6px; margin: 2px 0; }
  .source-tools :deep(.el-button), .source-actions :deep(.el-button), .source-filter :deep(.el-button) {
    min-height: 28px; min-width: auto; padding: 3px 10px; font-size: 12px; line-height: 1.25;
  }
  .source-filter { margin: 6px 0; gap: 6px; }
  .source-filter :deep(.el-input) { flex: 1 1 0; min-width: 0; }
  .source-filter :deep(.el-input__wrapper) { min-height: 32px; }
  .source-filter :deep(.el-input__inner) { font-size: 14px; }
  .source-page-scope { font-size: 12px; line-height: 1.4; }
  .source-page-filters { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 6px 8px; }
  .source-status-filter { display: grid; align-items: start; gap: 2px; font-size: 12px; }
  .source-status-filter select { width: 100%; min-height: 30px; font-size: 12px; }
  .source-page-filters > .source-tools { grid-column: 1 / -1; margin: 0; }
  .source-row { gap: 8px; padding: 7px 0; min-height: 48px; }
  .source-main { align-items: center; gap: 6px; }
  .source-check { min-width: 28px; min-height: 28px; display: inline-flex; align-items: center; margin: 0; }
  .source-copy { gap: 2px; }
  .source-headline { gap: 3px 5px; }
  .source-name, .source-meta { max-width: 100%; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
  .source-name { font-size: 13.5px; }
  .source-meta { font-size: 11.5px; }
  .source-actions { flex-shrink: 0; align-items: center; gap: 6px; }
  .source-actions :deep(.el-switch) { min-height: 28px; }
}

 .source-health-panel { border:1px solid var(--paper-border); border-radius:var(--radius-control); background:var(--paper-surface); padding:10px; margin:8px 0; min-width:0; overflow-wrap:anywhere; }
.source-health-panel p { margin:6px 0; font-size:13px; }
.source-health-tools { display:flex; align-items:center; flex-wrap:wrap; gap:8px; }
.source-health-tools label { display:flex; flex-wrap:wrap; gap:6px; align-items:center; min-width:0; max-width:100%; }
.source-health-tools input { min-width:0; width:10em; max-width:100%; min-height:var(--settings-control); border:1px solid var(--btn-border); border-radius:var(--radius-control); padding:6px; color:var(--ink-primary); background:var(--paper-surface); }
.source-health-tools :deep(.el-button) { margin:0; }
.source-health-status { border-radius:6px; font-size:11px; padding:2px 4px; color:#4b5a51; background:#edf1ec; }
.source-health-status.hit { color:#23553b; background:#dcece0; }
.source-health-status.failed { color:#8a3429; background:#fbe9e5; }
</style>
