import type { Model } from '@/api/client'
import type { DraftChapterIdentity, LocalPosition } from '@/db/chapters'
export function remoteProgressState(base: Model<'Progress'>, remote: Model<'Progress'>): 'invalid' | 'unchanged' | 'advanced' {
  if (remote.book_id !== base.book_id || !Number.isSafeInteger(remote.version) || remote.version < base.version || !Number.isSafeInteger(remote.chapter_index) || remote.chapter_index < 0 || !Number.isSafeInteger(remote.char_offset) || remote.char_offset < 0) return 'invalid'
  return remote.version === base.version ? 'unchanged' : 'advanced'
}
export interface UnconfirmedPut { version: number; index: number; offset: number; at: string }
// The server's current row is exactly what this reader submitted on that base:
// version, position and client timestamp. Continuing from it discards nothing,
// so it is not a conflict with another device.
export function isOwnPut(puts: readonly UnconfirmedPut[], remote: Model<'Progress'>) {
  return puts.some(put => remote.version === put.version + 1 && remote.chapter_index === put.index &&
    remote.char_offset === put.offset && Date.parse(remote.client_updated_at ?? '') === Date.parse(put.at))
}
export type DraftChapterResolution =
  | { status: 'matched'; index: number }
  | { status: 'relocated'; index: number }
  | { status: 'ambiguous' }

// Verify an offline draft's chapter identity against the current directory so a
// TOC reorder that preserved the server's progress version cannot silently apply
// the old chapter's offset to a different chapter.
export function resolveDraftChapter(
  draftIndex: number,
  chapter: DraftChapterIdentity | undefined,
  toc: Model<'ChapterList'>,
): DraftChapterResolution {
  if (!chapter) return { status: 'matched', index: draftIndex }
  const readable = toc.items.filter(c => !c.is_volume)
  if (!readable.length) return { status: 'matched', index: draftIndex }
  if (chapter.sourceId && toc.source_id && chapter.sourceId !== toc.source_id) {
    return { status: 'ambiguous' }
  }
  const hasURL = Boolean(chapter.url?.trim())
  const hasNorm = Boolean(chapter.normalizedTitle?.trim())
  const hasTitle = Boolean(chapter.title?.trim())
  if (!hasURL && !hasNorm && !hasTitle) return { status: 'matched', index: draftIndex }

  const atIndex = readable.find(c => c.chapter_index === draftIndex)
  const matchesRow = (row: Model<'Chapter'> | undefined) => {
    if (!row) return false
    if (hasURL) return row.url === chapter.url
    if (hasNorm && row.normalized_title) return row.normalized_title === chapter.normalizedTitle
    if (hasTitle) return row.title === chapter.title
    return false
  }
  if (matchesRow(atIndex)) return { status: 'matched', index: draftIndex }

  let matches: Model<'Chapter'>[] = []
  if (hasURL) {
    matches = readable.filter(c => c.url && c.url === chapter.url)
  } else if (hasNorm) {
    matches = readable.filter(c => c.normalized_title && c.normalized_title === chapter.normalizedTitle)
  } else if (hasTitle) {
    matches = readable.filter(c => c.title === chapter.title)
  }
  const relocated = matches.length === 1 ? matches[0]?.chapter_index : undefined
  if (typeof relocated === 'number') return { status: 'relocated', index: relocated }
  return { status: 'ambiguous' }
}
export function reconcileProgress(server: Model<'Progress'>, local?: LocalPosition) {
  if (!local?.dirty) return { base: server, index: server.chapter_index, offset: server.char_offset, dirty: false, conflict: undefined }
  // Keep the original optimistic-lock version until the user resolves the conflict.
  // Persisting the newer server version here would silently authorize a local overwrite on reload.
  return { base: local.base, index: local.index, offset: local.offset, dirty: true, conflict: local.base.version === server.version ? undefined : server }
}
