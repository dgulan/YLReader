<script setup lang="ts">
import 'element-plus/dist/index.css'
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { ElAlert, ElButton, ElForm, ElFormItem, ElInputNumber, ElSelectV2, ElProgress, ElMessageBox } from 'element-plus'
import { api } from '@/api/reader'
import { errorText, getSession, getSessionGeneration, sessionEvents, type Model } from '@/api/client'
import { cacheRequest, jobLabels, useCacheTask } from './cacheTask'
const route = useRoute(), bookId = computed(() => String(route.params.bookId))
const selectedJob = computed(() => {
  if (!Object.hasOwn(route.query, 'jobId')) return undefined
  return typeof route.query.jobId === 'string' ? route.query.jobId : ''
})
const tracker = useCacheTask(bookId, selectedJob)
const { job, busy, active, error, notice, missing, confirmed, unavailable, blocksSubmit } = tracker
const book = ref<Model<'Book'>>(), mappings = ref<Model<'BookSourceMapping'>[]>([]), source = ref(''), total = ref(0), first = ref<number | undefined>(1), last = ref<number | undefined>(1), loading = ref(false), directoryLoading = ref(false), problem = ref('')
const formDisabled = computed(() => loading.value || busy.value || blocksSubmit.value)
const recovering = computed(() => selectedJob.value !== undefined || (!book.value && !loading.value))
const chapterScope = computed(() => {
  if (directoryLoading.value || total.value <= 0) return null
  const start=first.value, end=last.value
  if (start == null || end == null || !Number.isInteger(start) || !Number.isInteger(end) ||
      start < 1 || end < 1 || start > total.value || end > total.value) {
    return {text: '请输入有效的起始章和结束章（1–' + total.value + '）。', invalid:true}
  }
  if (start > end) return {text:'起始章不能大于结束章。', invalid:true}
  return {text:'将缓存第 ' + start + '–' + end + ' 章，共 ' + (end - start + 1) + ' 章。', invalid:false}
})
const submitBlockedReason = computed(() => {
  if (loading.value || !blocksSubmit.value) return ''
  if (active.value) return '当前已有进行中的缓存任务，完成后或取消后可提交新任务。'
  if (unavailable.value) return '本机任务状态暂不可用，请刷新页面或重新打开任务页后再试。'
  return '当前任务状态待核实，请先刷新任务状态。'
})

