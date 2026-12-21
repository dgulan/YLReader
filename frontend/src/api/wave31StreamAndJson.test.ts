import { sessionSnapshot } from '@/api/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError, errorText, getSession, request, requestBookCover, setSession, type Model } from './client'
import { api } from './reader'

const makeSession = (token = 'tok-1'): Model<'TokensResponse'> => ({
  access_token: token,
  refresh_token: `${token}-refresh`,
  token_type: 'Bearer',
  expires_in: 900,
  user: { id: 'user-31', username: 'reader31', role: 'user', token_version: 1, created_at: '2026-12-04T00:00:00Z' },
})

const sampleGroup = (id: string, name: string): Model<'SearchGroup'> => ({
  source_id: id,
  source_name: name,
  items: [{ source_id: id, name: '中文测试书', book_url: `https://${id}.fixture.invalid/book` }],
})

beforeEach(() => {
  setSession(makeSession())
})

afterEach(() => {
  setSession(null)
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('CF-0278 search stream protocol consumption and termination', () => {
  it('consumes split UTF-8 chunks, CRLF/blank lines, and a trailing done frame without final newline, releasing reader lock', async () => {
    const g1 = sampleGroup('fast-1', '快源一')
    const finalResult: Model<'SearchResponse'> = { keyword: '中文', groups: [g1], failures: [], total: 1 }
    const enc = new TextEncoder()
    const line1 = enc.encode(JSON.stringify({ type: 'group', group: g1 }) + '\r\n\n')
    const splitAt = line1.findIndex(byte => byte > 127) + 1
    const line2 = enc.encode('{"type":"probe","searched":3}\r\n')
    // Intentionally omit trailing newline on the authoritative done frame
    const trailingDone = enc.encode(JSON.stringify({ type: 'done', result: finalResult }))

    let controller!: ReadableStreamDefaultController<Uint8Array>
    const body = new ReadableStream<Uint8Array>({ start(c) { controller = c } })
    vi.stubGlobal('fetch', vi.fn(async () => new Response(body, {
      status: 200,
      headers: { 'Content-Type': 'Application/X-NDJSON; charset=utf-8' },
    })))

    const onGroup = vi.fn()
    const onProbe = vi.fn()
    const pending = api.search('中文', undefined, onGroup, onProbe)

    controller.enqueue(line1.slice(0, splitAt))
    controller.enqueue(line1.slice(splitAt))
    controller.enqueue(line2)
    controller.enqueue(trailingDone)
    controller.close()

    await expect(pending).resolves.toEqual(finalResult)
    expect(onGroup).toHaveBeenCalledExactlyOnceWith(g1)
    expect(onProbe).toHaveBeenCalledExactlyOnceWith(3)
    expect(body.locked).toBe(false)
  })

  it('preserves partial groups and rejects with sanitized structured error on malformed frames, invalid done payloads, or stream errors without faking done', async () => {
    const g1 = sampleGroup('src-a', '书源甲')
    const enc = new TextEncoder()

    // Case 1: Malformed HTML/JSON mid-stream after partial group
    const cancel1 = vi.fn()
    const body1 = new ReadableStream<Uint8Array>({
      start(c) {
        c.enqueue(enc.encode(JSON.stringify({ type: 'group', group: g1 }) + '\n'))
        c.enqueue(enc.encode('<html><body>SECRET_STREAM_TOKEN_01</body></html>\n'))
        c.close()
      },
      cancel: cancel1,
    })
    vi.stubGlobal('fetch', vi.fn(async () => new Response(body1, {
      status: 200,
      headers: { 'Content-Type': 'application/x-ndjson' },
    })))
    const groups1: Model<'SearchGroup'>[] = []
    const err1 = await api.search('测试', undefined, g => groups1.push(g)).catch(e => e)
    expect(groups1).toEqual([g1])
    expect(err1).toBeInstanceOf(ApiError)
    expect(err1).not.toBeInstanceOf(SyntaxError)
    expect((err1 as ApiError).status).toBe(200)
    expect((err1 as ApiError).data).toBeNull()
    expect(err1.message).not.toContain('SECRET_STREAM_TOKEN_01')
    expect(errorText(err1)).not.toContain('SECRET_STREAM_TOKEN_01')
    expect(errorText(err1)).not.toContain('<html>')
    expect(body1.locked).toBe(false)

    // Case 2: Invalid done payload (result: null) must not resolve as success
    const body2 = new ReadableStream<Uint8Array>({
      start(c) {
        c.enqueue(enc.encode(JSON.stringify({ type: 'group', group: g1 }) + '\n'))
        c.enqueue(enc.encode('{"type":"done","result":null}\n'))
        c.close()
      },
    })
    vi.stubGlobal('fetch', vi.fn(async () => new Response(body2, {
      status: 200,
      headers: { 'Content-Type': 'application/x-ndjson' },
    })))
    const groups2: Model<'SearchGroup'>[] = []
    const err2 = await api.search('测试', undefined, g => groups2.push(g)).catch(e => e)
    expect(groups2).toEqual([g1])
    expect(err2).toBeInstanceOf(ApiError)
    expect((err2 as ApiError).status).toBe(200)
    expect(body2.locked).toBe(false)

    // Case 3: Underlying stream read failure after partial group preserves partial group and rejects cleanly
    let ctrl3!: ReadableStreamDefaultController<Uint8Array>
    const body3 = new ReadableStream<Uint8Array>({ start(c) { ctrl3 = c } })
    vi.stubGlobal('fetch', vi.fn(async () => new Response(body3, {
      status: 200,
      headers: { 'Content-Type': 'application/x-ndjson' },
    })))
    const groups3: Model<'SearchGroup'>[] = []
    const pending3 = api.search('测试', undefined, g => groups3.push(g))
    ctrl3.enqueue(enc.encode(JSON.stringify({ type: 'group', group: g1 }) + '\n'))
    await vi.waitFor(() => expect(groups3).toHaveLength(1))
    ctrl3.error(new TypeError('stream reset'))
    await expect(pending3).rejects.toBeInstanceOf(Error)
    expect(groups3).toEqual([g1])
    expect(body3.locked).toBe(false)
  })

  it('stops processing remaining lines in the same chunk when aborted inside onGroup and never resolves done as success', async () => {
    const g1 = sampleGroup('src-1', '书源一')
    const g2 = sampleGroup('src-2', '书源二')
    const finalResult: Model<'SearchResponse'> = { keyword: '测试', groups: [g1, g2], failures: [], total: 2 }
    const payload = [
      JSON.stringify({ type: 'group', group: g1 }),
      JSON.stringify({ type: 'group', group: g2 }),
      JSON.stringify({ type: 'done', result: finalResult }),
    ].join('\n') + '\n'

    const cancel = vi.fn()
    const body = new ReadableStream<Uint8Array>({
      start(c) {
        c.enqueue(new TextEncoder().encode(payload))
      },
      cancel,
    })
    vi.stubGlobal('fetch', vi.fn(async () => new Response(body, {
      status: 200,
      headers: { 'Content-Type': 'application/x-ndjson' },
    })))

    const ac = new AbortController()
    const received: string[] = []
    const pending = api.search('测试', ac.signal, group => {
      received.push(group.source_id)
      ac.abort()
    })

    await expect(pending).rejects.toMatchObject({ name: 'AbortError' })
    expect(received).toEqual(['src-1'])
    expect(cancel).toHaveBeenCalled()
    expect(body.locked).toBe(false)
  })
})

describe('CF-0383 normal 2xx non-JSON parsing', () => {
  it('converts malformed JSON, HTML, and empty 2xx responses into sanitized structured ApiError preserving HTTP status, while keeping JSON, 204, binary cover, and auth intact', async () => {
    const badCases: Array<{ label: string; status: number; contentType: string; body: string; secret: string }> = [
      { label: 'malformed JSON', status: 200, contentType: 'application/json', body: '{"broken":"SECRET_JSON_1"', secret: 'SECRET_JSON_1' },
      { label: 'HTML gateway page', status: 200, contentType: 'text/html; charset=utf-8', body: '<html><body>SECRET_HTML_2</body></html>', secret: 'SECRET_HTML_2' },
      { label: 'empty 200 body', status: 200, contentType: 'application/json', body: '', secret: 'SECRET_EMPTY_SENTINEL' },
      { label: 'plain text 201', status: 201, contentType: 'text/plain', body: 'SECRET_PLAIN_3', secret: 'SECRET_PLAIN_3' },
    ]

    for (const tc of badCases) {
      vi.stubGlobal('fetch', vi.fn(async () => new Response(tc.body, {
        status: tc.status,
        headers: { 'Content-Type': tc.contentType },
      })))
      const caught = await request('/books').catch(e => e)
      expect(caught, tc.label).toBeInstanceOf(ApiError)
      expect(caught, tc.label).not.toBeInstanceOf(SyntaxError)
      expect((caught as ApiError).status, tc.label).toBe(tc.status)
      expect((caught as ApiError).data, tc.label).toBeNull()
      const msg = errorText(caught)
      expect(msg, tc.label).not.toContain(tc.secret)
      expect(msg, tc.label).not.toContain('<html>')
      expect((caught as ApiError).message, tc.label).not.toContain(tc.secret)
    }

    // Non-NDJSON JSON fallback inside requestSearchStream also sanitizes non-JSON 2xx
    vi.stubGlobal('fetch', vi.fn(async () => new Response('<html>SECRET_SEARCH_HTML_4</html>', {
      status: 200,
      headers: { 'Content-Type': 'text/html' },
    })))
    const searchErr = await api.search('测试', undefined, vi.fn()).catch(e => e)
    expect(searchErr).toBeInstanceOf(ApiError)
    expect((searchErr as ApiError).status).toBe(200)
    expect((searchErr as ApiError).data).toBeNull()
    expect(errorText(searchErr)).not.toContain('SECRET_SEARCH_HTML_4')
    expect(errorText(searchErr)).not.toContain('<html>')

    // Controls: valid JSON 200, 204 No Content, binary image cover, and 403 auth preservation
    vi.stubGlobal('fetch', vi.fn(async (url: string) => {
      if (url.endsWith('/books')) return new Response(JSON.stringify({ items: [], total: 0 }), { status: 200, headers: { 'Content-Type': 'application/json' } })
      if (url.endsWith('/books/b1')) return new Response(null, { status: 204 })
      if (url.endsWith('/books/b1/cover')) return new Response(new Uint8Array([137, 80, 78, 71]), { status: 200, headers: { 'Content-Type': 'image/png' } })
      if (url.endsWith('/sources')) return new Response(JSON.stringify({ error: { code: 'forbidden' } }), { status: 403, headers: { 'Content-Type': 'application/json' } })
      return new Response(null, { status: 404 })
    }))

    await expect(request('/books')).resolves.toEqual({ items: [], total: 0 })
    await expect(request('/books/b1', { method: 'DELETE' })).resolves.toBeUndefined()
    const cover = await requestBookCover('b1', new AbortController().signal)
    expect(cover.type).toBe('image/png')
    expect(cover.size).toBe(4)
    expect(new Uint8Array(await cover.arrayBuffer())).toEqual(new Uint8Array([137, 80, 78, 71]))
    await expect(request('/sources')).rejects.toMatchObject({ status: 403, code: 'forbidden' })
    expect(sessionSnapshot().device).toBe('tok-1')
  })
})
