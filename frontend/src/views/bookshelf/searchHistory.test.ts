import { expect, it, vi } from 'vitest'
import { createSearchHistory } from './searchHistory'

function store() {
  const values = new Map<string,string>()
  return { getItem: vi.fn((key:string)=>values.get(key) ?? null), setItem: vi.fn((key:string,value:string)=>{ values.set(key,value) }), removeItem: vi.fn((key:string)=>{ values.delete(key) }) }
}
it('trims, ignores blanks, normalizes de-duplication, promotes latest and truncates to eight', () => {
  const storage=store(), h=createSearchHistory(()=>storage)
  for(let i=0;i<10;i++) h.remember('a','term '+i)
  expect(h.read('a')).toEqual(['term 9','term 8','term 7','term 6','term 5','term 4','term 3','term 2'])
  expect(h.remember('a','  ＴＥＲＭ  ５  ')).toEqual(['ＴＥＲＭ  ５','term 9','term 8','term 7','term 6','term 4','term 3','term 2'])
  expect(h.remember('a','　')).toHaveLength(8)
  expect(createSearchHistory(()=>storage).read('a')).toEqual(h.read('a'))
})
it('isolates owners, clears only the current owner, and never accesses storage without owner', () => {
  const storage=store(), h=createSearchHistory(()=>storage)
  h.remember('a','a term'); h.remember('b','b term')
  expect(h.read('a')).toEqual(['a term']); expect(h.read('b')).toEqual(['b term'])
  expect(h.clear('a')).toEqual([]); expect(h.read('b')).toEqual(['b term'])
  const calls=storage.getItem.mock.calls.length+storage.setItem.mock.calls.length+storage.removeItem.mock.calls.length
  expect(h.read()).toEqual([]); expect(h.remember(undefined,'no')).toEqual([]); expect(h.clear()).toEqual([])
  expect(storage.getItem.mock.calls.length+storage.setItem.mock.calls.length+storage.removeItem.mock.calls.length).toBe(calls)
})
it('falls back to per-owner memory when all storage access throws', () => {
  const h=createSearchHistory(()=>{ throw new Error('denied') })
  expect(h.remember('a','first')).toEqual(['first']); expect(h.remember('b','second')).toEqual(['second'])
  expect(h.read('a')).toEqual(['first']); expect(h.clear('a')).toEqual([]); expect(h.read('a')).toEqual([])
  expect(h.read('b')).toEqual(['second'])
})
it('preserves newest in-memory value when quota/clear fails but old persistent value is readable', () => {
  const storage=store(), h=createSearchHistory(()=>storage)
  h.remember('a','old')
  storage.setItem.mockImplementation(()=>{throw new Error('quota')})
  storage.removeItem.mockImplementation(()=>{throw new Error('denied')})
  expect(h.remember('a','new')).toEqual(['new','old'])
  expect(h.read('a')).toEqual(['new','old']); h.clear('a'); expect(h.read('a')).toEqual([])
})
it('sanitizes malformed and non-string stored entries without throwing', () => {
  const storage=store(), h=createSearchHistory(()=>storage)
  storage.setItem('ylreader:search-history:a','bad json'); expect(h.read('a')).toEqual([])
  storage.setItem('ylreader:search-history:a',JSON.stringify([null,1,'  A  ','ａ','',{},'B']))
  expect(h.read('a')).toEqual(['A','B'])
})
