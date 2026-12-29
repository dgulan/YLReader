import type { Model } from '@/api/client'

function directorySearchKey(text: string) {
  return text.normalize('NFKC').trim().toLowerCase().replace(/\s+/gu, ' ')
}

// The query is already normalized. Match explicit 1-based Arabic numbers
// without treating volume IDs, array positions or ambiguous formats as chapters.
function parseChapterNumberQuery(term: string): number | null {
  const match = /^(?:([1-9]\d*)|第 ?([1-9]\d*) ?章)$/u.exec(term)
  if (!match) return null
  const number = Number(match[1] ?? match[2])
  return Number.isSafeInteger(number) ? number : null
}

export function directoryEntries(chapters: Model<'ChapterList'>['items'], query: string, newestFirst: boolean) {
  const term = directorySearchKey(query)
  const chapterNumber = parseChapterNumberQuery(term)
  const targetChapterIndex = chapterNumber === null ? null : chapterNumber - 1
  const entries = chapters.map(chapter => ({
    id: chapter.is_volume ? 'v:' + chapter.id : chapter.chapter_index!,
    label: (chapter.display_title ?? chapter.title) + (chapter.override_status === 'stale' ? '（覆盖已失效）' : ''),
    disabled: chapter.is_volume,
  }))
  const volumes: (typeof entries)[] = [[]]
  for (const entry of entries) {
    if (entry.disabled) {
      if (!term) volumes.push([entry])
    } else if (!term || directorySearchKey(entry.label).includes(term) || (targetChapterIndex !== null && entry.id === targetChapterIndex)) {
      volumes.at(-1)!.push(entry)
    }
  }
  if (!newestFirst) return volumes.flat()
  return volumes.reverse().flatMap(volume => {
    if (!volume[0]?.disabled) return volume.reverse()
    const [heading, ...chapters] = volume
    return [heading!, ...chapters.reverse()]
  })
}
