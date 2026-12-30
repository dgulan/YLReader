import { describe, expect, it, vi } from 'vitest'
import type { Model } from '@/api/client'
import { createShelfOrganization, defaultShelfOrganization, orderShelf, observeChapters, acknowledgeBook, chapterDelta, checkShelfUpdates } from './shelfOrganization'
const book=(id:string, name:string, total=3, extras:Partial<Model<'Book'>>={}):Model<'Book'>=>({id,name,author:'',book_type:'online',status:'unknown',total_chapters:total,version:1,created_at:'2026-01-01',updated_at:'2026-01-01',...extras})
describe('shelf organization',()=>{
 it('sorts latest_update by publication time even when reading made an older book more recent',()=>{
  const read = book('read','刚读过',3,{latest_chapter_at:'2026-01-01',last_read_at:'2026-04-01',updated_at:'2026-04-01'})
  const fresh = book('fresh','刚更新',3,{latest_chapter_at:'2026-03-01',last_read_at:'2026-02-01',updated_at:'2026-03-01'})
  expect(orderShelf([read,fresh],{...defaultShelfOrganization(),sort:'latest_update'}).map(b=>b.id)).toEqual(['fresh','read'])
 })
 it('keeps exact default order and pins first in stored order, then sorts by date/title',()=>{
  const bs=[book('b','乙',3,{latest_chapter_at:'2026-02-01'}),book('a','甲',3,{last_read_at:'2026-03-01'}),book('c','丙')]
  const s=defaultShelfOrganization()
  expect(orderShelf(bs,s).map(b=>b.id)).toEqual(['b','a','c'])
  expect(orderShelf(bs,{...s,sort:'last_read',pinned:['c']}).map(b=>b.id)).toEqual(['c','a','b'])
  expect(orderShelf(bs,{...s,sort:'latest_update'}).map(b=>b.id)).toEqual(['b','a','c'])
  expect(orderShelf([book('z','Zulu'),book('a','Alpha')],{...s,sort:'title'}).map(b=>b.id)).toEqual(['a','z'])
  expect(bs.map(b=>b.id)).toEqual(['b','a','c'])
 })
 it('suppresses initial and local badges; growth persists until acknowledged',()=>{
  let s=observeChapters(defaultShelfOrganization(),[book('a','甲',20)])
  expect(chapterDelta(book('a','甲',20),s)).toBe(0)
  s=observeChapters(s,[book('a','甲',150)])
  expect(chapterDelta(book('a','甲',150),s)).toBe(130)
  expect(chapterDelta(book('a','甲',150,{book_type:'local'}),s)).toBe(0)
  s=acknowledgeBook(s,book('a','甲',150));expect(chapterDelta(book('a','甲',150),s)).toBe(0)
 })
 it('isolates accounts and handles unavailable storage without losing in-view state',()=>{
  const store=createShelfOrganization(()=>{throw Error('blocked')})
  const s={...defaultShelfOrganization(),sort:'title' as const,pinned:['a']}
  store.write('owner-a',s)
  expect(store.read('owner-a')).toEqual(s)
  expect(store.read('owner-b')).toEqual(defaultShelfOrganization())
  expect(store.read(undefined)).toEqual(defaultShelfOrganization())
 })
 it('bounds refresh concurrency at two, skips local/needs-source, and counts individual failure',async()=>{
  const bs=[book('a','甲'),book('b','乙'),book('c','丙'),book('l','本地',3,{book_type:'local'}),book('n','缺源',3,{needs_source:true})]
  let active=0,peak=0
  const refresh=vi.fn(async(id:string,signal:AbortSignal)=>{expect(signal.aborted).toBe(false);active++;peak=Math.max(peak,active);await Promise.resolve();active--;if(id==='b')throw Error('failed');return {total:5}})
  const result=await checkShelfUpdates(bs,new AbortController().signal,refresh,()=>{})
  expect(peak).toBe(2);expect(refresh.mock.calls.map(c=>c[0])).toEqual(['a','b','c']);expect(result).toEqual({done:3,total:3,updated:2,failed:1})
 })
 it('does not start more refreshes after abort',async()=>{
  const c=new AbortController(),bs=['a','b','c'].map(id=>book(id,id))
  const refresh=vi.fn(async()=>{c.abort();return {total:5}})
  await checkShelfUpdates(bs,c.signal,refresh,()=>{})
  expect(refresh).toHaveBeenCalledTimes(1)
 })
})
