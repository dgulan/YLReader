import { describe,expect,it } from 'vitest'
import type { Model } from '@/api/client'
import { healthTargetIds, classifySourceHealth, failedHealthIds } from './sourceHealthCheck'
const source=(id:string,enabled=true,type=0)=>({id,enabled,book_source_type:type}) as Model<'Source'>
const group=(id:string)=>({source_id:id,source_name:id,items:[{source_id:id,book_url:'https://fixture.invalid/book',name:'合成'}]})
describe('source health',()=>{
 it('targets only enabled nonbuiltins, deduplicates and caps at 100',()=>{
  expect(healthTargetIds([source('a'),source('a'),source('b',false),source('c',true,3)])).toEqual(['a'])
  expect(healthTargetIds(Array.from({length:110},(_,i)=>source(String(i))))).toHaveLength(100)
 })
 it('classifies hit, reported error and no-hit distinctly; outside IDs ignored; hit wins ambiguous failure',()=>{
  const rows=classifySourceHealth(['a','b','c'],{keyword:'斗破',total:1,groups:[group('a'),group('outside')],failures:[{source_id:'b',code:'source_timeout',message:'slow'},{source_id:'a',code:'source_timeout',message:'ambiguous'},{source_id:'outside',code:'x',message:'x'}]})
  expect(rows.map(r=>[r.id,r.status])).toEqual([['a','hit'],['b','failed'],['c','nohit']])
  expect(rows[1]?.reason).toContain('超时')
  expect(failedHealthIds(rows,[source('a'),source('b'),source('c')])).toEqual(['b'])
  expect(failedHealthIds(rows,[source('b',false),source('c')])).toEqual([])
 })
})

it('accepts a valid response with omitted failures as no-hit, never fails closed into disable',()=>{
 const result={keyword:'斗破',total:0,groups:[]} as unknown as Model<'SearchResponse'>
 expect(classifySourceHealth(['a'],result)).toEqual([{id:'a',status:'nohit'}])
})
