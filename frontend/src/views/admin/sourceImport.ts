import { computed, onScopeDispose, ref, watch } from 'vue'
import { api, sourceImportBody } from '@/api/reader'
import { ApiError, errorText, getSession, getSessionGeneration, type Model } from '@/api/client'

// input has already passed JSON.parse. Slice validated top-level records
// so the overwrite subset keeps original number tokens and other raw fields.
function originalImportRows(input: string, array: boolean): string[] {
  const value = input.trim()
  if (!array) return [value]
  const body = value.slice(1, -1)
  const rows: string[] = []
  let quoted = false, depth = 0, start = 0
  for (let i = 0; i < body.length; i++) {
    const ch = body[i]
    if (quoted) {
      if (ch === '\\') i++
      else if (ch === '"') quoted = false
    } else if (ch === '"') {
      quoted = true
    } else if (ch === '[' || ch === '{') {
      depth++
    } else if (ch === ']' || ch === '}') {
      depth--
    } else if (ch === ',' && depth === 0) {
      rows.push(body.slice(start, i).trim())
      start = i + 1
    }
  }
  const tail = body.slice(start).trim()
  if (tail) rows.push(tail)
  return rows
}

function checkImportSize(data: string, preview: boolean, mode: 'skip' | 'overwrite'): void {
  if (new TextEncoder().encode(sourceImportBody(data, preview, mode)).byteLength > 32 * 1024 * 1024) throw new Error('书源内容编码后超出 32 MiB 上传上限，请分批导入')
}

