import 'fake-indexeddb/auto'
import { effectScope, ref } from 'vue'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { api } from '@/api/reader'
import { ApiError, setSession, type Model } from '@/api/client'
import { db } from '@/db/chapters'
import { bookPatch, useBookEditor } from './bookEditor'
const scopes: ReturnType<typeof effectScope>[] = []
const book = { id: 'book', name: '原书', author: '作者', status: 'unknown', version: 3 } as Model<'Book'>
function setup() { const scope = effectScope(); scopes.push(scope); return scope.run(() => useBookEditor(ref('book')))! }
beforeEach(async () => {
  await Promise.all([db.books.clear(), db.chapters.clear(), db.positions.clear(), db.jobs.clear()])
  setSession({ access_token: 'a', refresh_token: 'a', token_type: 'Bearer', expires_in: 900, user: { id: 'a', username: 'a', role: 'user', token_version: 1, created_at: '' } })
  vi.spyOn(api, 'book').mockResolvedValue(book)
})
afterEach(() => { scopes.splice(0).forEach(s => s.stop()); setSession(null); vi.restoreAllMocks() })
it('validates names and sends only editable fields with the loaded version', () => {
  expect(() => bookPatch({ name: ' ', author: '', intro: '', status: 'unknown' }, 3)).toThrow('书名不能为空')
  expect(bookPatch({ name: ' 新书 ', author: ' 作者 ', intro: '', status: 'completed' }, 3)).toEqual({ name: '新书', author: '作者', intro: '', status: 'completed', version: 3 })
})
it('keeps a conflicting draft and does not silently adopt a new version', async () => {
  const state = setup(); await state.load(); state.draft.name = '草稿'
  const update = vi.spyOn(api, 'updateBook').mockRejectedValue(new ApiError(409, 'conflict', null))
  expect(await state.save()).toBe(false); expect(state.draft.name).toBe('草稿'); expect(state.dirty.value).toBe(true); expect(state.book.value?.version).toBe(3)
  expect(update).toHaveBeenCalledWith('book', expect.objectContaining({ version: 3 })); expect(state.error.value).toContain('草稿已保留')
})
it('invalidates only the saved book metadata and chapters while preserving positions', async () => {
  const state = setup(); await state.load()
  await db.chapters.bulkPut(['a', 'b'].map(owner => ({ key: `${owner}:book:0`, owner, bookId: 'book', index: 0, context: 'old', content: {} as Model<'ChapterContent'> })))
  const positions = vi.spyOn(db.positions, 'delete'); vi.spyOn(api, 'updateBook').mockResolvedValue({ ...book, name: '新书', version: 4 })
  state.draft.name = '新书'; expect(await state.save()).toBe(true); expect(state.dirty.value).toBe(false); expect(state.book.value?.version).toBe(4)
  expect((await db.chapters.toArray()).map(c => c.owner)).toEqual(['b']); expect(positions).not.toHaveBeenCalled()
})
it('preserves failed deletion and reconciles 404 with book-scoped local cleanup', async () => {
  const state = setup(); await state.load()
  const keys = ['a:book', 'a:other', 'b:book']
  await db.jobs.bulkPut(keys.map(key => {
    const [owner, bookId] = key.split(':') as [string, string]
    return { key, owner, bookId, job: { id: key, type: 'full_cache', status: 'running', progress: 0, created_at: '' } }
  }))
  const positions = vi.spyOn(db.positions, 'delete'), jobs = vi.spyOn(db.jobs, 'delete')
  vi.spyOn(api, 'deleteBook').mockRejectedValueOnce(new TypeError('offline')).mockRejectedValueOnce(new ApiError(404, 'not_found', null))
  expect(await state.remove()).toBe(false); expect(state.deleted.value).toBe(false); expect(positions).not.toHaveBeenCalled()
  expect((await db.jobs.toArray()).map(item => item.key).sort()).toEqual(keys)
  expect(await state.remove()).toBe(true); expect(state.deleted.value).toBe(true); expect(positions).toHaveBeenCalledWith('a:book'); expect(jobs).toHaveBeenCalledWith('a:book')
  expect((await db.jobs.toArray()).map(item => item.key).sort()).toEqual(['a:other', 'b:book'])
})
it('ignores writes returned after account logout', async () => {
  const state = setup(); await state.load(); state.draft.name = '未保存草稿'; let finish!: (value: Model<'Book'>) => void
  vi.spyOn(api, 'updateBook').mockImplementation(() => new Promise(resolve => { finish = resolve }))
  const pending = state.save(); setSession(null)
  expect(state.book.value).toBeUndefined(); expect(state.draft.name).toBe(''); expect(state.dirty.value).toBe(false)
  expect(state.mappings.value).toEqual([]); expect(state.sources.value).toEqual([])
  finish({ ...book, version: 4 })
  expect(await pending).toBe(false); expect(state.book.value).toBeUndefined(); expect(state.draft.name).toBe('')
  setSession({ access_token: 'b', refresh_token: 'b', token_type: 'Bearer', expires_in: 900, user: { id: 'b', username: 'b', role: 'user', token_version: 1, created_at: '' } })
  const freshBook = { ...book, id: 'book-b', name: '新账号书', version: 1 } as Model<'Book'>
  vi.mocked(api.book).mockResolvedValueOnce(freshBook)
  const freshScope = effectScope(); scopes.push(freshScope)
  const nextState = freshScope.run(() => useBookEditor(ref('book-b')))!
  await nextState.load()
  expect(nextState.book.value?.name).toBe('新账号书'); expect(state.book.value).toBeUndefined()
})
it('adds and removes backup source mappings while protecting the active source', async () => {
  vi.spyOn(api, 'book').mockResolvedValue({ ...book, book_type: 'online', active_source_id: 'src-active' } as Model<'Book'>)
  const mappingsSpy = vi.spyOn(api, 'mappings').mockResolvedValue([
    { id: 'm-active', book_id: 'book', source_id: 'src-active', source_name: '当前书源', book_url: 'https://a.example.com/1', sync_status: 'active' } as Model<'BookSourceMapping'>,
  ])
  vi.spyOn(api, 'sources').mockResolvedValue({ items: [{ id: 'src-b', book_source_name: '备用源', book_source_type: 0, enabled: true }], page: 1, page_size: 100, total: 1 } as Model<'SourcePage'>)
  const addSpy = vi.spyOn(api, 'addMapping').mockResolvedValue({ id: 'm-b', book_id: 'book', source_id: 'src-b', book_url: 'https://b.example.com/1', sync_status: 'pending' } as Model<'BookSourceMapping'>)
  const delSpy = vi.spyOn(api, 'deleteMapping').mockResolvedValue(undefined)

  const state = setup(); await state.load()
  expect(state.mappings.value).toHaveLength(1)
  expect(await state.removeBackupMapping(state.mappings.value[0]!)).toBe(false)
  expect(delSpy).not.toHaveBeenCalled()

  mappingsSpy.mockResolvedValueOnce([
    { id: 'm-active', book_id: 'book', source_id: 'src-active', book_url: 'https://a.example.com/1', sync_status: 'active' } as Model<'BookSourceMapping'>,
    { id: 'm-b', book_id: 'book', source_id: 'src-b', book_url: 'https://b.example.com/1', sync_status: 'pending' } as Model<'BookSourceMapping'>,
  ])
  expect(await state.addBackupMapping('src-b', ' https://b.example.com/1 ')).toBe(true)
  expect(addSpy).toHaveBeenCalledWith('book', { source_id: 'src-b', book_url: 'https://b.example.com/1' })
  expect(state.mappings.value).toHaveLength(2)

  expect(await state.removeBackupMapping(state.mappings.value[1]!)).toBe(true)
  expect(delSpy).toHaveBeenCalledWith('book', 'm-b')
  expect(state.mappings.value).toHaveLength(1)
})

