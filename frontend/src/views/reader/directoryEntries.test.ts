import { expect, it } from 'vitest'
import type { Model } from '@/api/client'
import { directoryEntries } from './directoryEntries'

it('filters by normalized chapter title and preserves volume headings in reversed order', () => {
  const rows = [
    { id: 1, is_volume: true, title: '前卷' },
    { id: 2, chapter_index: 0, title: '第一章 ＡＢＣ' },
    { id: 3, chapter_index: 1, title: '第二章 山路' },
    { id: 4, is_volume: true, title: '后卷' },
    { id: 5, chapter_index: 2, title: '第三章 星月' },
  ] as Model<'ChapterList'>['items']
  expect(directoryEntries(rows, ' abc ', false).map(row => row.id)).toEqual([0])
  expect(directoryEntries(rows, '第二章', true).map(row => row.id)).toEqual([1])
  expect(directoryEntries(rows, '', true).map(row => row.id)).toEqual(['v:4', 2, 'v:1', 1, 0])
})

const sparseRows = [
  { id: 123, is_volume: true, title: '卷 123' },
  { id: 2, chapter_index: 0, title: '开篇' },
  { id: 3, chapter_index: 6, title: '第七章' },
  { id: 4, chapter_index: 11, title: '旧事 第123章 与007' },
  { id: 5, is_volume: true, title: '第二卷' },
  { id: 6, chapter_index: 122, title: '第一百二十三章 终局' },
  { id: 7, chapter_index: 899, title: '附录 0、123话' },
] as Model<'ChapterList'>['items']
it('matches explicit 1-based logical chapter numbers despite sparse array positions and normalized full-width input',()=>{
  expect(directoryEntries(sparseRows,'1',false).map(r=>r.id)).toEqual([0,11,899])
  for(const q of ['123','第123章','第 123 章','１２３','第１２３章','第　１２３　章']){
    const matched=directoryEntries(sparseRows,q,false)
    expect(matched.some(r=>r.id===122)).toBe(true)
    expect(matched.every(r=>!r.disabled)).toBe(true)
  }
  expect(directoryEntries(sparseRows,'2',false).some(r=>r.id===122)).toBe(false)
  expect(directoryEntries(sparseRows,'123',false).map(r=>r.id)).toEqual([11,122,899])
  expect(directoryEntries(sparseRows,'123',true).map(r=>r.id)).toEqual([899,122,11])
})
it('does not duplicate a title and logical number match; keeps volume headings only without search',()=>{
  const rows=[...sparseRows.slice(0,5),{id:6,chapter_index:122,title:'第123章 终局'},sparseRows[6]!] as Model<'ChapterList'>['items']
  expect(directoryEntries(rows,'第123章',false).map(r=>r.id)).toEqual([11,122])
  expect(directoryEntries(rows,'  ',true).map(r=>r.id)).toEqual(['v:5',899,122,'v:123',11,6,0])
  expect(directoryEntries(rows,'123',false).some(r=>r.id==='v:123')).toBe(false)
})
it('keeps literal title matches but never interprets invalid or unsafe chapter numbers as logical indices',()=>{
  expect(directoryEntries(sparseRows,'007',false).map(r=>r.id)).toEqual([11])
  expect(directoryEntries(sparseRows,'0',false).map(r=>r.id)).toEqual([11,899])
  expect(directoryEntries(sparseRows,'123话',false).map(r=>r.id)).toEqual([899])
  for(const q of ['第0章','第007章','-1','12.3','第123','123章','9007199254740992']){
    expect(directoryEntries(sparseRows,q,false).some(r=>r.id===122||r.id===6||r.id===0)).toBe(false)
  }
})

it('searches the projected title and marks stale overrides without changing the logical title', () => {
  const row = { ...sparseRows[1]!, display_title: '新标题', override_status: 'stale' as const }
  expect(directoryEntries([row], '新标题', false)[0]?.label).toBe('新标题（覆盖已失效）')
  expect(row.title).toBe('开篇')
})
