import Dexie, { type Table } from 'dexie'
import { isRef, toRaw } from 'vue'
import { getSessionGeneration, type Model } from '@/api/client'
import { throwIfAborted } from '@/api/deadline'
import { defaultPreferences, parsePreferences, type ReaderPreferences, type PreferencePatch } from '@/stores/readerPreferences'
export interface PreferenceFlight { fields: PreferencePatch; writers: Partial<Record<keyof PreferencePatch,string>>; expiresAt: number; seenRisk?: Partial<Record<keyof PreferencePatch, string>> }
export interface CachedPreferences { protectionRevision?: string; unresolved?: Partial<Record<keyof PreferencePatch,string>>; overlapRisk?: Partial<Record<keyof PreferencePatch,{writer:string;token:string}>>; inFlight?: Record<string,PreferenceFlight>; confirmed?: string; confirmedIntent?: PreferencePatch; confirmedWriters?: Partial<Record<keyof PreferencePatch,string>>; confirmedUserIntent?: PreferencePatch; owner: string; values: ReaderPreferences; pending: PreferencePatch; pendingWriters?: Partial<Record<keyof PreferencePatch,string>> }
type PreferenceKey = keyof PreferencePatch
type PreferenceValue = NonNullable<PreferencePatch[PreferenceKey]> | null
type PreferenceWriters = Partial<Record<PreferenceKey, string>>
type ProtectionStatus = 'unresolved' | 'invalid' | 'superseded'
export interface ProtectedPreference {
  writer: string
  // Keep the original value (including absent/invalid historical data) separate
  // from both the legacy-visible pending queue and the last cloud snapshot.
  value?: unknown
  status: ProtectionStatus
  baseline?: PreferenceValue
  baselineVersion?: string
  projected?: PreferenceValue
  // A malformed guard cannot establish the order of a concurrent recovered
  // pending value. Retain it for explicit resolution rather than replaying it.
  unverified?: { value: unknown; writer?: unknown }
}
export interface PreferenceProtection { owner: string; revision: string; fields: Partial<Record<PreferenceKey, ProtectedPreference>> }
export interface LogicalPreferences extends CachedPreferences { protection?: PreferenceProtection; invalidProtection?: PreferenceWriters }
const preferenceKeys: PreferenceKey[] = ['reader.theme', 'reader.font_size']
const validValue = (key: PreferenceKey, value: unknown): value is PreferenceValue => value === null || (key === 'reader.theme'
  ? typeof value === 'string' && ['day', 'night', 'paper', 'green'].includes(value)
  : typeof value === 'number' && Number.isInteger(value) && value >= 14 && value <= 32)
const writerValue = (value: unknown): value is string => typeof value === 'string' && value.length > 0
const owns = (object: object | undefined, key: PropertyKey) => Object.hasOwn(object ?? {}, key)
const fieldValue = (value: ReaderPreferences | undefined, key: PreferenceKey) => key === 'reader.theme' ? value?.theme : value?.fontSize
const project = (values: ReaderPreferences, patch: PreferencePatch) => parsePreferences({'reader.theme': values.theme, 'reader.font_size': values.fontSize, ...patch})

