import type { Model } from '@/api/client'

type Variant = { key: string; source: string; book: Model<'SearchBook'> }
type BookGroup = { key: string; variants: Variant[] }

// Mirrors backend/internal/pkg/textnorm.isZeroWidth.
const ZERO_WIDTH_RE = /[\u00AD\u180E\u200B-\u200F\u202A-\u202E\u2060\uFEFF]/gu
const ZERO_WIDTH_OR_CONTROL_RE = /[\u00AD\u180E\u200B-\u200F\u202A-\u202E\u2060\uFEFF\p{Cc}]/gu
// Mirrors backend/internal/pkg/textnorm.normalizeRe (whitespace, ASCII punct, CJK punct).
const BOOK_KEY_STRIP_RE = /[\s!"#$%&'()*+,\-./:;<=>?@[\\\]^_`{|}~，。、；：？！“”‘’（）《》【】〈〉「」『』…—～·\u3000]+/gu
// Mirrors backend/internal/pkg/textnorm.isSeparator.
const AUTHOR_SEPARATOR_RE = /[\s\p{P}$+<=>^`|~～]+/gu

export function normalized(value: string | null | undefined) {
  return (value ?? '').normalize('NFKC').replace(ZERO_WIDTH_RE, '').trim().toLowerCase().replace(/\s+/gu, ' ')
}

function prepareLabel(value: string | null | undefined): string {
  return (value ?? '')
    .normalize('NFKC')
    .replace(/\s+/gu, ' ')
    .replace(ZERO_WIDTH_OR_CONTROL_RE, '')
    .trim()
}

// Cleans a book title before sending it as an upstream search keyword:
// strips invisible characters and enclosing 《...》 pairs while keeping readable spacing/casing.
export function cleanSearchBookTitle(value: string | null | undefined): string {
  const cleaned = (value ?? '')
    .replace(/\s+/gu, ' ')
    .replace(ZERO_WIDTH_OR_CONTROL_RE, '')
    .trim()
  let title = cleaned
  while (title.startsWith('《') && title.endsWith('》')) {
    // Only strip a balanced enclosing pair, not adjacent titles or unmatched brackets.
    let depth = 0, end = 0
    for (; end < title.length; end++) {
      if (title[end] === '《') depth++
      else if (title[end] === '》' && --depth === 0) break
    }
    if (depth !== 0 || end !== title.length - 1) break
    title = title.slice(1, -1).trim()
  }
  return title || cleaned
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

// Mirrors backend/internal/pkg/textnorm.NormalizeBook for backend book identity parity.
export function canonicalBookKey(value: string | null | undefined): string {
  return (value ?? '')
    .normalize('NFKC')
    .replace(ZERO_WIDTH_RE, '')
    .toLowerCase()
    .replace(BOOK_KEY_STRIP_RE, '')
    .normalize('NFC')
}

// Mirrors backend/internal/pkg/textnorm.NormalizeAuthor for backend author identity parity.
export function canonicalAuthorKey(value: string | null | undefined): string {
  let author = prepareLabel(value)
  if (author.startsWith('作者') || author.startsWith('著')) {
    author = author.replace(/^(?:作者|著)\s*[:：]?/u, '')
  }
  if (author.includes('著')) {
    author = author.replace(/\s*(?:[（(]\s*著\s*[)）]|著)\s*$/u, '')
  }
  return author.replace(AUTHOR_SEPARATOR_RE, '').toLowerCase().normalize('NFC')
}

export function canonicalBookIdentity(name: string | null | undefined, author: string | null | undefined): string {
  return JSON.stringify([canonicalBookKey(name), canonicalAuthorKey(author)])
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
