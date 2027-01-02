import { expect, type Page } from '@playwright/test'

export interface V2RequestHeaders {
  'X-YLReader-Account': string
  'X-YLReader-Session': string
  'X-YLReader-CSRF': '1'
  Origin: string
  [key: string]: string
}

/**
 * Resolves V2 browser-session request headers from the authenticated browser
 * context's HttpOnly session cookie via GET /api/v1/auth/me.
 */
export async function v2AuthHeaders(page: Page): Promise<V2RequestHeaders> {
  const me = await page.request.get('/api/v1/auth/me')
  expect(me.ok()).toBeTruthy()
  const sessionId = me.headers()['x-ylreader-session']
  expect(sessionId).toBeTruthy()
  const user = await me.json() as { id?: string }
  expect(user.id).toBeTruthy()
  return {
    'X-YLReader-Account': user.id!,
    'X-YLReader-Session': sessionId!,
    'X-YLReader-CSRF': '1',
    Origin: new URL(page.url()).origin,
  }
}