// The old reader writes the complete preferences row and knows only
// owner/values/pending. Never place an unknown-order intent in that queue.
// This pure join also detects old-version whole-row rewrites. A genuinely
// new pending field is a later user operation; a changed cloud projection
// supersedes the display guard without erasing its archived original intent.
// A same-value whole-row rewrite alone proves neither a new edit nor order.
function joinPreferences(owner: string, stored?: CachedPreferences, saved?: PreferenceProtection): LogicalPreferences | undefined {
  if (!stored && !saved) return
  const rawValues=stored?.values
  const row: LogicalPreferences = { ...(stored ?? { owner,values:defaultPreferences(),pending:{} }), owner,
    values: parsePreferences({'reader.theme':rawValues?.theme,'reader.font_size':rawValues?.fontSize}),
    pending:Object.fromEntries(preferenceKeys.filter(k=>owns(stored?.pending,k)).map(k=>[k,stored!.pending[k]])),
    pendingWriters:Object.fromEntries(preferenceKeys.filter(k=>writerValue(stored?.pendingWriters?.[k])).map(k=>[k,stored!.pendingWriters![k]])), unresolved:{} }
  const fields: PreferenceProtection['fields'] = {}
  const revision = saved?.owner === owner && writerValue(saved.revision) ? saved.revision : undefined
  const legacyRewrite = Boolean(stored && revision && stored.protectionRevision !== revision)
  const invalid: PreferenceWriters = {}
  const damagedEnvelope=Boolean(saved&&(saved.owner!==owner||!saved.fields||typeof saved.fields!=='object'||Array.isArray(saved.fields)))
  for (const key of preferenceKeys) {
    const originalValue = stored?.pending?.[key]
    const hasPending = owns(stored?.pending,key)
    const originalWriter = stored?.pendingWriters?.[key]
    const oldMarker = stored?.unresolved?.[key]
    const rawRecord = saved?.owner === owner ? saved.fields?.[key] : undefined
    let record: ProtectedPreference | undefined
    if (rawRecord && typeof rawRecord === 'object') {
      record = {...rawRecord}
      if (!writerValue(record.writer) || !['unresolved','invalid','superseded'].includes(record.status)) {
        record.writer=writerValue(record.writer)?record.writer:'invalid-protection:'+key
        record.status='invalid'
      }
      if (record.status==='unresolved' && (!owns(record,'value') || !validValue(key,record.value))) record.status='invalid'
    }
    if(!record&&(damagedEnvelope||rawRecord!==undefined)){
      record={writer:'invalid-protection:'+key,status:'invalid'}
      if(hasPending)record.value=originalValue
      else if(rawRecord!==undefined)record.value=rawRecord
    }
    const oldProtected = owns(stored?.unresolved,key)
    // An old R4 tab may still write the earlier combined format. Re-import
    // a protected field if there is no newer active/durable record. Never
    // revive a writer we have already explicitly superseded.
    if (oldProtected || hasPending && !validValue(key,originalValue)) {
      const knownWriter=writerValue(originalWriter)?originalWriter:writerValue(oldMarker)?oldMarker:crypto.randomUUID()
      if (!record || record.status==='superseded' && record.writer!==knownWriter) {
        record={writer:knownWriter,status:hasPending && validValue(key,originalValue)?'unresolved':'invalid'}
        if(hasPending)record.value=originalValue
        if(owns(stored?.confirmedIntent,key)&&validValue(key,stored?.confirmedIntent?.[key]))record.baseline=stored!.confirmedIntent![key]
        record.baselineVersion=stored?.confirmed
      }
      if(record.status==='invalid'&&hasPending&&(!owns(record,'value')||record.value!==originalValue))
        record.unverified={value:originalValue,writer:originalWriter}
      delete row.pending[key];delete row.pendingWriters![key]
    } else if (record && record.status!=='superseded') {
      if(record.status==='invalid'){
        if(hasPending)record.unverified={value:originalValue,writer:originalWriter}
        delete row.pending[key];delete row.pendingWriters![key]
      }
      else if (hasPending && validValue(key,originalValue) && originalWriter!==record.writer) {
        // After projection, an old client (without writer IDs) can only
        // make this field pending through a new explicit legacy edit.
        record.status='superseded'
      } else if (hasPending && originalWriter===record.writer) {
        // Stale combined row without its marker cannot activate that writer.
        delete row.pending[key];delete row.pendingWriters![key]
      } else if (legacyRewrite && record.projected!==null && validValue(key,record.projected) &&
          validValue(key,fieldValue(stored?.values,key)) && fieldValue(stored?.values,key)!==record.projected) {
        // Old versions do not encode user writer order. A changed value
        // already projected by that version is authoritative for display;
        // retain the earlier intent as superseded, never replay it.
        record.status='superseded'
      }
    } else if (hasPending && record?.status==='superseded' && originalWriter===record.writer) {
      delete row.pending[key];delete row.pendingWriters![key]
    }
    if (record) {
      fields[key]=record
      if(record.status==='unresolved'&&validValue(key,record.value)){
        Object.assign(row.pending,{[key]:record.value});row.pendingWriters![key]=record.writer;row.unresolved![key]=record.writer
      }else if(record.status==='invalid'){
        delete row.pending[key];delete row.pendingWriters![key];invalid[key]=record.writer
      }
    }
  }
  row.values=project(row.values,row.pending)
  if(Object.keys(fields).length)row.protection={owner,revision:revision??crypto.randomUUID(),fields}
  row.invalidProtection=invalid
  return row
}