it('only fetches a missing online introduction on an explicit reload and adopts the persisted result', async () => {
  const online = { ...book, book_type: 'online' } as const
  vi.mocked(api.book).mockResolvedValue(online)
  vi.spyOn(api, 'mappings').mockResolvedValue([])
  vi.spyOn(api, 'sources').mockResolvedValue({ items: [], page: 1, page_size: 100, total: 0 })
  const updated = { ...online, version: 4, intro: '作品简介\n第二段' }
  const patch = vi.spyOn(api, 'updateBook').mockResolvedValue(updated)
  const state = setup()
  await state.load()
  expect(patch).not.toHaveBeenCalled()
  await state.load(true)
  expect(patch).toHaveBeenCalledWith(book.id, { version: 3, refresh_intro: true })
  expect(state.book.value?.intro).toBe(updated.intro)
  expect(state.draft.intro).toBe(updated.intro)
  expect(state.dirty.value).toBe(false)
  vi.mocked(api.book).mockResolvedValue(updated)
  await state.load(true)
  expect(patch).toHaveBeenCalledTimes(1)
})

it('YLB-039 reloads detail on restored same owner and ignores stale save',async()=>{
 const state=setup();await state.load()
 let finish!: (v:Model<'Book'>)=>void
 vi.spyOn(api,'updateBook').mockReturnValue(new Promise(resolve=>{finish=resolve}))
 state.draft.name='old private draft';const pending=state.save()
 setSession(null);expect(state.book.value).toBeUndefined()
 vi.mocked(api.book).mockResolvedValue({...book,name:'restored',version:5})
 setSession({user:{id:'a',username:'a',role:'user',created_at:''},access_token:'restored-a'})
 await vi.waitFor(()=>expect(state.book.value?.name).toBe('restored'))
 finish({...book,name:'stale response',version:4})
 expect(await pending).toBe(false);expect(state.book.value?.version).toBe(5);expect(state.draft.name).toBe('restored')
})
