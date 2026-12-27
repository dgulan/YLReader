import { afterEach, describe, expect, it, vi } from 'vitest'
import { api } from '@/api/reader'
import { setSession, type Model } from '@/api/client'
import { buildSourceCreate, deleteSelectedSources, exportFilename, exportSourcesBundle, sourcePageGroups, filterSourcePage, enabledFailedSourceIds } from './sourceManage'

afterEach(() => {
  vi.restoreAllMocks()
})

describe('sourceManage', () => {
  it('validates URL/name/JSON and builds SourceCreate payload', () => {
    const payload = buildSourceCreate({
      url: ' https://novel.example.com ',
      name: ' 示例书源 ',
      group: '',
      type: 0,
      enabled: true,
      enabledExplore: false,
      weight: 10,
      rules: '{"search":{"bookList":"ul li"}}',
      header: '{"User-Agent":"YLReader"}',
    })
    expect(payload).toEqual({
      book_source_url: 'https://novel.example.com',
      book_source_name: '示例书源',
      book_source_group: '默认',
      book_source_type: 0,
      enabled: true,
      enabled_explore: false,
      weight: 10,
      rules: { search: { bookList: 'ul li' } },
      header: { 'User-Agent': 'YLReader' },
    })

    expect(() =>
      buildSourceCreate({
        url: 'ftp://invalid.example.com',
        name: 'bad',
        group: '默认',
        type: 0,
        enabled: true,
        enabledExplore: true,
        weight: 0,
        rules: '{}',
        header: '{}',
      }),
    ).toThrow('http:// 或 https://')
  })

  it('exports sources as formatted JSON with dated filename', async () => {
    const mocked = [{ book_source_url: 'https://a.example.com', book_source_name: 'A' }] as unknown as Model<'Source'>[]
    const spy = vi.spyOn(api, 'exportSources').mockResolvedValue(mocked)
    const bundle = await exportSourcesBundle()
    expect(spy).toHaveBeenCalledWith(undefined)
    expect(bundle.count).toBe(1)
    expect(bundle.filename).toBe(exportFilename())
    expect(JSON.parse(bundle.json)).toEqual(mocked)
  })
})

it('deletes the selected sources, keeps failures identifiable and protects the local source', async () => {
  const sources = [
    { id: 'local', book_source_type: 3 },
    { id: 'first', book_source_type: 0 },
    { id: 'failed', book_source_type: 0 },
    { id: 'last', book_source_type: 0 },
  ]
  const remove = vi.fn(async (id: string) => { if (id === 'failed') throw new Error('denied') })
  expect(await deleteSelectedSources(sources, remove)).toEqual({ deleted: 2, failed: [sources[2]] })
  expect(remove.mock.calls).toEqual([['first'], ['failed'], ['last']])
})

describe('current page source governance', () => {
  const row = (id: string, group: string, count?: number, enabled = true, weight = 0, type = 0) =>
    ({ id, book_source_group: group, failure_count: count, enabled, weight, book_source_type: type })
  it('deduplicates blank groups without aliasing literal labels or sentinel keys', () => {
    const rows = [row('a', ''), row('b', '  '), row('c', '未分组'), row('d', '未分组'), row('e', 'all'), row('f', 'ungrouped')]
    expect(sourcePageGroups(rows)).toEqual([
      { value: 'ungrouped', label: '未分组' }, { value: 'group:未分组', label: '分组：未分组' },
      { value: 'group:all', label: '分组：all' }, { value: 'group:ungrouped', label: '分组：ungrouped' },
    ])
    expect(filterSourcePage(rows, 'all', 'ungrouped', 'all', 'default').map(r => r.id)).toEqual(['a', 'b'])
    expect(filterSourcePage(rows, 'all', 'group:未分组', 'all', 'default').map(r => r.id)).toEqual(['c', 'd'])
  })
  it('combines status, group and failure independently, excluding builtins from failure/status filters', () => {
    const rows = [row('a', 'A', 1), row('b', 'A', 3), row('c', 'A', 5, false), row('d', 'B', 4),
      row('local', 'A', 8, true, 0, 3), row('healthy', 'A'), row('zero', 'A', 0)]
    expect(filterSourcePage(rows, 'enabled', 'group:A', 'failing', 'default').map(r => r.id)).toEqual(['a', 'b'])
    expect(filterSourcePage(rows, 'all', 'group:A', 'repeated', 'default').map(r => r.id)).toEqual(['b', 'c'])
    expect(filterSourcePage(rows, 'disabled', 'group:A', 'repeated', 'default').map(r => r.id)).toEqual(['c'])
    expect(filterSourcePage(rows, 'all', 'all', 'all', 'default')).toEqual(rows)
  })
  it('sorts descending with stable ties without mutating page data', () => {
    const rows = [row('a','A',2,true,10), row('b','A',5,true,1), row('c','A',5,true,10), row('d','A',undefined,true,2), row('local','A',99,true,0,3)]
    const original = rows.slice()
    expect(filterSourcePage(rows, 'all', 'all', 'all', 'default').map(r => r.id)).toEqual(['a','b','c','d','local'])
    expect(filterSourcePage(rows, 'all', 'all', 'all', 'failures_desc').map(r => r.id)).toEqual(['b','c','a','d','local'])
    expect(filterSourcePage(rows, 'all', 'all', 'all', 'weight_desc').map(r => r.id)).toEqual(['a','c','d','b','local'])
    expect(rows).toEqual(original)
  })
  it('selects enabled failing nonbuiltins only from the supplied visible rows', () => {
    const rows = [row('a','A',1), row('b','B',2), row('disabled','A',5,false), row('healthy','A'), row('local','A',4,true,0,3)]
    expect(enabledFailedSourceIds(filterSourcePage(rows,'all','group:A','all','default'))).toEqual(['a'])
    expect(enabledFailedSourceIds(filterSourcePage(rows,'disabled','all','all','default'))).toEqual([])
  })
})

it('P2-14 create request preserves raw unsafe-size integer tokens in rules/header',async()=>{
 setSession({access_token:'fixture',user:{id:'fixture-owner',username:'fixture-owner',role:'user',created_at:''}})
 const send=vi.fn(async(_path:string,_opts:RequestInit)=>Response.json({}));vi.stubGlobal('fetch',send)
 try{await api.createSource(buildSourceCreate({url:'https://fixture.invalid',name:'raw',group:'',type:0,enabled:true,enabledExplore:true,weight:0,rules:'{"n":9007199254740993}',header:'{"n":9007199254740995}'}))
 const body=String(send.mock.calls[0]![1].body);expect(body).toContain('"rules":{"n":9007199254740993}');expect(body).toContain('"header":{"n":9007199254740995}')}
 finally{setSession(null);vi.unstubAllGlobals()}
})
