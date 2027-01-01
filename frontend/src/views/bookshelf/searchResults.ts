import type { Model } from '@/api/client'

type Variant = { key: string; source: string; book: Model<'SearchBook'> }
type BookGroup = { key: string; variants: Variant[] }

// Mirrors backend/internal/pkg/textnorm.isZeroWidth.
const ZERO_WIDTH_RE = /[\u00AD\u180E\u200B-\u200F\u202A-\u202E\u2060\uFEFF]/gu
const ZERO_WIDTH_OR_CONTROL_RE = /[\u00AD\u180E\u200B-\u200F\u202A-\u202E\u2060\uFEFF\p{Cc}]/gu
const ZERO_WIDTH_OR_CONTROL_CHAR_RE = /[\u00AD\u180E\u200B-\u200F\u202A-\u202E\u2060\uFEFF\p{Cc}]/u
// Mirrors Go unicode.IsSpace.
const GO_UNICODE_SPACE_CHAR_RE = /[\t\n\v\f\r \u0085\u00A0\p{Z}]/u
// Mirrors backend/internal/pkg/textnorm.normalizeRe: RE2 ASCII [:space:], ASCII [:punct:], and explicit CJK punctuation.
const GO_BOOK_STRIP_RE = /[\t\n\v\f\r !"#$%&'()*+,\-./:;<=>?@[\\\]^_`{|}~，。、；：？！“”‘’（）《》【】〈〉「」『』…—～·\u3000]+/gu
// Mirrors backend/internal/pkg/textnorm.isSeparator.
const GO_AUTHOR_SEPARATOR_CHAR_RE = /[\t\n\v\f\r \u0085\u00A0\p{Z}\p{P}$+<=>^`|~～]/u

// Mirrors Go strings.ToLower / unicode.ToLower: unconditional per-rune simple lowercase
// (avoids JS context-sensitive Greek final sigma 'ΟΣ' -> 'ος' and multi-rune '\u0130' -> 'i\u0307').
function goRuneToLower(ch: string): string {
  if (ch === '\u0130') return 'i'
  return ch.toLowerCase()
}

function goToLower(value: string): string {
  let out = ''
  for (const ch of value) out += goRuneToLower(ch)
  return out
}

// x/text counts decomposed ccc=0 characters that can combine backwards too.
// Unicode 17: NFKD-stable scalars with CCC()==0 and !BoundaryBefore().
const BACKWARD_RE = /[\u09be\u09d7\u0b3e\u0b56\u0b57\u0bbe\u0bd7\u0cc2\u0cd5\u0cd6\u0d3e\u0d57\u0dcf\u0ddf\u102e\u1161-\u1175\u11a8-\u11c2\u1b35\u{11127}\u{1133e}\u{11357}\u{113b8}\u{113bb}\u{113c2}\u{113c9}\u{114b0}\u{114ba}\u{114bd}\u{115af}\u{11930}\u{1611e}-\u{16120}\u{16129}\u{16d67}]/u
const nonStarterCache = new Map<string, boolean>()

// Exact canonical-combining-class > 0 check for an already-decomposed scalar value:
// in NFD, starters (ccc=0) never reorder against U+0334 (ccc=1) or U+0300 (ccc=230),
// whereas ccc=1 swaps before U+0300 and ccc>1 swaps after U+0334.
function isNonStarter(ch: string): boolean {
  if (BACKWARD_RE.test(ch)) return true
  if (!/\p{M}/u.test(ch)) return false
  let cached = nonStarterCache.get(ch)
  if (cached !== undefined) return cached
  cached = ch === '\u0334'
    || (`\u0300${ch}`).normalize('NFD') !== `\u0300${ch}`
    || (`${ch}\u0334`).normalize('NFD') !== `${ch}\u0334`
  nonStarterCache.set(ch, cached)
  return cached
}

// Count compatibility decompositions even for NFC, as in x/text. Insert CGJ
// before the original scalar that would overflow, before canonical reordering
// can move a lower-class mark across that boundary.
function goNorm(value: string, form: 'NFKC' | 'NFC'): string {
  // At most three trailing non-starters per scalar. For longer text, skip the
  // scalar walk unless marks or backwards-combining characters are present.
  if (value.length <= 10 || !/[\p{M}\u1161-\u1175\u11a8-\u11c2\u3131-\u3163\uff9e-\uffdc\u{16d67}\u{16d68}]/u.test(value)) {
    return value.normalize(form)
  }
  let run = 0, out = ''
  for (const scalar of value) {
    let trailing = 0, hasStarter = false
    for (const ch of scalar.normalize('NFKD')) {
      if (isNonStarter(ch)) trailing++
      else { hasStarter = true; trailing = 0 }
    }
    if (hasStarter) run = 0
    if (run + trailing > 30) {
      out += '\u034f'
      run = 0
    }
    run += trailing
    out += scalar
  }
  return out.normalize(form)
}

export function normalized(value: string | null | undefined) {
  return (value ?? '').normalize('NFKC').replace(ZERO_WIDTH_RE, '').trim().toLowerCase().replace(/\s+/gu, ' ')
}

// Mirrors backend/internal/pkg/textnorm.prepareLabel: NFKC -> space runes become ASCII space,
// zero-width and control runes are removed, then leading/trailing spaces are trimmed.
function prepareLabel(value: string | null | undefined): string {
  const nfkc = goNorm(value ?? '', 'NFKC')
  let out = ''
  for (const ch of nfkc) {
    if (GO_UNICODE_SPACE_CHAR_RE.test(ch)) {
      out += ' '
    } else if (ZERO_WIDTH_OR_CONTROL_CHAR_RE.test(ch)) {
      continue
    } else {
      out += ch
    }
  }
  return out.trim()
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

// Mirrors backend/internal/pkg/textnorm.NormalizeBook for backend book identity parity:
// stream-safe NFKC -> stripZeroWidth -> per-rune ToLower -> strip normalizeRe (no trailing NFC).
export function canonicalBookKey(value: string | null | undefined): string {
  return goToLower(goNorm(value ?? '', 'NFKC').replace(ZERO_WIDTH_RE, ''))
    .replace(GO_BOOK_STRIP_RE, '')
}

// Mirrors backend/internal/pkg/textnorm.NormalizeAuthor for backend author identity parity:
// prepareLabel -> strip authorPrefixRe / authorSuffixRe -> labelKey (strip isSeparator, per-rune ToLower, stream-safe NFC).
export function canonicalAuthorKey(value: string | null | undefined): string {
  let author = prepareLabel(value)
  if (author.startsWith('作者') || author.startsWith('著')) {
    author = author.replace(/^(?:作者|著)[\t\n\v\f\r ]*[:：]?/u, '')
  }
  if (author.includes('著')) {
    author = author.replace(/[\t\n\v\f\r ]*(?:[（(][\t\n\v\f\r ]*著[\t\n\v\f\r ]*[)）]|著)[\t\n\v\f\r ]*$/u, '')
  }
  let out = ''
  for (const ch of author) {
    if (GO_AUTHOR_SEPARATOR_CHAR_RE.test(ch)) continue
    out += goRuneToLower(ch)
  }
  return goNorm(out, 'NFC')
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
