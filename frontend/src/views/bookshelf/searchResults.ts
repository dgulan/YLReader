import type { Model } from '@/api/client'

type Variant = { key: string; source: string; book: Model<'SearchBook'> }
type BookGroup = { key: string; variants: Variant[] }

export function normalized(value: string | null | undefined) {
  return (value ?? '').normalize('NFKC').trim().toLowerCase().replace(/\s+/gu, ' ')
}

export function searchBookIdentity(source: string, bookURL: string) { return JSON.stringify([source, bookURL]) }

export function groupSearchResults(groups: Model<'SearchGroup'>[]): BookGroup[] {
  const results = new Map<string, BookGroup>()
  const seen = new Set<string>()
  for (const group of groups) {
    for (const book of group.items) {
      const variantKey = searchBookIdentity(book.source_id, book.book_url)
      if (seen.has(variantKey)) continue
      seen.add(variantKey)
      const key = JSON.stringify([normalized(book.name), normalized(book.author)])
      let result = results.get(key)
      if (!result) {
        result = { key, variants: [] }
        results.set(key, result)
      }
      result.variants.push({ key: variantKey, source: group.source_name, book })
    }
  }
  return [...results.values()]
}

export type SearchResultSort = 'relevance' | 'sources_desc' | 'arrival'

function relevance(result: BookGroup, keyword: string): number {
  if (!keyword) return 0
  return result.variants.reduce((best, { book }) => {
    const name = normalized(book.name), author = normalized(book.author)
    const score = name === keyword ? 3
      : name.startsWith(keyword) || author === keyword ? 2
      : name.includes(keyword) || author.includes(keyword) ? 1 : 0
    return Math.max(best, score)
  }, 0)
}

export function sortSearchResults(items: readonly BookGroup[], keyword: string, sort: SearchResultSort): BookGroup[] {
  if (sort === 'arrival') return [...items]
  const term = normalized(keyword)
  return items.map((item, index) => ({ item, index, score: sort === 'relevance' ? relevance(item, term) : 0 }))
    .sort((a, b) => b.score - a.score || b.item.variants.length - a.item.variants.length || a.index - b.index)
    .map(({ item }) => item)
}

export function filterMultiSource(items: readonly BookGroup[], onlyMulti: boolean): BookGroup[] {
  return items.filter(item => !onlyMulti || item.variants.length >= 2)
}
