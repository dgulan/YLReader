import type { Model } from '@/api/client'

export const SEARCH_SOURCE_LIMIT = 200
type Source = Model<'Source'>
type Group = { value: string; label: string; count: number; ids: string[] }
type ScopeSource = { value: string; id: string; name: string; group: string; failureCount: number }
type Scope = { mode: 'all' | 'healthy' | 'group' | 'source'; sourceIds: string[] | undefined; label: string; count: number | undefined; truncated: boolean; empty?: true }

function object(value: unknown): Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value) ? value as Record<string, unknown> : {}
}
function text(value: unknown): string { return typeof value === 'string' ? value.trim() : '' }

// Match the server's string-only nested/legacy rule fallback; do not evaluate rules.
export function isSearchableSource(source: Source): boolean {
  if (source.enabled !== true || source.book_source_type === 3) return false
  const rules = object(source.rules), search = object(rules.search)
  return Boolean((text(search.searchUrl) || text(rules.searchUrl)) &&
    (text(search.bookList) || text(rules.ruleSearchList) || text(object(rules.ruleSearch).bookList)))
}

export function buildSearchScopeOptions(sources: readonly Source[]) {
  const healthyIds: string[] = [], groups = new Map<string, Group>(), options: ScopeSource[] = [], seen = new Set<string>()
  let failingCount = 0
  for (const source of sources) {
    const id = text(source.id)
    if (!id || seen.has(id) || !isSearchableSource(source)) continue
    seen.add(id)
    const failureCount = source.failure_count ?? 0
    if (failureCount === 0) healthyIds.push(id)
    if (failureCount > 0) failingCount++
    const group = text(source.book_source_group)
    // Prefix named groups separately, including literal "ungrouped" and "name:…".
    const value = group ? 'group:name:' + group : 'group:ungrouped'
    const entry = groups.get(value) ?? { value, label: group || '未分组', count: 0, ids: [] }
    entry.ids.push(id); entry.count++
    groups.set(value, entry)
    options.push({value:'source:'+id,id,name:source.book_source_name,group,failureCount})
  }
  return { healthyIds, failingCount, groups: [...groups.values()].sort((a,b)=>b.count-a.count), sources: options }
}

export function resolveSearchScope(sources: readonly Source[], scopeValue: string): Scope {
  if (scopeValue === 'all') return {mode:'all',sourceIds:undefined,label:'全部启用书源',count:undefined,truncated:false}
  const options = buildSearchScopeOptions(sources)
  let mode: Scope['mode'], ids: string[], label: string
  if (scopeValue === 'healthy') {
    mode='healthy'; ids=options.healthyIds; label='仅搜健康书源'
  } else if (scopeValue.startsWith('group:')) {
    const group = options.groups.find(g=>g.value===scopeValue)
    mode='group'; ids=group?.ids ?? []; label=group ? '分组：'+group.label : '分组'
  } else {
    const source = options.sources.find(s=>s.value===scopeValue)
    mode='source'; ids=source ? [source.id] : []; label=source?.name ?? '指定书源'
  }
  const sourceIds=ids.slice(0,SEARCH_SOURCE_LIMIT)
  return {mode, sourceIds, label, count:sourceIds.length, truncated:ids.length>SEARCH_SOURCE_LIMIT, ...(!sourceIds.length ? {empty:true as const} : {})}
}
