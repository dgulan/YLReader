import { ApiError } from "./client"
import { BrowserSessionError } from './browserSessionV2'
import { RequestDeadlineError } from './deadline'

export function loginMessage(error: unknown, secure: boolean): string {
  if (!secure) return '当前连接不受信任。请使用证书受信且地址正确的 HTTPS 入口。'
  if (error instanceof RequestDeadlineError) return '登录请求超时，结果尚未确认。请检查连接后重试。'
  if (error instanceof BrowserSessionError || error instanceof ApiError) {
    const code = error instanceof ApiError ? error.code : error.message
    if (code === 'auth_lock_timeout') return '其他标签页正在处理登录或会话操作，等待超时。请稍后重试。'
    switch (error.status) {
      case 400: return '登录输入格式不正确。'
      case 401: return '用户名或密码不正确。'
      case 403: return '登录安全校验未通过。请使用部署时配置的 HTTPS 地址打开本页。'
      case 409: return '账号或会话已变化，请重新打开登录页确认。'
      case 429: return '登录尝试过多，请稍后再试。'
    }
    if (error.status >= 500) return '登录服务暂不可用，请稍后再试。'
  }
  return '无法确认登录结果。请检查网络、HTTPS 地址和服务状态。'
}
export function emptySearchMessage(total: number, failures: number): string | null {
  if (total > 0) return null
  if (failures > 0) return '暂未收到匹配结果，且有书源搜索失败。请查看失败详情。'
  return '没有找到结果，试试其他关键词或书源'
}
