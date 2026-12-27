import 'fake-indexeddb/auto'
import {db,bookKey} from '@/db/chapters'
import 'fake-indexeddb/auto'
import { createApp, effectScope, h, nextTick, ref, type App, type VNode } from 'vue'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { ElMessageBox } from 'element-plus'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { ApiError, setSession, type Model } from '@/api/client'
import { api } from '@/api/reader'
import BookshelfView from '@/views/bookshelf/BookshelfView.vue'
import { useBookEditor } from '@/views/bookshelf/bookEditor'
import { useBookmarks } from '@/views/reader/bookmarks'
import BookmarksPanel from '@/views/reader/BookmarksPanel.vue'
import ChapterOverrideDialog from '@/views/reader/ChapterOverrideDialog.vue'

vi.mock('element-plus', async () => {
  const { h, watch } = await import('vue')
  const boxes = Object.fromEntries(['ElButton', 'ElEmpty', 'ElTabs', 'ElTabPane', 'ElSkeleton', 'ElInput', 'ElDialog',
    'ElForm', 'ElFormItem', 'ElSelect', 'ElOption', 'ElTag', 'ElAlert'].map(name =>
    [name, (_: unknown, { attrs, slots }: { attrs: Record<string, unknown>; slots: { default?: () => VNode[] } }) => h('div', attrs, slots.default?.())]))
  return {
    ...boxes,
    ElMessageBox: { confirm: vi.fn() },
    ElButton: (_: unknown, { attrs, slots }: { attrs: Record<string, unknown>; slots: { default?: () => VNode[] } }) =>
      h('button', attrs, slots.default?.()),
    ElDialog: {
      props: ['modelValue', 'beforeClose'],
      emits: ['update:modelValue', 'closed'],
      setup(props: { modelValue: boolean; beforeClose: (done: () => void) => void }, { emit, slots }: {
        emit: (event: 'update:modelValue' | 'closed', value?: boolean) => void; slots: { default?: () => VNode[] }
      }) {
        watch(() => props.modelValue, (visible, wasVisible) => { if (!visible && wasVisible) emit('closed') })
        return () => props.modelValue ? h('div', { role:'dialog' }, [
          h('button', { onClick: () => props.beforeClose(() => emit('update:modelValue', false)) }, '关闭管理'),
          ...(slots.default?.() ?? []),
        ]) : null
      },
    },
    ElPagination: {
      props: ['currentPage'],
      emits: ['update:currentPage', 'current-change'],
      setup(props: { currentPage: number }, { emit }: { emit: (key: 'update:currentPage' | 'current-change', page: number) => void }) {
        return () => h('button', { id: 'pager', onClick: () => {
          emit('update:currentPage', props.currentPage + 1)
          emit('current-change', props.currentPage + 1)
        } }, String(props.currentPage))
      },
    },
  }
})

let app: App | undefined
let host: HTMLDivElement
const scopes: ReturnType<typeof effectScope>[] = []
function session(id: string) {
  setSession({ access_token: 'synthetic-a', refresh_token: 'synthetic-r', token_type: 'Bearer', expires_in: 900,
    user: { id, username: id, role: 'user', token_version: 1, created_at: '' } })
}
function pending<T>() {
  let resolve!: (value: T) => void
  let reject!: (error: unknown) => void
  const promise = new Promise<T>((yes, no) => { resolve = yes; reject = no })
  return { promise, resolve, reject }
}
const scoped = <T,>(create: () => T) => {
  const scope = effectScope()
  scopes.push(scope)
  return scope.run(create)!
}
function book(id: string, book_type: Model<'Book'>['book_type'] = 'local'): Model<'Book'> {
  return { id, name: id, author: '', status: 'unknown', book_type, needs_source: false, override_count: 0, total_chapters: 10,
    active_source_id: book_type === 'online' ? 'source-online' : undefined, version: 1, created_at: '', updated_at: '' }
}
const page = (n: number, total: number, ids: string[]): Model<'BookPage'> =>
  ({ page: n, page_size: 20, total, items: ids.map(id => book(id)) })
