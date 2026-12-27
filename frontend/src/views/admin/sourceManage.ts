import { api,preserveSourceCreate } from '@/api/reader'
import { ApiError, originalJsonDocument, type Model } from '@/api/client'
import { jsonObject } from './sourceDraft'

export interface NewSourceInput {
  url: string
  name: string
  group: string
  type: number
  enabled: boolean
  enabledExplore: boolean
  weight: number
  rules: string
  header: string
}

export function buildSourceCreate(input: NewSourceInput): Model<'SourceCreate'> {
  const url = input.url.trim()
  if (!/^https?:\/\//i.test(url)) {
    throw new Error('书源地址必须以 http:// 或 https:// 开头')
  }
  try {
    new URL(url)
  } catch {
    throw new Error('书源地址格式不正确')
  }
  const name = input.name.trim()
  if (!name) {
    throw new Error('书源名称不能为空')
  }
  const group = input.group.trim() || '默认'
  const weight = Number.isFinite(input.weight) ? Math.trunc(input.weight) : 0
  return preserveSourceCreate({
    book_source_url: url,
    book_source_name: name,
    book_source_group: group,
    book_source_type: input.type,
    enabled: input.enabled,
    enabled_explore: input.enabledExplore,
    weight,
    rules: jsonObject(input.rules) as Model<'SourceRules'>,
    header: jsonObject(input.header),
  },{rules:input.rules,header:input.header})
}

export function exportFilename(now = new Date()): string {
  const pad = (n: number) => String(n).padStart(2, '0')
  return `ylreader-sources-${now.getFullYear()}${pad(now.getMonth() + 1)}${pad(now.getDate())}.json`
}

export async function exportSourcesBundle(ids?: string[]) {
  const items = await api.exportSources(ids)
  return {
    count: items.length,
    filename: exportFilename(),
    json: originalJsonDocument(items) ?? JSON.stringify(items, null, 2),
  }
}

export interface DeleteSelectedOptions {
  shouldContinue?: () => boolean
  onStop?: (reason: 'aborted' | 'unauthorized', error?: unknown) => void
}

export async function deleteSelectedSources<T extends { id: string; book_source_type: number }>(
  sources: T[],
  remove: (id: string) => Promise<void>,
  options?: DeleteSelectedOptions,
): Promise<{ deleted: number; failed: T[] }> {
  const failed: T[] = []
  let deleted = 0
  for (const source of sources) {
    if (source.book_source_type === 3) continue
    if (options?.shouldContinue && !options.shouldContinue()) {
      options.onStop?.('aborted')
      break
    }
    try {
      await remove(source.id)
      deleted++
    } catch (error) {
      failed.push(source)
      if (error instanceof ApiError && error.status === 401) {
        options?.onStop?.('unauthorized', error)
        break
      }
    }
  }
  return { deleted, failed }
}

// Filters and ordering are deliberately limited to the already loaded page.
type PageSource = Pick<Model<'Source'>, 'id' | 'book_source_group' | 'book_source_type' | 'enabled' | 'failure_count' | 'weight'>
export type SourceStatusFilter = 'all' | 'enabled' | 'disabled'
export type SourceFailureFilter = 'all' | 'failing' | 'repeated'
export type SourcePageSort = 'default' | 'failures_desc' | 'weight_desc'

function groupKey(source: PageSource): string {
  return source.book_source_group.trim() ? 'group:' + source.book_source_group : 'ungrouped'
}

export function sourcePageGroups(rows: readonly PageSource[]): { value: string; label: string }[] {
  const groups = new Map<string, string>()
  for (const source of rows) {
    const key = groupKey(source)
    groups.set(key, key === 'ungrouped' ? '未分组' : '分组：' + source.book_source_group)
  }
  return Array.from(groups, ([value, label]) => ({ value, label }))
}

export function sourceFailureCount(source: PageSource): number {
  return source.book_source_type === 3 ? 0 : (source.failure_count ?? 0)
}

export function filterSourcePage<T extends PageSource>(
  rows: readonly T[], status: SourceStatusFilter, group: string, failure: SourceFailureFilter, sort: SourcePageSort,
): T[] {
  const visible = rows.filter(source =>
    (status === 'all' || (source.book_source_type !== 3 && source.enabled === (status === 'enabled'))) &&
    (group === 'all' || groupKey(source) === group) &&
    (failure === 'all' || sourceFailureCount(source) >= (failure === 'repeated' ? 3 : 1)))
  // Array.sort is stable; only the filtered copy is ever sorted.
  if (sort === 'failures_desc') visible.sort((a, b) => sourceFailureCount(b) - sourceFailureCount(a))
  if (sort === 'weight_desc') visible.sort((a, b) => b.weight - a.weight)
  return visible
}

export function enabledFailedSourceIds(rows: readonly PageSource[]): string[] {
  return rows.filter(source => source.enabled && sourceFailureCount(source) > 0).map(source => source.id)
}
