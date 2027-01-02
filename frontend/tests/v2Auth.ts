import { expect, type Page } from '@playwright/test'

export interface V2RequestHeaders {
  'X-YLReader-Account': string
  'X-YLReader-Session': string
  'X-YLReader-CSRF': '1'
  Origin: string
  [key: string]: string
}

export interface SyntheticV2AccountOptions {
  id?: string
  username?: string
  role?: 'admin' | 'user'
  device?: string
  created_at?: string
}

/**
 * Builds a valid V2 GET /api/v1/auth/me synthetic fulfillment payload with the
 * strict UUID X-YLReader-Session receipt required by BrowserSessionV2.
 */
export function syntheticV2MeResponse(options: SyntheticV2AccountOptions = {}) {
  const id = options.id ?? '00000000-0000-4000-8000-000000000001'
  const device = options.device ?? '10000000-0000-4000-8000-000000000001'
  return {
    status: 200,
    headers: { 'X-YLReader-Session': device },
    json: {
      id,
      username: options.username ?? 'synthetic',
      role: options.role ?? 'user',
      created_at: options.created_at ?? '2026-11-13T00:00:00Z',
    },
  }
}

/**
 * Registers a synthetic V2 /api/v1/auth/me route for UI-only mocked E2E specs.
 */
export async function installSyntheticV2Session(page: Page, options: SyntheticV2AccountOptions = {}) {
  await page.route('**/api/v1/auth/me', route => route.fulfill(syntheticV2MeResponse(options)))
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
