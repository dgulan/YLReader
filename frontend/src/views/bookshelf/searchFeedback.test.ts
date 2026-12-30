import { expect, it } from 'vitest'
import { ApiError, type Model } from '@/api/client'
import { searchCompletionMessage, searchErrorMessage, searchFailureSummary } from './searchFeedback'

const failure = { source_id:'private-source', code:'source_request_failed', message:'synthetic upstream detail' }
function result(groups: number, failures = 0): Model<'SearchResponse'> {
  return {
    keyword:'fixture', total:0,
    groups: Array.from({length:groups}, (_, n) => ({source_id:String(n), source_name:'fixture', items:[]})),
    failures: Array.from({length:failures}, () => failure),
  }
}
it('separates all failed, no sources, verified no match, and mixed no-match from success', () => {
  expect(searchCompletionMessage(result(0), 0)).toContain('没有可搜索的书源')
  expect(searchCompletionMessage(result(1), 0)).toContain('没有找到匹配')
  expect(searchCompletionMessage(result(1, 1), 0)).toContain('部分书源失败')
  expect(searchCompletionMessage(result(0, 1), 0)).toContain('没有书源成功返回')
  expect(searchCompletionMessage(result(2, 1), 1)).toContain('找到 1 本')
})
it('reports local congestion separately from source timeouts', () => {
  expect(searchFailureSummary([{ code: 'service_unavailable' }, { code: 'sandbox_timeout' }])).toEqual([
    { label: '搜索服务暂不可用，请稍后重试', count: 1 }, { label: '书源处理超时', count: 1 },
  ])
})
it('groups stable codes, folds unknown codes and excludes all server text and source IDs', () => {
  const groups=searchFailureSummary([failure, {...failure, code:'unsafe_url'}, failure, {...failure, code:'unknown synthetic'}])
  expect(groups).toEqual([
    {label:'无法获取书源响应',count:2},{label:'书源请求受到安全限制',count:1},{label:'其他书源搜索失败',count:1},
  ])
  expect(JSON.stringify(groups)).not.toMatch(/private-source|synthetic|429|503/)
})
it('distinguishes auth, service failure and incomplete responses without exposing server messages', () => {
  expect(searchErrorMessage(new ApiError(401,'fixture secret',null))).toContain('重新登录')
  expect(searchErrorMessage(new ApiError(503,'fixture secret',null))).toContain('服务暂不可用')
  expect(searchErrorMessage(new ApiError(200,'invalid_stream_event',null))).toContain('未完整结束')
  expect(searchErrorMessage(new TypeError('fixture secret'))).not.toContain('fixture secret')
})