function splitPreferences(row: CachedPreferences, prior: LogicalPreferences | undefined,
    baselineOverrides: PreferencePatch={}, explicit: ReadonlySet<PreferenceKey>=new Set()) {
  const fields: PreferenceProtection['fields'] = Object.fromEntries(Object.entries(prior?.protection?.fields??{}).map(([k,v])=>[k,{...v}]))
  const legacy: CachedPreferences={...row,pending:{...row.pending},pendingWriters:{...row.pendingWriters},unresolved:{},values:{...row.values}}
  for(const key of preferenceKeys){
    let record=fields[key]
    const marker=row.unresolved?.[key],writer=row.pendingWriters?.[key],value=row.pending[key]
    const protectedField=writerValue(marker)&&marker===writer&&owns(row.pending,key)&&validValue(key,value)
    if(protectedField){
      const isNew=!(record?.status==='unresolved'&&record.writer===writer&&record.value===value)
      if(isNew){
        record={writer:writer!,value,status:'unresolved',baselineVersion:row.confirmed}
        if(owns(baselineOverrides,key)&&validValue(key,baselineOverrides[key]))record.baseline=baselineOverrides[key]
        else if(owns(row.confirmedIntent,key)&&validValue(key,row.confirmedIntent?.[key]))record.baseline=row.confirmedIntent![key]
      }
      const cloud= isNew&&owns(baselineOverrides,key)&&validValue(key,baselineOverrides[key]) ? baselineOverrides[key] :
        owns(row.confirmedIntent,key)&&validValue(key,row.confirmedIntent?.[key]) ? row.confirmedIntent![key] : record!.projected??record!.baseline??null
      legacy.values=project(legacy.values,{[key]:cloud})
      record!.projected=fieldValue(legacy.values,key)
      delete legacy.pending[key];delete legacy.pendingWriters![key]
    }else if(record?.status==='unresolved' || record?.status==='invalid'&&explicit.has(key)){
      // A different explicit writer or its exact acknowledgement has retired
      // the guard; keep its original raw value/writer as inactive metadata.
      record={...record,status:'superseded'}
    }
    if(record?.status==='invalid'){
      delete legacy.pending[key];delete legacy.pendingWriters![key]
      if(!owns(legacy.pending,key))record.projected=fieldValue(legacy.values,key)
    }
    if(record)fields[key]=record
  }
  if(!Object.keys(fields).length){delete legacy.protectionRevision;return {legacy,protection:undefined}}
  const revision=crypto.randomUUID();legacy.protectionRevision=revision
  return {legacy,protection:{owner:row.owner,revision,fields} as PreferenceProtection}
}
export interface JobClearMarker { key: string; owner: string; token: string }
export interface CachedJob { key: string; owner: string; bookId: string; job: Model<'Job'> }
export interface DraftChapterIdentity { sourceId?: string; url?: string; title?: string; normalizedTitle?: string }
export interface CachedChapter { key: string; owner: string; bookId: string; index: number; context: string; content: Model<'ChapterContent'> }
export interface CachedBook { key: string; owner: string; book: Model<'Book'>; toc: Model<'ChapterList'>; rulesVersion?: string }
export interface LocalPosition { key: string; owner: string; base: Model<'Progress'>; index: number; offset: number; dirty: boolean; writer?: string; chapter?: DraftChapterIdentity }
class ReaderDB extends Dexie {
  chapters!: Table<CachedChapter, string>
  books!: Table<CachedBook, string>
  positions!: Table<LocalPosition, string>
  preferences!: Table<CachedPreferences, string>
  jobs!: Table<CachedJob, string>
  jobClears!: Table<JobClearMarker, string>
  preferenceProtections!: Table<PreferenceProtection, string>
  constructor() { super('yreader-offline-v1'); this.version(1).stores({ chapters: 'key, owner, [owner+bookId]', books: 'key, owner' }); this.version(2).stores({ positions: 'key, owner' }); this.version(3).stores({ preferences: 'owner' }); this.version(4).stores({ jobs: 'key, owner' }); this.version(5).stores({ jobClears: 'key, owner' }); this.version(6).stores({ preferenceProtections: 'owner' }).upgrade(async tx=>{
    const preferences=tx.table<CachedPreferences,string>('preferences'),protections=tx.table<PreferenceProtection,string>('preferenceProtections')
    for(const row of await preferences.toArray()){
      const joined=joinPreferences(row.owner,row)
      if(!joined?.protection)continue
      const {protection,invalidProtection,...logical}=joined
      const next=splitPreferences(logical,joined)
      if(next.protection)await protections.put(next.protection)
      await preferences.put(next.legacy)
    }
  }) }
}
export const db = new ReaderDB()

// Reader DTOs are plain data. A spread of a reactive object can still contain
// proxies (progress, TOC rows, etc.) that IndexedDB cannot structured-clone.
export function cacheSnapshot<T>(value: T): T {
  if (value === null || typeof value !== 'object') return value
  const raw = toRaw(value)
  if (isRef(raw)) return cacheSnapshot(raw.value) as T
  if (Array.isArray(raw)) return raw.map(cacheSnapshot) as T
  return Object.fromEntries(Object.entries(raw).map(([k, v]) => [k, cacheSnapshot(v)])) as T
}

