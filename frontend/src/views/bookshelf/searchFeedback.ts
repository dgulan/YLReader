import { ApiError, type Model } from '@/api/client'

// Only these existing stable codes enter search presentation. Do not trust the
// server's message or display a source ID as a name.
function failureLabel(code: string): string {
  switch (code) {
    case 'service_unavailable': return '搜索服务暂不可用，请稍后重试'
    case 'source_request_failed': return '无法获取书源响应'
    case 'source_timeout':
    case 'sandbox_timeout': return '书源处理超时'
    case 'unsupported_rule': return '不支持该书源的搜索规则'
    case 'rule_execution_failed':
    case 'sandbox_panic': return '书源规则执行失败'
    case 'response_too_large':
    case 'sandbox_output_limit': return '书源响应或规则输出超限'
    case 'unsafe_url':
    case 'blocked_private_address':
    case 'redirect_limit': return '书源请求受到安全限制'
    case 'not_found':
    case 'source_disabled': return '书源不可用或已停用'
    default: return '其他书源搜索失败'
  }
}

export function searchFailureSummary(failures: readonly Pick<Model<'SearchFailure'>, 'code'>[]) {
  const counts = new Map<string, number>()
  for (const item of failures) {
    const label = failureLabel(item.code)
    counts.set(label, (counts.get(label) ?? 0) + 1)
  }
  return [...counts].map(([label, count]) => ({ label, count }))
}

export function searchCompletionMessage(result: Model<'SearchResponse'>, matches: number): string {
  const failures = result.failures?.length ?? 0
  const groups = result.groups.length
  if (matches > 0) return '搜索结束，找到 ' + matches + ' 本' + (failures ? '，部分书源失败。' : '。')
  if (failures > 0 && groups === 0) return '搜索结束，没有书源成功返回。请查看失败详情后重试。'
  if (failures > 0) return '搜索结束，未找到匹配书籍，部分书源失败。请查看失败详情。'
  if (groups === 0) return '没有可搜索的书源。请在书源管理中启用书源。'
  return '搜索结束，没有找到匹配书籍。试试其他关键词。'
}

export function searchErrorMessage(error: unknown): string {
  if (error instanceof ApiError) {
    if (error.status === 401) return '登录已失效，请重新登录。'
    if (error.status === 403) return '搜索请求未通过验证。请检查登录状态后重试。'
    if (error.status === 429) return '搜索请求过于频繁，请稍后重试。'
    if (error.status >= 500) return '搜索服务暂不可用，请稍后重试。'
  }
  return '搜索未完整结束，请重试。'
}
