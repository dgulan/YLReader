import { describe, expect, it } from 'vitest'
import type { Model } from '@/api/client'
import { directoryEntries } from './directoryEntries'

const rows = [
  { id: 1, is_volume: true, title: '上卷' },
  { id: 2, chapter_index: 0, title: '第一章　 归来' },
  { id: 3, chapter_index: 1, title: '第二章\t\n山路' },
  { id: 4, is_volume: true, title: '下卷' },
  { id: 5, chapter_index: 2, title: '第三章 风起' },
] as Model<'ChapterList'>['items']

describe('TestOPT15DirectoryWhitespace', () => {
  it('stored_multiple_spaces', () => {
    const got = directoryEntries(rows, '第一章 归来', false)
    expect(got.map(x => x.id), 'OPT15_DIRECTORY_WHITESPACE: stored spaces').toEqual([0])
    expect(got[0]?.label).toBe('第一章　 归来')
  })
  it('stored_line_wrap', () => {
    const got = directoryEntries(rows, '第二章 山路', false)
    expect(got.map(x => x.id), 'OPT15_DIRECTORY_WHITESPACE: stored line wrap').toEqual([1])
    expect(got[0]?.label).toBe('第二章\t\n山路')
  })
  it('typed_multiple_spaces', () => {
    expect(directoryEntries(rows, '第三章   风起', true).map(x => x.id), 'OPT15_DIRECTORY_WHITESPACE: input spaces').toEqual([2])
  })
  it('unfiltered_control', () => {
    expect(directoryEntries(rows, ' ', true).map(x => x.id)).toEqual(['v:4', 2, 'v:1', 1, 0])
  })
  it('literal_separator_control', () => {
    expect(directoryEntries(rows, '第一章归来', false)).toEqual([])
    expect(directoryEntries(rows, '山路', false).map(x => x.id)).toEqual([1])
  })
})
