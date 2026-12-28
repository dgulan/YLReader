import Dexie, { type Table } from 'dexie'
import { getSessionGeneration, type Model } from '@/api/client'
import type { ReaderPreferences, PreferencePatch } from '@/stores/readerPreferences'
export interface PreferenceFlight { fields: PreferencePatch; writers: Partial<Record<keyof PreferencePatch,string>>; expiresAt: number; seenRisk?: Partial<Record<keyof PreferencePatch, string>> }
export interface CachedPreferences { unresolved?: Partial<Record<keyof PreferencePatch,string>>; overlapRisk?: Partial<Record<keyof PreferencePatch,{writer:string;token:string}>>; inFlight?: Record<string,PreferenceFlight>; confirmed?: string; confirmedIntent?: PreferencePatch; confirmedWriters?: Partial<Record<keyof PreferencePatch,string>>; confirmedUserIntent?: PreferencePatch; owner: string; values: ReaderPreferences; pending: PreferencePatch; pendingWriters?: Partial<Record<keyof PreferencePatch,string>> }
export interface JobClearMarker { key: string; owner: string; token: string }
export interface CachedJob { key: string; owner: string; bookId: string; job: Model<'Job'> }
export interface CachedChapter { key: string; owner: string; bookId: string; index: number; context: string; content: Model<'ChapterContent'> }
export interface CachedBook { key: string; owner: string; book: Model<'Book'>; toc: Model<'ChapterList'> }
export interface LocalPosition { key: string; owner: string; base: Model<'Progress'>; index: number; offset: number; dirty: boolean; writer?: string }
class ReaderDB extends Dexie {
  chapters!: Table<CachedChapter, string>
  books!: Table<CachedBook, string>
  positions!: Table<LocalPosition, string>
  preferences!: Table<CachedPreferences, string>
  jobs!: Table<CachedJob, string>
  jobClears!: Table<JobClearMarker, string>
  constructor() { super('yreader-offline-v1'); this.version(1).stores({ chapters: 'key, owner, [owner+bookId]', books: 'key, owner' }); this.version(2).stores({ positions: 'key, owner' }); this.version(3).stores({ preferences: 'owner' }); this.version(4).stores({ jobs: 'key, owner' }); this.version(5).stores({ jobClears: 'key, owner' }) }
}
export const db = new ReaderDB()
const ownerClears = new Map<string, symbol>()
const bookClears = new Map<string, Map<string, symbol>>()

export function readingCacheValidity(owner: string, bookId: string, signal: AbortSignal) {
  const session = getSessionGeneration()
  const ownerClear = ownerClears.get(owner)
  const bookClear = bookClears.get(owner)?.get(bookId)
  return () => {
    signal.throwIfAborted()
    if (session !== getSessionGeneration() || ownerClear !== ownerClears.get(owner) ||
        bookClear !== bookClears.get(owner)?.get(bookId)) {
      throw new DOMException('Aborted', 'AbortError')
    }
  }
}
export const bookKey = (owner: string, bookId: string) => `${owner}:${bookId}`
const chapterKey = (owner: string, bookId: string, index: number) => `${bookKey(owner, bookId)}:${index}`
export const chapterContext = (book: Model<'Book'>) => `${book.active_source_id ?? 'none'}:${book.version}`
export async function putChapter(owner: string, bookId: string, index: number, context: string, content: Model<'ChapterContent'>) {
  await db.chapters.put({ key: chapterKey(owner, bookId, index), owner, bookId, index, context, content })
}
export async function getChapter(owner: string, bookId: string, index: number, context: string) {
  const row = await db.chapters.get(chapterKey(owner, bookId, index))
  return row?.context === context ? row.content : undefined
}
export async function deleteChapter(owner: string, bookId: string, index: number) {
  await db.chapters.delete(chapterKey(owner, bookId, index))
}
export async function retainWindow(owner: string, bookId: string, center: number, keep?: ReadonlySet<number>) {
  await db.chapters.where('[owner+bookId]').equals([owner, bookId]).filter(c => keep ? !keep.has(c.index) : Math.abs(c.index - center) > 2).delete()
}
const ownerJobClearKey = (owner: string) => JSON.stringify(['owner', owner])
const bookJobClearKey = (owner: string, bookId: string) => JSON.stringify(['book', owner, bookId])
export async function jobClearSnapshot(owner: string, bookId: string) {
  const rows = await db.jobClears.bulkGet([ownerJobClearKey(owner), bookJobClearKey(owner, bookId)])
  return JSON.stringify(rows.map(row => row?.token ?? null))
}
export async function clearUserCache(owner: string) {
  ownerClears.set(owner, Symbol())
  bookClears.delete(owner)
  await db.transaction('rw', [db.chapters, db.books, db.positions, db.preferences, db.jobs, db.jobClears], async () => { await db.chapters.where('owner').equals(owner).delete(); await db.books.where('owner').equals(owner).delete(); await db.positions.where('owner').equals(owner).delete(); await db.preferences.delete(owner); await db.jobs.where('owner').equals(owner).delete(); await db.jobClears.where('owner').equals(owner).delete(); await db.jobClears.put({key:ownerJobClearKey(owner), owner, token:crypto.randomUUID()}) })
}

export async function clearBookCache(owner: string, bookId: string, options: { deletedBook?: boolean } = {}) {
  const books = bookClears.get(owner) ?? new Map<string, symbol>()
  books.set(bookId, Symbol())
  bookClears.set(owner, books)
  const key = bookKey(owner, bookId)
  const tables = [db.chapters, db.books, db.positions]
  await db.transaction('rw', options.deletedBook ? [...tables, db.jobs, db.jobClears] : tables, async () => {
    await db.chapters.where('[owner+bookId]').equals([owner, bookId]).delete()
    await db.books.delete(key)
    await db.positions.delete(key)
    if (options.deletedBook) { await db.jobs.delete(key); await db.jobClears.put({key:bookJobClearKey(owner,bookId), owner, token:crypto.randomUUID()}) }
  })
}
