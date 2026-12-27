import type { Model } from '@/api/client'
import { searchFailureSummary } from '../bookshelf/searchFeedback'
export type SourceHealthRow = { id: string; status: 'hit' | 'nohit' | 'failed'; reason?: string }
export function healthTargetIds(sources: readonly Model<'Source'>[]): string[] {
  return [...new Set(sources.filter(s=>s.enabled&&s.book_source_type!==3&&s.id).map(s=>s.id))].slice(0,100)
}
export function classifySourceHealth(ids: readonly string[], result: Model<'SearchResponse'>): SourceHealthRow[] {
  const hits=new Set(result.groups.filter(g=>g.items.length).map(g=>g.source_id))
  const failures=new Map((result.failures ?? []).map(f=>[f.source_id,f]))
  return ids.map(id=>{
    if (hits.has(id)) return {id,status:'hit'}
    const failure=failures.get(id)
    return failure ? {id,status:'failed',reason:searchFailureSummary([failure])[0]?.label ?? '探测失败'} : {id,status:'nohit'}
  })
}
export function failedHealthIds(rows: readonly SourceHealthRow[], current: readonly Model<'Source'>[]): string[] {
  const eligible=new Set(healthTargetIds(current))
  return rows.filter(r=>r.status==='failed'&&eligible.has(r.id)).map(r=>r.id)
}