export function putPosition(row: LocalPosition) {
  return db.positions.put(cacheSnapshot(row))
}

export function readPreferences(owner: string) {
  return db.transaction('r', [db.preferences,db.preferenceProtections], async () =>
    joinPreferences(owner,await db.preferences.get(owner),await db.preferenceProtections.get(owner)))
}
// Must be called inside one read/write transaction covering both stores.
// In particular, a failed projection put rolls back the protection put too.
export async function writePreferences(row: CachedPreferences, prior: LogicalPreferences | undefined,
    baselineOverrides: PreferencePatch={}, explicit: ReadonlySet<PreferenceKey>=new Set()) {
  const tx=Dexie.currentTransaction
  if(!tx||tx.db!==db||tx.mode!=='readwrite'||!tx.storeNames.includes('preferences')||!tx.storeNames.includes('preferenceProtections'))
    throw new Error('preference protection and legacy projection require one read/write transaction')
  const next=splitPreferences(cacheSnapshot(row),prior,baselineOverrides,explicit)
  if(next.protection)await db.preferenceProtections.put(next.protection)
  await db.preferences.put(next.legacy)
  return joinPreferences(row.owner,next.legacy,next.protection)!
}
const ownerClears = new Map<string, symbol>()
const bookClears = new Map<string, Map<string, symbol>>()

export function readingCacheValidity(owner: string, bookId: string, signal: AbortSignal) {
  const session = getSessionGeneration()
  const ownerClear = ownerClears.get(owner)
  const bookClear = bookClears.get(owner)?.get(bookId)
  return () => {
    throwIfAborted(signal)
    if (session !== getSessionGeneration() || ownerClear !== ownerClears.get(owner) ||
        bookClear !== bookClears.get(owner)?.get(bookId)) {
      throw new DOMException('Aborted', 'AbortError')
    }
  }
}
export const bookKey = (owner: string, bookId: string) => `${owner}:${bookId}`
const chapterKey = (owner: string, bookId: string, index: number) => `${bookKey(owner, bookId)}:${index}`
function hashString64(input: string): string {
  let h1 = 0x811c9dc5, h2 = 0x811c9dc5 ^ 0x9e3779b9
  for (let i = 0; i < input.length; i++) {
    const c = input.charCodeAt(i)
    h1 = Math.imul(h1 ^ c, 0x01000193)
    h2 = Math.imul(h2 ^ (c + i), 0x01000193)
  }
  return (h1 >>> 0).toString(16).padStart(8, '0') + (h2 >>> 0).toString(16).padStart(8, '0')
}
export function contentRulesVersion(rules: readonly Model<'ReplaceRule'>[]): string {
  const active = rules
    .filter(rule => rule.is_enabled && (rule.scope === 'content' || rule.scope === 'all'))
    .sort((a, b) => a.order_index - b.order_index || (a.id < b.id ? -1 : a.id > b.id ? 1 : 0))
    .slice(0, 256) // Same ordered content prefix as repository.MaxReadingRules
  if (!active.length) return 'r1:empty'
  const canonical = JSON.stringify(active.map(r => [r.id, r.order_index, r.pattern, r.replacement]))
  // Retire bodies rendered with the old numeric capture semantics on reconnect.
  const revision = active.some(r => /\$[0-9]/.test(r.replacement)) ? 'r2:' : 'r1:'
  return revision + hashString64(canonical)
}
export const chapterContext = (book: Model<'Book'>, rulesVersion = '') =>
  rulesVersion ? `${book.active_source_id ?? 'none'}:${book.version}:${rulesVersion}` : `${book.active_source_id ?? 'none'}:${book.version}`
