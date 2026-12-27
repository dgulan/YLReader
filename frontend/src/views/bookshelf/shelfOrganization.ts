import type { Model } from '@/api/client'
export type ShelfSort = 'default' | 'last_read' | 'latest_update' | 'title'
export type ShelfOrganization = { sort: ShelfSort; pinned: string[]; knownChapters: Record<string, number> }
type Book = Model<'Book'>
const sorts: ShelfSort[] = ['default', 'last_read', 'latest_update', 'title']
export function defaultShelfOrganization(): ShelfOrganization { return { sort: 'default', pinned: [], knownChapters: {} } }
const validCount = (n: unknown): n is number => typeof n === 'number' && Number.isSafeInteger(n) && n >= 0
function clean(value: unknown): ShelfOrganization {
  if (!value || typeof value !== 'object') return defaultShelfOrganization()
  const v = value as Partial<ShelfOrganization>
  return {
    sort: sorts.includes(v.sort as ShelfSort) ? v.sort! : 'default',
    pinned: Array.isArray(v.pinned) ? [...new Set(v.pinned.filter(x => typeof x === 'string' && x))] : [],
    knownChapters: v.knownChapters && typeof v.knownChapters === 'object' && !Array.isArray(v.knownChapters)
      ? Object.fromEntries(Object.entries(v.knownChapters).filter(([, n]) => validCount(n))) : {},
  }
}
export function createShelfOrganization(storage: () => Pick<Storage, 'getItem' | 'setItem'> = () => localStorage) {
  const memory = new Map<string, ShelfOrganization>(), failed = new Set<string>()
  const key = (owner: string) => 'ylreader:shelf-organization:' + owner
  function read(owner?: string): ShelfOrganization {
    if (!owner) return defaultShelfOrganization()
    if (!failed.has(owner)) try { memory.set(owner, clean(JSON.parse(storage().getItem(key(owner)) ?? '{}'))) } catch { /* retained memory */ }
    return clean(memory.get(owner))
  }
  function write(owner: string | undefined, value: ShelfOrganization): ShelfOrganization {
    if (!owner) return defaultShelfOrganization()
    const state = clean(value); memory.set(owner, state)
    try { storage().setItem(key(owner), JSON.stringify(state)); failed.delete(owner) } catch { failed.add(owner) }
    return clean(state)
  }
  function update(owner:string|undefined,mutate:(latest:ShelfOrganization)=>ShelfOrganization){
    if(!owner)return defaultShelfOrganization()
    const latest=read(owner),next=mutate(latest)
    return next===latest?latest:write(owner,next)
  }
  return { read, write, update }
}
const timestamp = (s?: string | null) => { const n = Date.parse(s ?? ''); return Number.isFinite(n) ? n : 0 }
export function orderShelf(books: readonly Book[], state: ShelfOrganization): Book[] {
  const pins = new Map(state.pinned.map((id,i)=>[id,i]))
  return [...books].sort((a,b)=>{
    const pa=pins.get(a.id), pb=pins.get(b.id)
    if (pa !== undefined || pb !== undefined) return (pa ?? Infinity) - (pb ?? Infinity)
    if (state.sort==='last_read') return timestamp(b.last_read_at || b.progress?.server_updated_at || b.progress?.client_updated_at || b.updated_at)-timestamp(a.last_read_at || a.progress?.server_updated_at || a.progress?.client_updated_at || a.updated_at)
    if (state.sort==='latest_update') return timestamp(b.latest_chapter_at || b.updated_at)-timestamp(a.latest_chapter_at || a.updated_at)
    if (state.sort==='title') return a.name.localeCompare(b.name,'zh-CN-u-co-pinyin')
    return 0
  })
}
const known = (state: ShelfOrganization, id: string) => Object.prototype.hasOwnProperty.call(state.knownChapters,id) ? state.knownChapters[id] : undefined
export function observeChapters(state: ShelfOrganization, books: readonly Book[]): ShelfOrganization {
  const initial = books.filter(b=>known(state,b.id)===undefined && validCount(b.total_chapters)).map(b=>[b.id,b.total_chapters])
  return initial.length ? {...state,knownChapters:{...state.knownChapters,...Object.fromEntries(initial)}} : state
}
export function acknowledgeBook(state: ShelfOrganization, b: Book): ShelfOrganization {
  return validCount(b.total_chapters) ? {...state,knownChapters:{...state.knownChapters,[b.id]:b.total_chapters}} : state
}
export function chapterDelta(b: Book, state: ShelfOrganization): number {
  const previous=known(state,b.id)
  return b.book_type==='online' && validCount(previous) && validCount(b.total_chapters) ? Math.max(0,b.total_chapters-previous) : 0
}
export function shelfUpdateTargets(books: readonly Book[]): Book[] { return books.filter(b=>b.book_type==='online'&&!b.needs_source) }
export type ShelfUpdateProgress = { done: number; total: number; updated: number; failed: number }
export async function checkShelfUpdates(books: readonly Book[], signal: AbortSignal,
  refresh: (id: string, signal: AbortSignal)=>Promise<{total:number}>, progress: (value: ShelfUpdateProgress)=>void): Promise<ShelfUpdateProgress> {
  const targets=shelfUpdateTargets(books), result={done:0,total:targets.length,updated:0,failed:0}; let cursor=0
  async function worker() {
    while (!signal.aborted && cursor<targets.length) {
      const book=targets[cursor++]!
      try { const fresh=await refresh(book.id,signal); if (!signal.aborted && fresh.total>book.total_chapters) result.updated++ }
      catch { if (!signal.aborted) result.failed++ }
      if (signal.aborted) return
      result.done++; progress({...result})
    }
  }
  await Promise.all([worker(),worker()]); return {...result}
}
