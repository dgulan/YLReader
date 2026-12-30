import { beforeEach, afterEach, describe, it, expect, vi } from 'vitest'
import { sessionSnapshot, getSession, setSession, request, restoreSession, loginSession, logoutSession, ApiError, errorText, type Model } from './client'
import { api } from './reader'
const fixtureDevice = '11111111-1111-4111-8111-111111111111'
const session = (token = fixtureDevice): Model<'TokensResponse'> => ({ access_token: token, refresh_token: `${token}-refresh`, token_type: 'Bearer', expires_in: 900, user: { id: 'user-a', username: 'reader', role: 'user', token_version: 1, created_at: '2026-11-12T00:00:00Z' } })
const response = (data: unknown, status = 200) => new Response(JSON.stringify(data), { status, headers: { 'Content-Type': 'application/json' } })
beforeEach(() => setSession(null))
afterEach(() => { vi.unstubAllGlobals(); vi.useRealTimers() })
describe('authenticated requests', () => {
  it.each(['/auth/logout?all=1','/auth/refresh?retry=0','/auth/login?mode=test'])('does not permit auth mutations via the product client: %s',async path=>{
    setSession(session())
    const fetcher=vi.fn();vi.stubGlobal('fetch',fetcher)
    await expect(request(path,{method:'POST'})).rejects.toMatchObject({status:400})
    expect(fetcher).not.toHaveBeenCalled()
    expect(getSession()?.user.id).toBe('user-a')
  })
  it('keeps unknown logout receipts fenced after a page reload and allows an explicit retry',async()=>{
    setSession(session())
    const f=vi.fn().mockRejectedValueOnce(new TypeError('offline')).mockResolvedValueOnce(new Response(null,{status:204}))
    vi.stubGlobal('fetch',f)
    await expect(logoutSession()).rejects.toThrow('offline')
    expect(getSession()).toBeNull()
    expect(sessionStorage.getItem('ylreader-v2-pending-logout')).not.toContain('refresh')
    vi.resetModules()
    const reloaded=await import('./client')
    await expect(reloaded.restoreSession()).rejects.toMatchObject({code:'logout_unconfirmed'})
    await reloaded.logoutSession()
    expect(f).toHaveBeenCalledTimes(2)
    expect(new Headers(f.mock.calls[1]?.[1]?.headers).get('X-YLReader-Session')).toBe(fixtureDevice)
    expect(sessionStorage.getItem('ylreader-v2-pending-logout')).toBeNull()
  })
  it('recovers via me and logs in with default non-persistent Cookie without storing tokens',async()=>{
    const device = '11111111-1111-4111-8111-111111111111'
    const f=vi.fn(async(_url:string,_init?:RequestInit)=>Response.json(session().user,{headers:{'X-YLReader-Session':device}}))
    vi.stubGlobal('fetch',f)
    await restoreSession()
    expect(getSession()?.user.id).toBe('user-a')
    await loginSession('reader','synthetic')
    expect(f.mock.calls.map(c=>c[0])).toEqual(['/api/v1/auth/me','/api/v1/auth/login'])
    for (const [,init] of f.mock.calls) {
      const headers = new Headers(init?.headers)
      expect(headers.has('X-YLReader-Account')).toBe(false)
      expect(headers.has('X-YLReader-Session')).toBe(false)
    }
    expect(sessionSnapshot().device).toBe(device)
    expect(JSON.parse(String(f.mock.calls[1]?.[1]?.body))).toMatchObject({remember:false})
    expect(sessionStorage.getItem('yreader-session')).toBeNull()
  })
  it('does not refresh or clear a session for a canceled late 401', async () => {
    setSession(session())
    const controller = new AbortController()
    let finish!: (value: Response) => void
    const fetcher = vi.fn(() => new Promise<Response>(resolve => { finish = resolve }))
    vi.stubGlobal('fetch', fetcher)
    const pending = request('/books', { signal: controller.signal })
    controller.abort(); finish(response({}, 401))
    await expect(pending).rejects.toMatchObject({ name: 'AbortError' })
    expect(fetcher).toHaveBeenCalledTimes(1); expect(sessionSnapshot().device).toBe(fixtureDevice)
  })
  it('does not start a request whose signal is already canceled', async () => {
    const controller = new AbortController(), fetcher = vi.fn()
    controller.abort(); vi.stubGlobal('fetch', fetcher)
    await expect(request('/books', { signal: controller.signal })).rejects.toMatchObject({ name: 'AbortError' })
    expect(fetcher).not.toHaveBeenCalled()
  })
  it('distinguishes service congestion from source script timeouts', () => {
    expect(errorText(new ApiError(503, 'service_unavailable', null))).toBe('服务暂不可用，请稍后重试')
    expect(errorText(new ApiError(504, 'sandbox_timeout', null))).toContain('书源规则执行超时')
  })
  it('keeps import timeouts distinct and advises checking the shelf before a manual retry', () => {
    const message = errorText(new ApiError(504, 'import_timeout', null))
    expect(message).toContain('结果尚未确认'); expect(message).toContain('刷新书架')
  })
  it('does not retry a previous account mutation with the new account credentials', async () => {
    setSession(session())
    let finish!: (value: Response) => void
    const fetcher = vi.fn(() => new Promise<Response>(resolve => { finish = resolve })); vi.stubGlobal('fetch', fetcher)
    const result = request('/settings', { method: 'PATCH', body: JSON.stringify({ 'reader.theme': 'night' }) }).catch(e => e)
    const other = session('other'); other.user.id = 'user-b'; setSession(other); finish(response({}, 401))
    expect(await result).toBeInstanceOf(ApiError); expect(fetcher).toHaveBeenCalledTimes(1); expect(getSession()?.user.id).toBe('user-b')
  })
  it('does not replay simultaneous 401 responses',async()=>{
    setSession(session())
    const f=vi.fn(async(_url:string)=>response({},401));vi.stubGlobal('fetch',f)
    const all=await Promise.allSettled([request('/books'),request('/sources')])
    expect(all.every(r=>r.status==='rejected')).toBe(true)
    expect(f).toHaveBeenCalledTimes(2)
    expect(f.mock.calls.map(x=>x[0])).not.toContain('/api/v1/auth/refresh')
    expect(getSession()).toBeNull()
  })
  it('keeps a 403 distinct from session expiry and preserves the session', async () => {
    setSession(session()); const fetcher = vi.fn(async () => response({ error: { code: 'blocked_private_address' } }, 403)); vi.stubGlobal('fetch', fetcher)
    await expect(request('/search')).rejects.toMatchObject({ status: 403, code: 'blocked_private_address' }); expect(fetcher).toHaveBeenCalledTimes(1); expect(getSession()).not.toBeNull()
  })
  it('preserves conflict details for explicit resolution', async () => {
    setSession(session())
    vi.stubGlobal('fetch', vi.fn(async () => response({ error: { code: 'progress_conflict', details: { current: { version: 8 } } } }, 409)))
    await expect(request('/books/id/progress')).rejects.toMatchObject({ status: 409, data: { error: { details: { current: { version: 8 } } } } })
  })
  it('ignores malformed persisted sessions', () => { sessionStorage.setItem('yreader-session', '{}'); expect(getSession()).toBeNull() })
  it('routes newly wired R3 frozen API helpers to exact OpenAPI endpoints', async () => {
    setSession(session())
    const fetcher = vi.fn(async (url: string, _init?: RequestInit) => url.endsWith('/auth/me') ? new Response(JSON.stringify(session().user),{headers:{'X-YLReader-Session':fixtureDevice}}) : response({ok:true}))
    vi.stubGlobal('fetch', fetcher)
    await api.me()
    await api.createSource({ book_source_url: 'https://s.example.com', book_source_name: 'S', book_source_group: '默认', book_source_type: 0, enabled: true, enabled_explore: true, weight: 0 })
    await api.exportSources(['id-1', 'id-2'])
    await api.addMapping('b1', { source_id: 's1', book_url: 'https://s.example.com/1' })
    await api.deleteMapping('b1', 'm1')
    await api.setChapterOverride('b1', 4, { chapter_url: 'https://s.example.com/c/4' })
    await api.deleteChapterOverride('b1', 4)

    const called = fetcher.mock.calls.map(c => [c[0], (c[1] as RequestInit | undefined)?.method ?? 'GET'])
    expect(called).toEqual([
      ['/api/v1/auth/me', 'GET'],
      ['/api/v1/sources', 'POST'],
      ['/api/v1/sources/export?ids=id-1,id-2', 'GET'],
      ['/api/v1/books/b1/mappings', 'POST'],
      ['/api/v1/books/b1/mappings/m1', 'DELETE'],
      ['/api/v1/books/b1/chapters/4/override', 'POST'],
      ['/api/v1/books/b1/chapters/4/override', 'DELETE'],
    ])
  })
})