export function useSourceImport(reload: () => Promise<void>, confirmOverwrite: (report: Model<'ImportResult'>) => Promise<boolean> = async () => false) {
  const text = ref(''), sourceUrl = ref(''), fileLabel = ref(''), error = ref(''), busy = ref(false)
  const dryRun = ref<Model<'ImportResult'>>(), result = ref<Model<'ImportResult'>>()
  const dryRunMode = ref<'text' | 'url' | ''>('')
  let payload = '', revision = 0, activity = 0, disposed = false
  const canPreview = computed(() => Boolean(fileLabel.value || text.value.trim()) && !busy.value)
  const canPreviewUrl = computed(() => /^https?:\/\/\S+$/i.test(sourceUrl.value.trim()) && !busy.value)
  const canCommitText = computed(() => canPreview.value && Boolean(dryRun.value) && dryRunMode.value === 'text')
  const canCommitUrl = computed(() => Boolean(dryRun.value && dryRunMode.value === 'url') && !busy.value)
  watch(text, () => { revision++; payload = ''; fileLabel.value = ''; dryRun.value = undefined; dryRunMode.value = ''; result.value = undefined }, { flush: 'sync' })
  watch(sourceUrl, () => { revision++; dryRun.value = undefined; dryRunMode.value = ''; result.value = undefined }, { flush: 'sync' })
  function reset() {
    revision++; activity++; payload = ''
    text.value = ''; sourceUrl.value = ''; fileLabel.value = ''; error.value = ''; busy.value = false
    dryRun.value = undefined; dryRunMode.value = ''; result.value = undefined
  }
  onScopeDispose(() => { disposed = true; revision++; activity++; payload = '' })
  async function readFile(file: Pick<File, 'name' | 'size' | 'text'>) {
    const token = ++activity
    revision++
    busy.value = false
    dryRun.value = undefined; dryRunMode.value = ''; result.value = undefined; payload = ''; fileLabel.value = ''; text.value = ''; error.value = ''
    // Clearing text can advance the revision through its synchronous watcher.
    const at = revision
    if (file.size > 32 * 1024 * 1024) { error.value = '书源文件不能超过 32 MiB'; return }
    busy.value = true
    try {
      const value = await file.text()
      if (disposed || at !== revision) return
      checkImportSize(value, false, 'skip')
      if (file.size > 512 * 1024 || value.length > 512 * 1024) { payload = value; fileLabel.value = `${file.name}（${(file.size / 1024 / 1024).toFixed(2)} MiB）` }
      else text.value = value
    } catch (e) { if (!disposed && at === revision) error.value = e instanceof Error && e.message.includes('32 MiB') ? e.message : '无法读取书源文件，请重新选择' }
    finally { if (!disposed && token === activity) busy.value = false }
  }
  async function importText(preview: boolean) {
    const owner = getSession()?.user.id, gen = getSessionGeneration(), input = fileLabel.value ? payload : text.value, at = revision
    if (!owner || busy.value || !input.trim() || (!preview && !canCommitText.value)) return
    const token = ++activity
    const valid = () => !disposed && revision === at && gen === getSessionGeneration() && getSession()?.user.id === owner
    busy.value = true; error.value = ''
    try {
      checkImportSize(input, preview, 'skip')
      const original: unknown = JSON.parse(input)
      let report = await api.importSources(input, preview, 'skip')
      if (!valid()) return
      if (preview) { dryRun.value = report; dryRunMode.value = 'text'; return }
      result.value = report; dryRun.value = undefined; dryRunMode.value = ''
      const duplicates = report.duplicates ?? []
      if (report.duplicate_count && duplicates.length && await confirmOverwrite(report) && valid()) {
        const urls = new Set(duplicates.map(item => item.book_source_url))
        const rows: unknown[] = Array.isArray(original) ? original : [original]
        const selected = rows.map((row, index) => ({ row, index })).filter(({ row }) => {
          if (!row || typeof row !== 'object' || !('bookSourceUrl' in row) || typeof row.bookSourceUrl !== 'string') return false
          return urls.delete(row.bookSourceUrl)
        })
        if (selected.length) {
          const rawRows = originalImportRows(input, Array.isArray(original))
          if (rawRows.length !== rows.length) throw new Error('无法确认原始导入条目，未执行覆盖')
          const subset = '[' + selected.map(entry => rawRows[entry.index]).join(',') + ']'
          checkImportSize(subset, false, 'overwrite')
          const updated = await api.importSources(subset, false, 'overwrite')
          if (!valid()) return
          report = {
            ...updated, imported: report.imported + updated.imported,
            skipped: report.skipped - selected.length + updated.skipped,
            failed: [...report.failed, ...updated.failed.map(failure => ({ ...failure, index: selected[failure.index]?.index ?? failure.index }))],
            imported_count: (report.imported_count ?? report.imported) + (updated.imported_count ?? updated.imported),
          }
          result.value = report
        }
      }
    } catch (e) { if (valid()) error.value = e instanceof SyntaxError ? 'JSON 格式不正确，请检查文件内容' : errorText(e) }
    finally {
      try { if (!preview && valid() && result.value) await reload() }
      finally { if (!disposed && token === activity) busy.value = false }
    }
  }
  async function importUrl(preview: boolean) {
    const owner = getSession()?.user.id, gen = getSessionGeneration(), target = sourceUrl.value.trim(), at = revision
    if (!owner || busy.value || !/^https?:\/\/\S+$/i.test(target) || (!preview && (!dryRun.value || dryRunMode.value !== 'url'))) return
    const token = ++activity
    const valid = () => !disposed && revision === at && gen === getSessionGeneration() && getSession()?.user.id === owner
    busy.value = true; error.value = ''
    try {
      if (preview) {
        const report = await api.importSourcesFromUrl(target, true, 'skip')
        if (valid()) { dryRun.value = report; dryRunMode.value = 'url' }
        return
      }
      const existing = dryRun.value
      const overwrite = existing && (existing.duplicate_count ?? existing.skipped) > 0 && await confirmOverwrite(existing)
      if (!valid()) return
      if (!existing?.payload_sha256 || !/^[a-f0-9]{64}$/.test(existing.payload_sha256)) {
        dryRun.value = undefined; dryRunMode.value = ''; throw new Error('书源预览缺少有效摘要，请重新预览确认后再导入')
      }
      const report = await api.importSourcesFromUrl(target, false, overwrite ? 'overwrite' : 'skip', {
        expected_payload_sha256: existing.payload_sha256,
        ...(overwrite ? { overwrite_urls: (existing.duplicates ?? []).map(item => item.book_source_url) } : {}),
      })
      if (!valid()) return
      result.value = report; dryRun.value = undefined; dryRunMode.value = ''
      await reload()
    } catch (e) { if (valid()) {
      if (e instanceof ApiError && e.status === 409 && e.code === 'import_preview_changed') {
        dryRun.value = undefined; dryRunMode.value = ''; error.value = '远端书源清单已变化，请重新预览确认后再导入'
      } else error.value = errorText(e)
    } }
    finally { if (!disposed && token === activity) busy.value = false }
  }
  return { reset, text, sourceUrl, fileLabel, error, busy, dryRun, result, canPreview, canPreviewUrl, canCommitText, canCommitUrl, readFile, importText, importUrl }
}