let session = getSessionGeneration()
let generation = 0, directoryGeneration = 0
const options = computed(() => {
  const bySource = new Map<string, { value: string; label: string }>()
  for (const mapping of mappings.value) {
    if (!bySource.has(mapping.source_id)) bySource.set(mapping.source_id, { value: mapping.source_id, label: mapping.source_name || mapping.book_url })
  }
  return [...bySource.values()]
})
const sourceName = computed(() => mappings.value.find(m => m.source_id === job.value?.target_source_id)?.source_name || job.value?.target_source_id || '未知书源')
async function directory() {
  if (!book.value || recovering.value || !source.value) return
  const token = ++directoryGeneration, id = bookId.value, target = source.value
  const sessionAtStart = getSessionGeneration()
  const current = () => token === directoryGeneration && sessionAtStart === getSessionGeneration()
  total.value = 0; problem.value = ''; directoryLoading.value = true
  try { const toc = await api.chapters(id, false, target); if (!current()) return; total.value = toc.total; first.value = 1; last.value = toc.total; if (!toc.total) problem.value = '目标书源没有可读章节，请先同步目录' }
  catch (e) { if (current()) problem.value = errorText(e) }
  finally { if (current()) directoryLoading.value = false }
}
async function boot() {
  const token = ++generation, id = bookId.value, sessionAtStart = getSessionGeneration()
  const owner = getSession()?.user.id
  directoryGeneration++; directoryLoading.value = false; book.value = undefined
  mappings.value = []; source.value = ''; total.value = 0; problem.value = ''; loading.value = Boolean(owner)
  const current = () => token === generation && sessionAtStart === getSessionGeneration() && getSession()?.user.id === owner
  if (!owner) return
  void tracker.load()
  try {
    const value = await api.book(id)
    if (!current()) return
    book.value = value
    if (value.book_type === 'local' || selectedJob.value !== undefined) return
    const list = await api.mappings(id)
    if (!current()) return
    mappings.value = list
    source.value = list.find(m => m.source_id === value.active_source_id)?.source_id || list[0]?.source_id || ''
    if (source.value) await directory()
  } catch (e) {
    if (current()) problem.value = errorText(e)
  } finally {
    if (current()) loading.value = false
  }
}
async function submit() { if (recovering.value || !book.value || book.value.book_type === 'local') return; try { const request = cacheRequest(first.value ?? NaN, last.value ?? NaN, total.value, source.value); problem.value = ''; await tracker.submit(request) } catch (e) { problem.value = errorText(e) } }
let confirming = false
async function cancel() {
  if (confirming) return
  const cancelConfirmedJob = tracker.prepareCancel()
  if (!cancelConfirmedJob) return
  confirming = true
  try {
    await ElMessageBox.confirm('取消剩余章节的缓存？已完成的服务端缓存将保留。', '取消缓存任务', { confirmButtonText: '确认取消任务', cancelButtonText: '继续缓存', type: 'warning' })
    await cancelConfirmedJob()
  } catch { /* Canceled. */ }
  finally { confirming = false }
}
function sessionChanged() {
  const next = getSessionGeneration()
  if (session === next) return
  session = next
  void boot()
}
watch([bookId, selectedJob], boot, { immediate: true })
sessionEvents.addEventListener('change', sessionChanged)
onBeforeUnmount(() => {
  sessionEvents.removeEventListener('change', sessionChanged)
  generation++; directoryGeneration++; tracker.stop()
})
</script>
<template>
  <main class="page-width settings-density"><RouterLink to="/bookshelf" class="muted">← 返回书架</RouterLink><div class="page-heading"><div><h1>后台缓存<span class="heading-dot">.</span></h1><p>{{ book?.name || (loading ? '正在打开书籍…' : '书籍已删除或当前不可用') }}</p><p class="muted">将在线章节预热到服务端，便于后续读取。此操作不会把整本书下载到浏览器，离线阅读仍使用已打开章节的本机缓存。</p><p v-if="book && selectedJob !== undefined" class="muted">当前仅查看指定缓存任务，新建任务表单已隐藏。</p></div></div>
    <ElAlert v-if="problem || error" :title="problem || error" type="error" :closable="false" /><ElAlert v-if="notice" :title="notice" type="info" :closable="false" />
    <section v-if="book && !recovering" class="surface"><h2>新建缓存任务</h2><p v-if="book?.book_type === 'local'">本地书无需后台网络缓存，可直接阅读。</p><template v-else><ElForm label-position="top" :disabled="formDisabled"><ElFormItem label="目标书源"><ElSelectV2 v-model="source" aria-label="缓存书源" :options="options" :disabled="formDisabled || directoryLoading" @change="directory" /></ElFormItem><p v-if="!loading && !options.length">没有已绑定的在线书源，请先从书源搜索并加入本书。</p><p class="muted">{{ directoryLoading ? '正在读取目标目录…' : `目标目录 ${total} 章，以下章节编号从 1 开始。` }}</p><ElFormItem label="起始章"><ElInputNumber v-model="first" aria-label="缓存起始章" :disabled="formDisabled || directoryLoading" :min="1" :max="Math.max(1,total)" :precision="0" /></ElFormItem><ElFormItem label="结束章"><ElInputNumber v-model="last" aria-label="缓存结束章" :disabled="formDisabled || directoryLoading" :min="1" :max="Math.max(1,total)" :precision="0" /></ElFormItem><p v-if="chapterScope" :class="chapterScope.invalid ? 'error-note' : 'muted'">{{ chapterScope.text }}</p><p v-if="submitBlockedReason" class="muted" role="status">{{ submitBlockedReason }}</p><ElButton type="primary" :disabled="formDisabled || !total || directoryLoading || !book" :loading="busy" @click="submit">提交后台缓存</ElButton></ElForm><ElButton :disabled="!source || loading || directoryLoading || busy" @click="directory">重新读取目标目录</ElButton></template></section>
    <section class="surface" aria-label="缓存任务状态"><div class="section-heading"><h2>本机最近任务</h2><ElButton :disabled="!job || busy" @click="tracker.refresh">刷新任务</ElButton></div><p class="muted">保留本账户在此设备为本书提交的最近一次任务。页面关闭后服务端任务仍会继续；返回页面时读取最新状态。</p><template v-if="job"><p v-if="busy" class="muted" role="status">正在同步任务状态…</p><p class="job-id">任务编号：{{ job.id }}</p><p>书源：{{ sourceName }}</p><p role="status">{{ missing ? '任务记录不可用' : confirmed ? jobLabels[job.status] : '状态待核实（本机快照）' }}</p><ElProgress :percentage="Math.max(0,Math.min(100,job.progress))" /><p v-if="job.error_code || job.error_message" class="error-note">{{ job.error_code }} {{ job.error_message }}</p><p v-if="job.result">成功 {{ job.result.succeeded ?? '—' }} / {{ job.result.total ?? '—' }} 章；已尝试 {{ job.result.attempted ?? '—' }} 章</p><ElButton v-if="active" :disabled="busy" type="danger" plain @click="cancel">取消缓存任务</ElButton></template><p v-else-if="busy" class="muted" role="status">正在读取任务状态…</p><p v-else-if="unavailable" role="status">本机任务记录暂不可用。</p><p v-else>本机尚无任务记录。</p></section>
  </main>
</template>
<style scoped>
.el-select-v2 { width: min(100%,480px); }h2 { font-size: 18px; font-weight: 500; }.job-id { overflow-wrap: anywhere; font-size: 13px; }.el-form { margin-bottom: 16px; }.error-note { overflow-wrap: anywhere; }
:deep(.el-alert) { margin-bottom: 16px; }
</style>