beforeEach(() => {
  host = document.createElement('div')
  document.body.append(host)
  session('owner-a')
  vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unconfigured synthetic fetch'))))
  vi.stubGlobal('HTMLDialogElement', window.HTMLDialogElement)
})
afterEach(() => {
  app?.unmount()
  app = undefined
  host.remove()
  for (const scope of scopes.splice(0)) scope.stop()
  setSession(null)
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})
async function mountShelf() {
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { path: '/', component: BookshelfView }, { path: '/reader/:id', component: { render: () => h('div') } },
  ] })
  await router.push('/')
  app = createApp({ render: () => h(RouterView) })
  app.use(router)
  app.mount(host)
  await nextTick()
}
const visibleBooks = () => [...host.querySelectorAll('.book-card h2 a')].map(el => el.textContent)

it('W27 0298 deletion refetches last valid page', async () => {
  let removed = false
  const list = vi.spyOn(api, 'books').mockImplementation(async (n = 1) => {
    if (removed) return n === 2 ? page(2, 25, ['last-valid']) : page(n, n === 4 ? 45 : 25, [])
    return page(n, 61, [n === 4 ? 'delete-me' : 'page-'+n])
  })
  const del = vi.spyOn(api, 'deleteBook').mockImplementation(async () => { removed = true })
  vi.mocked(ElMessageBox.confirm).mockResolvedValue('confirm' as Awaited<ReturnType<typeof ElMessageBox.confirm>>)
  await mountShelf()
  for (const id of ['page-1','page-2','page-3']) {
    await vi.waitFor(() => expect(visibleBooks()).toEqual([id]))
    host.querySelector<HTMLButtonElement>('#pager')!.click()
  }
  await vi.waitFor(() => expect(visibleBooks()).toEqual(['delete-me']))
  vi.spyOn(api,'book').mockResolvedValue(book('delete-me'))
  ;[...host.querySelectorAll('button')].find(el => el.textContent === '管理书籍')!.click()
  await vi.waitFor(() => expect(host.querySelector('[role="dialog"] input') ?? host.querySelector('[role="dialog"] button:not([disabled])')).not.toBeNull())
  const remove = () => [...host.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find(el => el.textContent === '删除书籍')
  await vi.waitFor(() => expect(remove()?.disabled).toBe(false))
  remove()!.click()
  await vi.waitFor(() => expect(host.querySelector('[role="dialog"] [title="书籍已删除"]')).not.toBeNull())
  ;[...host.querySelectorAll('button')].find(el => el.textContent === '关闭管理')!.click()
  await vi.waitFor(() => expect(visibleBooks()).toEqual(['last-valid']))
  expect(del).toHaveBeenCalledExactlyOnceWith('delete-me')
  expect(list.mock.calls.map(([n,q]) => [n,q])).toEqual([[1,''],[2,''],[3,''],[4,''],[4,''],[3,''],[2,'']])
  expect(host.querySelector('#pager')?.textContent).toBe('2')
})
it('W27 0298 keeps normal and empty page requests stable', async () => {
  const list=vi.spyOn(api,'books').mockResolvedValueOnce(page(1,21,['first'])).mockResolvedValueOnce(page(2,0,[]))
  await mountShelf()
  await vi.waitFor(() => expect(visibleBooks()).toEqual(['first']))
  host.querySelector<HTMLButtonElement>('#pager')!.click()
  await vi.waitFor(() => expect(visibleBooks()).toEqual([]))
  expect(list.mock.calls.map(([n])=>n)).toEqual([1,2])
})
it('W27 0298 ignores a clamped response after owner change', async () => {
  const hold=pending<Model<'BookPage'>>()
  const list=vi.spyOn(api,'books').mockResolvedValueOnce(page(1,21,['old-first']))
    .mockResolvedValueOnce(page(2,1,[])).mockReturnValueOnce(hold.promise).mockResolvedValueOnce(page(1,1,['new-first']))
  await mountShelf()
  await vi.waitFor(() => expect(visibleBooks()).toEqual(['old-first']))
  host.querySelector<HTMLButtonElement>('#pager')!.click()
  await vi.waitFor(() => expect(list.mock.calls.map(([n])=>n)).toEqual([1,2,1]))
  session('owner-b')
  await vi.waitFor(() => expect(visibleBooks()).toEqual(['new-first']))
  hold.resolve(page(1,1,['old-late']))
  await nextTick(); await nextTick()
  expect(visibleBooks()).toEqual(['new-first'])
})

const source = (id: string, enabled=true, book_source_type=0) =>
  ({ id, book_source_name: id, enabled, book_source_type } as Model<'Source'>)
const enabled = Array.from({length:102}, (_,i)=>source('enabled-'+i))
function sourcePages() {
  const calls: string[] = []
  const disabled = Array.from({length:100}, (_,i)=>source('disabled-'+i,false))
  let secondFailed = false
  let mode: 'many' | 'empty' | 'few' = 'many'
  vi.stubGlobal('fetch', vi.fn(async (path: string) => {
    const url = new URL(path, 'https://fixture.invalid')
    if (url.pathname !== '/api/v1/sources') throw new Error('unexpected route')
    const p = Number(url.searchParams.get('page'))
    const filtered = url.searchParams.get('enabled') === 'true'
    calls.push(p+':'+Number(filtered)+':'+url.searchParams.get('page_size'))
    if (mode==='many' && p===2 && !secondFailed) {
      secondFailed = true
      return Response.json({ error: {code:'source_page_fixture_error'} },{status:503})
    }
    const all = mode === 'empty' ? [] : mode === 'few' ? [enabled[0]!] :
      [...(filtered ? [] : disabled), ...enabled, source('virtual',true,3)]
    return Response.json({ items:all.slice((p-1)*100,p*100), page:p, page_size:100, total:all.length })
  }))
  return { calls, setMode: (m: typeof mode)=>{ mode=m } }
}
it('W27 0299 editor walks enabled pages and retries atomically', async () => {
  const response = sourcePages(), id = ref('book-editor')
  vi.spyOn(api,'book').mockImplementation(async k=>book(k,'online'))
  vi.spyOn(api,'mappings').mockResolvedValue([])
  vi.spyOn(api,'source').mockResolvedValue(source('source-online'))
  const editor = scoped(()=>useBookEditor(id))
  await editor.load()
  expect.soft(response.calls).toEqual(['1:1:100','2:1:100'])
  expect.soft(editor.mappingError.value).toContain('source_page_fixture_error')
  expect.soft(editor.sources.value).toEqual([])
  await editor.load()
  expect.soft(editor.mappingError.value).toBe('')
  expect.soft(editor.sources.value.map(s=>s.id)).toEqual(enabled.map(s=>s.id))
  response.setMode('empty')
  await editor.load()
  expect(editor.sources.value).toEqual([])
  response.setMode('few')
  await editor.load()
  expect(editor.sources.value.map(s=>s.id)).toEqual(['enabled-0'])
})
async function mountOverride() {
  const id=ref('override-a')
  const panel=ref<InstanceType<typeof ChapterOverrideDialog>>()
  for (const name of ['showModal','close'] as const) {
    if (!HTMLDialogElement.prototype[name]) Object.defineProperty(HTMLDialogElement.prototype,name,{
      configurable:true, writable:true, value() {},
    })
    vi.spyOn(HTMLDialogElement.prototype,name).mockImplementation(function(this: HTMLDialogElement) {this.open=name==='showModal'})
  }
  app=createApp({render:()=>h(ChapterOverrideDialog,{ref:panel,bookId:id.value,chapterIndex:0,chapterTitle:'chapter',isOverridden:false})})
  app.mount(host)
  await nextTick()
  return {id, panel:panel.value!}
}
const optionIds = () => [...host.querySelectorAll('select option')].map(x=>(x as HTMLOptionElement).value).filter(Boolean)
it('W27 0299 override walks enabled pages and retries atomically', async () => {
  const result=sourcePages()
  const { panel }=await mountOverride()
  await panel.open(); await nextTick()
  expect.soft(result.calls).toEqual(['1:1:100','2:1:100'])
  expect.soft(host.querySelector('[role="alert"]')?.textContent ?? '').toContain('source_page_fixture_error')
  expect.soft(optionIds()).toEqual([])
  await panel.open(); await nextTick()
  expect.soft(optionIds()).toEqual(enabled.map(s=>s.id))
  expect.soft(host.querySelector('[role="alert"]')).toBeNull()
  result.setMode('empty')
  await panel.open(); await nextTick()
  expect(optionIds()).toEqual([])
  result.setMode('few')
  await panel.open(); await nextTick()
  expect(optionIds()).toEqual(['enabled-0'])
})
it('W27 0299 rejects no progress and ignores a stale dialog request', async () => {
  const { panel, id }=await mountOverride()
  const held = pending<Response>()
  const apiCall = vi.fn().mockReturnValueOnce(held.promise)
    .mockResolvedValueOnce(Response.json({items:[],page:1,page_size:100,total:101}))
  vi.stubGlobal('fetch',apiCall)
  const first=panel.open()
  id.value='override-b'; await nextTick()
  const second=panel.open()
  held.resolve(Response.json({items:[source('old')],page:1,page_size:100,total:1}))
  await Promise.all([first,second]); await nextTick()
  expect.soft(optionIds()).toEqual([])
  expect(host.querySelector('[role="alert"]')).not.toBeNull()
  expect(apiCall).toHaveBeenCalledTimes(2)
})

const mark = (id: string) => ({ id, chapter_index:0, char_offset:3, chapter_title:id } as Model<'Bookmark'>)
it('W27 0306 keeps the same book list on failed refresh and clears on successful empty', async () => {
  const list=vi.spyOn(api,'bookmarks').mockResolvedValueOnce([mark('saved')])
    .mockRejectedValueOnce(new TypeError('offline')).mockResolvedValueOnce([])
  const state=scoped(()=>useBookmarks(ref('book-a')))
  await state.load()
  expect(state.items.value.map(m=>m.id)).toEqual(['saved'])
  await state.load()
  expect.soft(state.items.value.map(m=>m.id)).toEqual(['saved'])
  expect(state.error.value).toContain('联网')
  await state.load()
  expect(state.items.value).toEqual([])
  expect(state.error.value).toBe('')
  expect(list.mock.calls).toEqual([['book-a'],['book-a'],['book-a']])
  const create = vi.spyOn(api,'createBookmark').mockResolvedValue(mark('new'))
  const remove = vi.spyOn(api,'deleteBookmark').mockResolvedValue(undefined)
  expect(await state.create({chapter_index:0,char_offset:3,chapter_title:'chapter'})).toBe(true)
  expect(create).toHaveBeenCalledWith('book-a',expect.objectContaining({char_offset:3}))
  expect(await state.remove('new')).toBe(true)
  expect(remove).toHaveBeenCalledExactlyOnceWith('new')
})
it('W27 0306 isolates delayed results and invalid sessions', async () => {
  const id=ref('book-a')
  const state=scoped(()=>useBookmarks(id))
  const success=pending<Model<'Bookmark'>[]>(), failure=pending<Model<'Bookmark'>[]>()
  const list=vi.spyOn(api,'bookmarks').mockResolvedValueOnce([mark('old')])
    .mockReturnValueOnce(success.promise).mockResolvedValueOnce([mark('new')]).mockReturnValueOnce(failure.promise)
    .mockResolvedValueOnce([mark('third')]).mockRejectedValueOnce(new ApiError(401,'unauthorized',null)).mockResolvedValue([])
  await state.load()
  const oldRequest=state.load()
  session('owner-b')
  expect.soft(state.items.value).toEqual([])
  expect.soft(state.busy.value).toBe(false)
  await state.load()
  success.resolve([mark('late')]); await oldRequest
  expect.soft(state.items.value.map(m=>m.id)).toEqual(['new'])
  const oldFailure=state.load()
  id.value='book-b'
  const newRequest=state.load()
  failure.reject(new TypeError('old-offline')); await Promise.all([oldFailure,newRequest])
  expect.soft(state.items.value.map(m=>m.id)).toEqual(['third'])
  expect.soft(state.error.value).toBe('')
  await state.load()
  expect.soft(state.items.value).toEqual([])
  expect.soft(state.error.value).toContain('登录已失效')
  setSession(null)
  await state.load()
  expect(list).toHaveBeenCalledTimes(6)
})


it('W27 0306 bookmark panel keeps jump and discards old account draft', async () => {
  for (const name of ['showModal','close'] as const) {
    if (!HTMLDialogElement.prototype[name]) Object.defineProperty(HTMLDialogElement.prototype,name,{
      configurable:true, writable:true, value() {},
    })
    vi.spyOn(HTMLDialogElement.prototype,name).mockImplementation(function(this: HTMLDialogElement) {
      this.open = name === 'showModal'
      if (!this.open) this.dispatchEvent(new Event('close'))
    })
  }
  const panel = ref<InstanceType<typeof BookmarksPanel>>()
  const jump=vi.fn()
  vi.spyOn(api,'bookmarks').mockResolvedValue([mark('visible')])
  app=createApp({render:()=>h(BookmarksPanel,{ref:panel,bookId:'book-a',total:10,onNavigate:jump})})
  app.mount(host)
  const position={chapter_index:0,char_offset:3,chapter_title:'draft'}
  await panel.value!.open(position); await nextTick()
  host.querySelector<HTMLButtonElement>('button[data-row="0"]')!.click()
  await nextTick()
  ;[...host.querySelectorAll('button')].find(el=>el.textContent==='跳到书签位置')!.click()
  expect(jump).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({id:'visible'}))
  await panel.value!.open(position); await nextTick()
  const note=host.querySelector('textarea')!
  note.value='owner-a-only'
  note.dispatchEvent(new Event('input'))
  session('owner-b'); await nextTick()
  expect.soft(host.querySelector('dialog')?.open).toBe(false)
  expect.soft(host.querySelector('textarea')).toBeNull()
  expect(host.textContent).not.toContain('visible')
})

it('P2-18 clears confirmed deleted book cache even after view unmount',async()=>{
 const id='delete-after-unmount-216',key=bookKey('owner-a',id);await db.books.put({key,owner:'owner-a',book:book(id),toc:{book_id:id,source_id:'src',total:0,items:[]}})
 vi.spyOn(api,'books').mockResolvedValue(page(1,1,[id]));const held=pending<void>(),remove=vi.spyOn(api,'deleteBook').mockReturnValue(held.promise)
 vi.mocked(ElMessageBox.confirm).mockResolvedValue('confirm' as Awaited<ReturnType<typeof ElMessageBox.confirm>>);await mountShelf();await vi.waitFor(()=>expect(visibleBooks()).toEqual([id]))
 ;[...host.querySelectorAll<HTMLButtonElement>('.book-menu button')].find(x=>x.textContent==='删除书籍')!.click();await vi.waitFor(()=>expect(remove).toHaveBeenCalledTimes(1));app!.unmount();app=undefined;held.resolve()
 try{await vi.waitFor(async()=>expect(await db.books.get(key)).toBeUndefined())}finally{await db.books.delete(key)}
})
