import { type Model } from '@/api/client'
import { throwIfAborted } from '@/api/deadline'
import { api } from '@/api/reader'
import { type MutationIntent } from '@/views/reader/mutationFence'
import { canonicalBookIdentity, canonicalBookKey, searchBookIdentity } from './searchResults'

export function addBookIdentity(book: Model<'SearchBook'>) {
  return canonicalBookKey(book.name)
    ? canonicalBookIdentity(book.name, book.author)
    : searchBookIdentity(book.source_id, book.book_url)
}

const maxPagesPerQuery = 5

// The shelf filters raw titles with ILIKE. Try the selective query first, then
// scan a bounded part of the unfiltered shelf for normalized title variants.
// Both passes and any mapping check share the caller's single deadline.
export async function reconcileAdd(book: Model<'SearchBook'>, intent: MutationIntent, signal: AbortSignal) {
  const identity = canonicalBookKey(book.name) && canonicalBookIdentity(book.name, book.author)
  const exact = (b: Model<'Book'>) => b.active_source_id === intent.source && b.active_book_url?.trim() === intent.url
  for (const query of new Set([book.name.trim(), ''])) {
    for (let page = 1; page <= maxPagesPerQuery; page++) {
      throwIfAborted(signal)
      const { items, total, page_size } = await api.books(page, query, signal)
      const active = items.find(exact)
      if (active) return { confirmed: active }
      const match = identity && items.find(b => canonicalBookIdentity(b.name, b.author) === identity)
      if (match) {
        throwIfAborted(signal)
        const mappings = await api.mappings(match.id, signal)
        const sameSource = mappings.filter(m => m.source_id === intent.source)
        if (sameSource.some(m => m.book_url?.trim() === intent.url)) {
          if (!match.active_source_id && sameSource.length > 1) return { conflict: true }
          return { confirmed: match }
        }
        return { confirmed: undefined }
      }
      if (page * page_size >= total) break
      if (!query && page === maxPagesPerQuery) return { truncated: true }
    }
  }
  return { confirmed: undefined }
}