it('delivers complete search groups before the final response, across UTF-8 chunks', async () => {
  setSession(session())
  let stream!: ReadableStreamDefaultController<Uint8Array>
  const body = new ReadableStream<Uint8Array>({ start(controller) { stream = controller } })
  const fetcher = vi.fn(async (_url: string, _options: RequestInit) => new Response(body, {
    headers: { 'Content-Type': 'application/x-ndjson' },
  }))
  vi.stubGlobal('fetch', fetcher)
  const group = {
    source_id: 'fast', source_name: '快源',
    items: [{ source_id: 'fast', name: '中文书名', book_url: 'https://fast.example/book' }],
  }
  const final = { keyword: '中文', groups: [group], failures: [], total: 1 }
  const onGroup = vi.fn(), onProbe = vi.fn()
  const search = api.search('中文', undefined, onGroup, onProbe)
  const bytes = new TextEncoder().encode(JSON.stringify({ type: 'group', group }) + '\n')
  const split = bytes.findIndex(byte => byte > 127) + 1
  stream.enqueue(bytes.slice(0, split))
  stream.enqueue(bytes.slice(split))
  stream.enqueue(new TextEncoder().encode('{"type":"probe","searched":2}\n'))
  await vi.waitFor(() => expect(onGroup).toHaveBeenCalledWith(group))
  expect(onProbe).toHaveBeenCalledWith(2)
  expect(fetcher.mock.calls[0]?.[0]).toContain('&scan=true')
  expect(new Headers(fetcher.mock.calls[0]?.[1].headers).get('Accept')).toBe('application/x-ndjson')
  stream.enqueue(new TextEncoder().encode(JSON.stringify({ type: 'done', result: final }) + '\n'))
  stream.close()
  await expect(search).resolves.toEqual(final)
})

