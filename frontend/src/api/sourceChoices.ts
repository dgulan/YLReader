import { api } from './reader'
import type { Model } from './client'

export async function loadSourceChoices(current: () => boolean, signal?: AbortSignal): Promise<Model<'Source'>[]> {
  const items: Model<'Source'>[] = []
  const seen = new Set<string>()
  let total: number | undefined
  let pageSize: number | undefined
  for (let page = 1; current(); page++) {
    const result = await api.sources(page, '', { enabled: true, signal })
    if (!current()) return []
    total ??= result.total
    pageSize ??= result.page_size
    const expected = Math.min(pageSize, total - seen.size)
    if (result.page !== page || !Number.isSafeInteger(total) || total < 0 ||
        !Number.isInteger(pageSize) || pageSize < 1 || pageSize > 100 ||
        result.total !== total || result.page_size !== pageSize || result.items.length !== expected) {
      throw new Error('书源分页结果已变化或不完整，请重新加载')
    }
    for (const source of result.items) {
      if (seen.has(source.id)) throw new Error('书源分页结果重复，请重新加载')
      seen.add(source.id)
      if (source.enabled && source.book_source_type !== 3) items.push(source)
    }
    if (seen.size === total) return items
  }
  return []
}
