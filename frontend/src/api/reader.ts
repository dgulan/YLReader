import { currentProfile, loginSession, request, requestJsonDocument, requestSearchStream, jsonBody, type Model } from './client'
const id = encodeURIComponent

const sourceRawUpdates = new WeakMap<object, { rules?: string; header?: string }>()
export function preserveSourceUpdate(data: Model<'SourceUpdate'>, raw: { rules?: string; header?: string }) {
  sourceRawUpdates.set(data, raw)
  return data
}
export function preserveSourceCreate(data:Model<'SourceCreate'>,raw:{rules:string;header:string}){sourceRawUpdates.set(data,raw);return data}
function sourceUpdateBody(data: Model<'SourceUpdate'>|Model<'SourceCreate'>): RequestInit {
  const raw = sourceRawUpdates.get(data)
  if (!raw) return jsonBody(data)
  const metadata = JSON.stringify({ ...data, rules: undefined, header: undefined })
  return { headers: { 'Content-Type': 'application/json' }, body: metadata.slice(0, -1) +
    (raw.rules === undefined ? '' : ',"rules":' + raw.rules) +
    (raw.header === undefined ? '' : ',"header":' + raw.header) + '}' }
}
export function sourceImportBody(data: string, dry_run: boolean, conflict_mode: 'skip' | 'overwrite') {
  return JSON.stringify({ format: 'legado_json', data, dry_run, conflict_mode })
}

