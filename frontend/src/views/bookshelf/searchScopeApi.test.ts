import { afterEach, expect, it, vi } from 'vitest'
import { api } from '@/api/reader'
import { request, requestSearchStream } from '@/api/client'
vi.mock('@/api/client',()=>({
  currentProfile:vi.fn(),loginSession:vi.fn(),request:vi.fn(),requestJsonDocument:vi.fn(),requestSearchStream:vi.fn(),jsonBody:vi.fn()
}))
afterEach(()=>vi.clearAllMocks())
it('omits source_ids for legacy and empty normalized selections in JSON and streaming',()=>{
  api.search('篮球')
  api.search('篮球',undefined,undefined,undefined,[' ',''])
  const expected='/search?keyword='+encodeURIComponent('篮球')
  expect(request).toHaveBeenNthCalledWith(1,expected,{signal:undefined})
  expect(request).toHaveBeenNthCalledWith(2,expected,{signal:undefined})
  const cb=vi.fn(), probe=vi.fn()
  api.search('篮球',undefined,cb,probe,[])
  expect(requestSearchStream).toHaveBeenCalledWith(expected+'&scan=true',undefined,cb,probe)
})
it('encodes each trimmed unique source ID, preserving order and scan contract',()=>{
  const cb=vi.fn(), probe=vi.fn(), signal=new AbortController().signal
  api.search('a b',signal,cb,probe,[' a ','b','a','',' c&d '])
  expect(requestSearchStream).toHaveBeenCalledExactlyOnceWith('/search?keyword=a%20b&scan=true&source_ids=a,b,c%26d',signal,cb,probe)
  api.search('a',signal,undefined,undefined,['a','b'])
  expect(request).toHaveBeenCalledExactlyOnceWith('/search?keyword=a&source_ids=a,b',{signal})
})
it('does not dispatch more than 200 explicit IDs',()=>{
  expect(()=>api.search('a',undefined,undefined,undefined,Array.from({length:201},(_,i)=>'s'+i))).toThrow()
  expect(request).not.toHaveBeenCalled()
})
