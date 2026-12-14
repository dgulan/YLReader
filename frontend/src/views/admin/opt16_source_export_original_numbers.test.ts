import { afterEach, describe, expect, it, vi } from 'vitest'
import { setSession } from '@/api/client'
import { exportSourcesBundle } from './sourceManage'

function fetchDocument(body: string) {
  setSession({ access_token: 'fixture-a', refresh_token: 'fixture-r', token_type: 'Bearer', expires_in: 600,
    user: { id: 'fixture-exporter', username: 'reader', role: 'user', token_version: 1, created_at: '' } })
  const fetcher = vi.fn(async (_path: string, _options?: RequestInit) =>
    new Response(body, { status: 200, headers: { 'Content-Type': 'application/json' } }))
  vi.stubGlobal('fetch', fetcher)
  return fetcher
}
afterEach(() => { setSession(null); vi.unstubAllGlobals() })

describe('TestOPT16SourceExportOriginalNumbers', () => {
  it('preserves_big_integer_fields_in_download', async () => {
    const source = '[{"bookSourceUrl":"https://source-export.fixture.invalid","large":9223372036854775807}]'
    const mock = fetchDocument(source)
    const got = await exportSourcesBundle()
    expect(got.json, 'OPT16_SOURCE_EXPORT_RAW: exported integer was rounded').toContain('"large":9223372036854775807')
    expect(got.count).toBe(1)
    expect(mock).toHaveBeenCalledOnce()
    expect(mock.mock.calls[0]?.[0]).toBe('/api/v1/sources/export')
    expect(new Headers(mock.mock.calls[0]?.[1]?.headers).get('Authorization')).toBe('Bearer fixture-a')
  })
  it('preserves_decimal_tag_and_exponent_spelling', async () => {
    const source = '[{"rate":1.2300,"opaque":[-0,1.00e+2]},{"rate":7}]'
    fetchDocument(source)
    const got = await exportSourcesBundle(['a', 'b'])
    expect(got.json, 'OPT16_SOURCE_EXPORT_RAW: numeric tokens changed').toContain('"opaque":[-0,1.00e+2]')
    expect(got.json).toContain('"rate":1.2300')
    expect(got.count).toBe(2)
  })
  it('retains_normal_array_and_invalid_json_controls', async () => {
    const expected = [{ bookSourceUrl: 'https://source-export.fixture.invalid', bookSourceName: '测试' }]
    fetchDocument(JSON.stringify(expected))
    const got = await exportSourcesBundle()
    expect(JSON.parse(got.json)).toEqual(expected)
    fetchDocument('not json')
    await expect(exportSourcesBundle()).rejects.toMatchObject({ status: 200, code: 'invalid_json' })
  })
})