export const api = {
  replaceRules: (signal?: AbortSignal) => request<Model<'ReplaceRule'>[]>('/replace-rules', { signal }),
  createReplaceRule: (data: Model<'ReplaceRuleCreate'>) => request<Model<'ReplaceRule'>>('/replace-rules', { method: 'POST', ...jsonBody(data) }),
  updateReplaceRule: (ruleId: string, data: Model<'ReplaceRuleUpdate'>) => request<Model<'ReplaceRule'>>(`/replace-rules/${id(ruleId)}`, { method: 'PUT', ...jsonBody(data) }),
  deleteReplaceRule: (ruleId: string) => request<void>(`/replace-rules/${id(ruleId)}`, { method: 'DELETE' }),
  cacheBook: (bookId: string, data: Model<'CacheBookRequest'>) => request<Model<'Job'>>(`/books/${id(bookId)}/cache`, { method: 'POST', ...jsonBody(data) }),
  job: (jobId: string) => request<Model<'Job'>>(`/jobs/${id(jobId)}`),
  cancelJob: (jobId: string) => request<void>(`/jobs/${id(jobId)}`, { method: 'DELETE' }),
  settings: (signal?: AbortSignal) => request<Model<'Settings'>>('/settings', { signal }),
  patchSettings: (patch: Model<'SettingsPatch'>, signal?: AbortSignal) => request<Model<'Settings'>>('/settings', { method: 'PATCH', ...jsonBody(patch), signal }),
  me: currentProfile,
  login: loginSession,
  books: (page = 1, q = '', signal?: AbortSignal) => request<Model<'BookPage'>>(`/books?page=${page}&page_size=20&q=${id(q)}`, { signal }),
  book: (bookId: string, signal?: AbortSignal) => request<Model<'Book'>>(`/books/${id(bookId)}`, { signal }),
  updateBook: (bookId: string, data: Model<'BookUpdate'>) => request<Model<'Book'>>(`/books/${id(bookId)}`, { method: 'PATCH', ...jsonBody(data) }),
  deleteBook: (bookId: string) => request<void>(`/books/${id(bookId)}`, { method: 'DELETE' }),
  importBook: (file: File) => request<Model<'BookImportResult'>>(`/books/import?filename=${id(file.name)}`, { method: 'POST', headers: { 'Content-Type': 'application/octet-stream' }, body: file }),
  source: (sourceId: string, signal?: AbortSignal) => requestJsonDocument<Model<'Source'>>(`/sources/${id(sourceId)}`, { signal }),
  createSource: (data: Model<'SourceCreate'>) => request<Model<'Source'>>('/sources', { method: 'POST', ...sourceUpdateBody(data) }),
  exportSources: (ids?: string[]) => requestJsonDocument<Model<'Source'>[]>(`/sources/export${ids?.length ? `?ids=${ids.map(id).join(',')}` : ''}`),
  updateSource: (sourceId: string, data: Model<'SourceUpdate'>) => request<Model<'Source'>>(`/sources/${id(sourceId)}`, { method: 'PUT', ...sourceUpdateBody(data) }),
  deleteSource: (sourceId: string) => request<void>(`/sources/${id(sourceId)}`, { method: 'DELETE' }),
  debugSource: (sourceId: string, data: Model<'DebugRequest'>) => request<Model<'DebugResult'>>(`/sources/${id(sourceId)}/debug`, { method: 'POST', ...jsonBody(data) }),
  mappings: (bookId: string, signal?: AbortSignal) => request<Model<'BookSourceMapping'>[]>(`/books/${id(bookId)}/mappings`, { signal }),
  addMapping: (bookId: string, data: Model<'MappingCreate'>, signal?: AbortSignal) => request<Model<'BookSourceMapping'>>(`/books/${id(bookId)}/mappings`, { signal, method: 'POST', ...jsonBody(data) }),
  deleteMapping: (bookId: string, mappingId: string) => request<void>(`/books/${id(bookId)}/mappings/${id(mappingId)}`, { method: 'DELETE' }),
  setChapterOverride: (bookId: string, chapterIndex: number, data: Model<'ChapterOverrideCreate'>, signal?: AbortSignal) => request<Model<'ChapterOverride'>>(`/books/${id(bookId)}/chapters/${chapterIndex}/override`, { method: 'POST', signal, ...jsonBody(data) }),
  deleteChapterOverride: (bookId: string, chapterIndex: number, signal?: AbortSignal, revision?: string) =>
    request<void>(`/books/${id(bookId)}/chapters/${chapterIndex}/override`, {
      method: 'DELETE', signal, headers: revision ? { 'X-YLReader-Override-Revision': revision } : undefined,
    }),
  switchSource: (bookId: string, data: Model<'SwitchSourceRequest'>, signal?: AbortSignal) => request<Model<'SwitchSourceResult'>>(`/books/${id(bookId)}/switch-source`, { method: 'POST', signal, ...jsonBody(data) }),
  sources: (page = 1, q = '', options?: { enabled?: boolean; signal?: AbortSignal }) =>
    request<Model<'SourcePage'>>(`/sources?page=${page}&page_size=100&q=${id(q)}${options?.enabled === undefined ? '' : '&enabled=' + options.enabled}`, { signal: options?.signal }),
  importSources: (data: string, dry_run: boolean, conflict_mode: 'skip' | 'overwrite' = 'skip') => request<Model<'ImportResult'>>('/sources/import', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: sourceImportBody(data, dry_run, conflict_mode) }),
  importSourcesFromUrl: (url: string, dry_run: boolean, conflict_mode: 'skip' | 'overwrite' = 'skip', binding?: Pick<Model<'ImportURLRequest'>, 'expected_payload_sha256' | 'overwrite_urls'>) => request<Model<'ImportResult'>>('/sources/import-url', { method: 'POST', ...jsonBody({ url, dry_run, conflict_mode, ...binding }) }),
  search: (keyword: string, signal?: AbortSignal, onGroup?: (group: Model<'SearchGroup'>) => void, onProbe?: (searched: number) => void, sourceIds?: readonly string[]) => {
    const dedup = [...new Set((sourceIds ?? []).map(value => value.trim()).filter(Boolean))]
    if (dedup.length > 200) throw new RangeError('Too many explicit search sources')
    const path = '/search?keyword=' + id(keyword) + (onGroup && onProbe ? '&scan=true' : '') + (dedup.length ? '&source_ids=' + dedup.map(id).join(',') : '')
    return onGroup ? requestSearchStream(path, signal, onGroup, onProbe) : request<Model<'SearchResponse'>>(path, { signal })
  },
  addBook: (book: Model<'SearchBook'>, signal?: AbortSignal) => request<Model<'Book'>>('/books', { method: 'POST', signal, ...jsonBody({ source_id: book.source_id, book_url: book.book_url, name: book.name, author: book.author ?? '', cover_url: book.cover_url ?? null }) }),
  chapters: (bookId: string, refresh = false, sourceId?: string, signal?: AbortSignal) => request<Model<'ChapterList'>>(`/books/${id(bookId)}/chapters?refresh=${refresh}${sourceId ? `&source_id=${id(sourceId)}` : ''}`, { signal }),
  content: (bookId: string, index: number, signal?: AbortSignal, refresh = false) =>
    request<Model<'ChapterContent'>>(`/books/${id(bookId)}/content?chapter_index=${index}${refresh ? '&refresh=true' : ''}`, { signal, cache: 'no-store' }),
  progress: (bookId: string, signal?: AbortSignal) => request<Model<'Progress'>>(`/books/${id(bookId)}/progress`, { signal }),
  bookmarks: (bookId: string) => request<Model<'Bookmark'>[]>(`/books/${id(bookId)}/bookmarks`),
  createBookmark: (bookId: string, data: Model<'BookmarkCreate'>) => request<Model<'Bookmark'>>(`/books/${id(bookId)}/bookmarks`, { method: 'POST', ...jsonBody(data) }),
  deleteBookmark: (bookmarkId: string) => request<void>(`/bookmarks/${id(bookmarkId)}`, { method: 'DELETE' }),
  saveProgress: (bookId: string, data: Model<'ProgressUpdate'>, version: number, signal?: AbortSignal) => request<Model<'Progress'>>(`/books/${id(bookId)}/progress`, { method: 'PUT', signal, ...jsonBody(data), headers: { 'Content-Type': 'application/json', 'If-Match': `"${version}"` } }),
}
