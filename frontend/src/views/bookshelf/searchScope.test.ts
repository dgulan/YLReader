import { expect, it } from 'vitest'
import type { Model } from '@/api/client'
import { buildSearchScopeOptions, isSearchableSource, resolveSearchScope, SEARCH_SOURCE_LIMIT } from './searchScope'

const source=(id:string,group='',failure=0,rules:unknown={search:{searchUrl:'url',bookList:'list'}},extra:Partial<Model<'Source'>>={}):Model<'Source'>=>({
  id,book_source_name:'源 '+id,book_source_url:'https://fixture.invalid/'+id,book_source_group:group,book_source_type:0,enabled:true,weight:1,version:1,created_at:'',updated_at:'',failure_count:failure,rules:rules as Model<'Source'>['rules'],...extra
})
it('matches nested and legacy string rules, rejects malformed/disabled/local sources without throwing',()=>{
  for(const rules of [
    {search:{searchUrl:'u',bookList:'l'}},
    {searchUrl:'u',ruleSearchList:'l'},
    {searchUrl:'u',ruleSearch:{bookList:'l'}},
    {search:{searchUrl:'  ',bookList:null},searchUrl:'u',ruleSearchList:' ',ruleSearch:{bookList:'l'}},
  ]) expect(isSearchableSource(source('a','',0,rules))).toBe(true)
  for(const rules of [null,[],42,'str',{}, {searchUrl:'u'}, {searchUrl:' ',ruleSearchList:'x'}, {searchUrl:1,ruleSearchList:'l'}, {searchUrl:'u',ruleSearchList:{x:'l'}}]) expect(isSearchableSource(source('a','',0,rules))).toBe(false)
  expect(isSearchableSource(source('a','',0,undefined,{enabled:false}))).toBe(false)
  expect(isSearchableSource(source('a','',0,undefined,{book_source_type:3}))).toBe(false)
})
it('aggregates groups without sentinel collisions, preserves source order, and resolves healthy/group/single',()=>{
  const rows=[source('a','  甲 '),source('b','甲',3),source('c',''),source('d','ungrouped'),source('e','name:甲',1),source('f','甲',0,{},{}),source('a','甲')]
  const options=buildSearchScopeOptions(rows)
  expect(options.healthyIds).toEqual(['a','c','d']);expect(options.failingCount).toBe(2)
  expect(options.groups.map(g=>[g.label,g.count])).toEqual([['甲',2],['未分组',1],['ungrouped',1],['name:甲',1]])
  expect(new Set(options.groups.map(g=>g.value)).size).toBe(4)
  expect(options.sources.map(s=>s.id)).toEqual(['a','b','c','d','e'])
  expect(resolveSearchScope(rows,'all')).toEqual({mode:'all',sourceIds:undefined,label:'全部启用书源',count:undefined,truncated:false})
  expect(resolveSearchScope(rows,'healthy').sourceIds).toEqual(['a','c','d'])
  expect(resolveSearchScope(rows,options.groups[0]!.value).sourceIds).toEqual(['a','b'])
  expect(resolveSearchScope(rows,'source:b').sourceIds).toEqual(['b'])
  for(const v of ['source:f','group:missing','unknown']) expect(resolveSearchScope(rows,v).empty).toBe(true)
  expect(resolveSearchScope([source('b','',1)],'healthy').empty).toBe(true)
})
it('caps explicit healthy and grouped IDs at 200, leaves all uncapped, marks truncation',()=>{
  const rows=Array.from({length:205},(_,i)=>source('s'+i,'同组'))
  expect(SEARCH_SOURCE_LIMIT).toBe(200)
  for(const v of ['healthy',buildSearchScopeOptions(rows).groups[0]!.value]){
    const scope=resolveSearchScope(rows,v)
    expect(scope.truncated).toBe(true);expect(scope.count).toBe(200)
    expect(scope.sourceIds).toEqual(rows.slice(0,200).map(r=>r.id))
  }
  expect(resolveSearchScope(rows,'all').sourceIds).toBeUndefined()
})