it('cancels a pending streaming body read on abort', async () => {
  setSession(session())
  const cancel = vi.fn()
  const body = new ReadableStream<Uint8Array>({ cancel })
  vi.stubGlobal('fetch', vi.fn(async () => new Response(body, { headers: { 'Content-Type': 'application/x-ndjson' } })))
  const controller = new AbortController()
  const pending = api.search('中文', controller.signal, vi.fn(), vi.fn())
  await vi.waitFor(() => expect(body.locked).toBe(true))
  controller.abort()
  await expect(pending).rejects.toHaveProperty('name', 'AbortError')
  expect(cancel).toHaveBeenCalledOnce()
})

it('blocks the old tab after same-account login and never replays the rejected write', async () => {
  const oldDevice = '11111111-1111-4111-8111-111111111111'
  const newDevice = '22222222-2222-4222-8222-222222222222'
  const f = vi.fn<typeof fetch>()
    .mockResolvedValueOnce(Response.json(session().user, {headers:{'X-YLReader-Session':oldDevice}}))
    .mockResolvedValueOnce(response({error:{code:'session_account_changed'}},409))
    .mockResolvedValueOnce(Response.json(session().user, {headers:{'X-YLReader-Session':newDevice}}))
    .mockResolvedValueOnce(response([]))
  vi.stubGlobal('fetch',f)
  await restoreSession()
  await expect(request('/settings',{method:'PATCH',body:'{}'})).rejects.toMatchObject({status:409,code:'session_account_changed'})
  expect(sessionSnapshot().state).toBe('unknown')
  await expect(request('/books')).rejects.toMatchObject({status:401})
  expect(f).toHaveBeenCalledTimes(2)
  await restoreSession()
  await request('/books')
  expect(f.mock.calls.map(([url]) => url)).toEqual(['/api/v1/auth/me','/api/v1/settings','/api/v1/auth/me','/api/v1/books'])
  for (const [index,device] of [[1,oldDevice],[3,newDevice]] as const) {
    const headers = new Headers(f.mock.calls[index]![1]!.headers)
    expect(headers.get('X-YLReader-Account')).toBe(session().user.id)
    expect(headers.get('X-YLReader-Session')).toBe(device)
  }
})
