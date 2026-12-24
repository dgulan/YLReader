import { normalized } from './searchResults'

const limit = 8
const keyFor = (owner: string) => 'ylreader:search-history:' + owner

function clean(items: unknown): string[] {
  if (!Array.isArray(items)) return []
  const result: string[] = [], seen = new Set<string>()
  for (const item of items) {
    if (typeof item !== 'string') continue
    const text = item.trim(), key = normalized(text)
    if (!key || seen.has(key)) continue
    result.push(text); seen.add(key)
    if (result.length === limit) break
  }
  return result
}

// A per-view fallback keeps the newest known value even when a write fails.
// Never touch browser storage or expose history without a current owner.
export function createSearchHistory(storage: () => Pick<Storage, 'getItem' | 'setItem' | 'removeItem'> = () => localStorage) {
  const memory = new Map<string, string[]>()
  const fallback = new Set<string>()
  function read(owner?: string): string[] {
    if (!owner) return []
    if (!fallback.has(owner)) {
      try {
        const items = clean(JSON.parse(storage().getItem(keyFor(owner)) ?? '[]'))
        memory.set(owner, items)
      } catch { /* storage unavailable or malformed */ }
    }
    return [...(memory.get(owner) ?? [])]
  }
  function write(owner: string, items: string[]) {
    memory.set(owner, items)
    try {
      if (items.length) storage().setItem(keyFor(owner), JSON.stringify(items))
      else storage().removeItem(keyFor(owner))
      fallback.delete(owner)
    } catch { fallback.add(owner) }
    return [...items]
  }
  return {
    read,
    remember(owner: string | undefined, term: string): string[] {
      if (!owner) return []
      if (!normalized(term)) return read(owner)
      return write(owner, clean([term, ...read(owner)]))
    },
    clear(owner?: string): string[] {
      return owner ? write(owner, []) : []
    },
  }
}
