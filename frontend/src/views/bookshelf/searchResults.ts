import type { Model } from '@/api/client'

type Variant = { key: string; source: string; book: Model<'SearchBook'> }
type BookGroup = { key: string; variants: Variant[] }

export function normalized(value: string | null | undefined) {
  return (value ?? '').normalize('NFKC').replace(/[\u200B-\u200D\uFEFF]/gu, '').trim().toLowerCase().replace(/\s+/gu, ' ')
}

// Keep normalized() unchanged: search history and generic query normalization
// must not strip book-specific metadata formatting.
export function normalizedBookTitle(value: string | null | undefined): string {
  const original = normalized(value)
  let title = original
  while (title.startsWith('《') && title.endsWith('》')) {
    // Only strip an enclosing pair, not adjacent titles or unmatched brackets.
    let depth = 0, end = 0
    for (; end < title.length; end++) {
      if (title[end] === '《') depth++
      else if (title[end] === '》' && --depth === 0) break
    }
    if (depth !== 0 || end !== title.length - 1) break
    title = title.slice(1, -1).trim()
  }
  return title || original
}

export function normalizedBookAuthor(value: string | null | undefined): string {
  const original = normalized(value)
  return original
    .replace(/^(?:作者|著)\s*[:：]?\s*/u, '')
    .replace(/\s*(?:[(（]\s*著\s*[)）]|著)\s*$/u, '')
    .trim() || original
}

export function bookGroupIdentity(name: string | null | undefined, author: string | null | undefined): string {
  return JSON.stringify([normalizedBookTitle(name), normalizedBookAuthor(author)])
}

export function pickPreferredVariant(variants: readonly Variant[]): Variant | undefined {
  let preferred: Variant | undefined, best = -1
  for (const variant of variants) {
    const { latest_chapter, cover_url, intro, word_count } = variant.book
    const score = Number(Boolean(latest_chapter?.trim())) + Number(Boolean(cover_url?.trim())) + Number(Boolean(intro?.trim()))
      + Number(typeof word_count === 'number' && Number.isFinite(word_count) && word_count > 0)
    if (score > best) { best = score; preferred = variant }
  }
  return preferred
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
      const key = bookGroupIdentity(book.name, book.author)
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
  const titleTerm = normalizedBookTitle(keyword), authorTerm = normalizedBookAuthor(keyword)
  return result.variants.reduce((best, { book }) => {
    const name = normalizedBookTitle(book.name), author = normalizedBookAuthor(book.author)
    const score = name === titleTerm ? 3
      : name.startsWith(titleTerm) || author === authorTerm ? 2
      : name.includes(titleTerm) || author.includes(authorTerm) ? 1 : 0
    return Math.max(best, score)
  }, 0)
}

export const uniqueSourceCount=(item:BookGroup)=>new Set(item.variants.map(v=>v.book.source_id)).size

export function sortSearchResults(items: readonly BookGroup[], keyword: string, sort: SearchResultSort): BookGroup[] {
  if (sort === 'arrival') return [...items]
  const term = normalized(keyword)
  return items.map((item, index) => ({ item, index, score: sort === 'relevance' ? relevance(item, term) : 0 }))
    .sort((a, b) => b.score - a.score || uniqueSourceCount(b.item) - uniqueSourceCount(a.item) || a.index - b.index)
    .map(({ item }) => item)
}

export function filterMultiSource(items: readonly BookGroup[], onlyMulti: boolean): BookGroup[] {
  return items.filter(item => !onlyMulti || uniqueSourceCount(item) >= 2)
}

export interface SearchCoverCandidate { sourceId?: string; url?: string; base?: string }

export function searchCoverCandidateKey(candidate: SearchCoverCandidate): string {
  return JSON.stringify([candidate.sourceId ?? '', candidate.url ?? '', candidate.base ?? ''])
}

export function pickResultCover(
  current: Variant,
  variants: readonly Variant[],
  failedKeys?: ReadonlySet<string>,
): SearchCoverCandidate {
  const ordered = [current, ...variants.filter(v => v !== current)]
  const seen = new Set<string>()
  for (const variant of ordered) {
    const url = variant.book.cover_url?.trim()
    if (!url) continue
    const candidate: SearchCoverCandidate = { sourceId: variant.book.source_id, url, base: variant.book.book_url }
    const key = searchCoverCandidateKey(candidate)
    if (seen.has(key) || failedKeys?.has(key)) continue
    seen.add(key)
    return candidate
  }
  return {}
}