export class StaleCachedBookWriteError extends Error {
  constructor() { super('stale cached book write') }
}
export interface PersistCachedBookOptions {
  requireSameBookContext?: boolean
  requireExisting?: boolean
  isCurrent?: () => boolean
  chapter?: {
    index: number
    context: string
    content: Model<'ChapterContent'>
  }
}
export function canUpdateCachedBook(
  existing: CachedBook | undefined,
  incoming: CachedBook,
  requireSameBookContext = false,
): boolean {
  if (incoming.book.book_type === 'online' && incoming.book.active_source_id &&
      incoming.toc.source_id !== incoming.book.active_source_id) {
    return false
  }
  if (!existing) return true
  if (existing.owner !== incoming.owner) return false
  const sameContext = chapterContext(existing.book) === chapterContext(incoming.book)
  if (requireSameBookContext && !sameContext) return false
  // Book versions advance across source switches, even if each source has its own TOC version.
  if (existing.book.version > incoming.book.version) return false
  if (sameContext && existing.toc.source_id === incoming.toc.source_id) {
    const existingVer = existing.toc.source_version
    const incomingVer = incoming.toc.source_version
    if (existingVer != null && (incomingVer == null || existingVer > incomingVer)) return false
  }
  return true
}
export async function persistCachedBook(
  entry: CachedBook,
  options: PersistCachedBookOptions = {},
): Promise<boolean> {
  const { requireSameBookContext = false, requireExisting = false, isCurrent, chapter } = options
  const assertCurrent = () => {
    if (isCurrent && !isCurrent()) throw new StaleCachedBookWriteError()
  }
  assertCurrent()
  const incoming = cacheSnapshot(entry)
  const tables = chapter ? [db.books, db.chapters] : [db.books]
  try {
    let written = false
    await db.transaction('rw', tables, async () => {
      assertCurrent()
      const existing = await db.books.get(incoming.key)
      assertCurrent()
      if (requireExisting && !existing) return
      if (!canUpdateCachedBook(existing, incoming, requireSameBookContext)) return
      const rulesVersion = incoming.rulesVersion ?? existing?.rulesVersion
      const next: CachedBook = {
        ...incoming,
        ...(rulesVersion ? { rulesVersion } : {}),
      }
      if (chapter && chapter.context !== chapterContext(next.book, next.rulesVersion)) return
      await db.books.put(next)
      assertCurrent()
      if (chapter) {
        await db.chapters.put(chapterRow(incoming.owner, incoming.book.id, chapter.index, chapter.context, chapter.content))
        assertCurrent()
      }
      written = true
    })
    return written
  } catch (e) {
    if (e instanceof StaleCachedBookWriteError) return false
    throw e
  }
}
export async function persistBookRulesVersion(
  owner: string,
  book: Model<'Book'>,
  rulesVersion: string,
  isCurrent?: () => boolean,
): Promise<boolean> {
  const assertCurrent = () => {
    if (isCurrent && !isCurrent()) throw new StaleCachedBookWriteError()
  }
  assertCurrent()
  const key = bookKey(owner, book.id)
  const context = chapterContext(book)
  try {
    let written = false
    await db.transaction('rw', db.books, async () => {
      assertCurrent()
      const existing = await db.books.get(key)
      assertCurrent()
      if (!existing || existing.owner !== owner || chapterContext(existing.book) !== context) return
      if (existing.rulesVersion === rulesVersion) { written = true; return }
      await db.books.put(cacheSnapshot({ ...existing, rulesVersion }))
      assertCurrent()
      written = true
    })
    return written
  } catch (e) {
    if (e instanceof StaleCachedBookWriteError) return false
    throw e
  }
}
function chapterRow(owner: string, bookId: string, index: number, context: string, content: Model<'ChapterContent'>): CachedChapter {
  return { key: chapterKey(owner, bookId, index), owner, bookId, index, context, content: cacheSnapshot(content) }
}
export async function putChapter(owner: string, bookId: string, index: number, context: string, content: Model<'ChapterContent'>) {
  const row = chapterRow(owner, bookId, index, context, content)
  // The key is shared across sources. Check the directory and write the body
  // in one transaction so another tab cannot change the book between them.
  await db.transaction('rw', [db.books, db.chapters], async () => {
    const current = await db.books.get(bookKey(owner, bookId))
    if (current && context !== chapterContext(current.book, current.rulesVersion)) return
    await db.chapters.put(row)
  })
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
  await db.transaction('rw', [db.chapters, db.books, db.positions, db.preferences, db.preferenceProtections, db.jobs, db.jobClears], async () => { await db.chapters.where('owner').equals(owner).delete(); await db.books.where('owner').equals(owner).delete(); await db.positions.where('owner').equals(owner).delete(); await db.preferences.delete(owner); await db.preferenceProtections.delete(owner); await db.jobs.where('owner').equals(owner).delete(); await db.jobClears.where('owner').equals(owner).delete(); await db.jobClears.put({key:ownerJobClearKey(owner), owner, token:crypto.randomUUID()}) })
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
    if (options.deletedBook) {
      await db.positions.delete(key)
      await db.jobs.delete(key)
      await db.jobClears.put({key:bookJobClearKey(owner,bookId), owner, token:crypto.randomUUID()})
    } else {
      // Non-deletion cache clears (e.g. source switch) must never destroy an
      // unsynced dirty reading draft written locally or by another tab.
      const stored = await db.positions.get(key)
      if (stored && !stored.dirty) await db.positions.delete(key)
    }
  })
}
