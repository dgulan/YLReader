import 'fake-indexeddb/auto'
import { ElMessageBox } from 'element-plus'
import { createPinia, disposePinia } from 'pinia'
import { createApp, h, nextTick, type Component } from 'vue'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { afterEach, expect, it, vi } from 'vitest'
import { api } from '@/api/reader'
import { ApiError, setSession, type Model } from '@/api/client'
import { bookKey, db } from '@/db/chapters'
import ReaderView from '@/views/reader/ReaderView.vue'
import BookEditorView from '@/views/bookshelf/BookEditorView.vue'
import CacheTaskView from './CacheTaskView.vue'
import SourceEditorView from './SourceEditorView.vue'

const disposals: Array<() => void> = []
// jsdom does not implement dialog presentation or text layout.
Object.defineProperty(HTMLDialogElement.prototype, 'close', { value() { this.removeAttribute('open') }, configurable: true })
Object.defineProperty(Range.prototype, 'getBoundingClientRect', { value: () => new DOMRect(0, 100, 1, 1), configurable: true })
afterEach(() => { for (const dispose of disposals.splice(0).reverse()) dispose(); setSession(null) })
async function mount(view: Component, pattern: string, path: string) {
  setSession({ access_token: 'token', refresh_token: 'refresh', token_type: 'Bearer', expires_in: 1,
    user: { id: 'fixture', username: 'fixture', role: 'user', token_version: 1, created_at: '' } })
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { path: pattern, component: view },
    { path: '/admin', component: { render: () => h('p', 'admin index') } },
    { path: '/bookshelf', component: { render: () => h('p', 'bookshelf') } },
  ] })
  const pinia = createPinia(), root = document.createElement('div')
  document.body.append(root)
  await router.push(path)
  const app = createApp({ render: () => h(RouterView) }).use(router).use(pinia)
  app.mount(root)
  disposals.push(() => { app.unmount(); disposePinia(pinia); root.remove() })
  const button = (name: string) => Array.from(root.querySelectorAll('button')).find(b => b.textContent?.trim() === name)
  return { root, router, button }
}
function deferred<T>() {
  let resolve!: (value: T) => void, reject!: (reason: unknown) => void
  const promise = new Promise<T>((ok, fail) => { resolve = ok; reject = fail })
  return { promise, resolve, reject }
}
const source = (id: string): Model<'Source'> => ({
  id, book_source_url: 'https://fixture.invalid/' + id, book_source_name: 'Source ' + id, version: 4,
  book_source_type: 0, enabled: true, rules: {}, created_at: '', updated_at: '',
}) as Model<'Source'>
const book = (id: string) => ({
  id, name: 'Book ' + id, book_type: 'online', active_source_id: 'source', total_chapters: 1, version: 1,
}) as Model<'Book'>
const job = (id: string, status: Model<'Job'>['status'] = 'running'): Model<'Job'> =>
  ({ id, type: 'full_cache', status, progress: 0, created_at: '' })
const accepted = 'confirm' as Awaited<ReturnType<typeof ElMessageBox.confirm>>
async function settle() { await new Promise(resolve => setTimeout(resolve, 0)); await nextTick() }
function enterText(element: HTMLInputElement | HTMLTextAreaElement, value: string) {
  element.value = value
  element.dispatchEvent(new Event('input', { bubbles: true }))
}

it.each(['success', 'failure'])('AUD-W10-01 ignores old debug %s during the current source request', async outcome => {
  const a = deferred<Model<'DebugResult'>>(), b = deferred<Model<'DebugResult'>>()
  const result = (id: string) => ({ steps: [], trace_id: id, total_elapsed_ms: 1, result_preview: 'debug-result-' + id })
  vi.spyOn(api, 'source').mockImplementation(async id => source(id))
  const run = vi.spyOn(api, 'debugSource').mockReturnValueOnce(a.promise).mockReturnValueOnce(b.promise)
  const { root, router, button } = await mount(SourceEditorView, '/source/:sourceId', '/source/a')
  await vi.waitFor(() => expect(button('运行调试')?.disabled).toBe(false))
  enterText(root.querySelector<HTMLInputElement>('[aria-label="调试规则"]')!, 'h1@text')
  enterText(root.querySelector<HTMLTextAreaElement>('[aria-label="输入样本"]')!, '<h1>synthetic</h1>')
  await nextTick()
  button('运行调试')!.click()
  expect(run.mock.calls[0]?.[0]).toBe('a')
  await router.push('/source/b')
  await vi.waitFor(() => expect(root.querySelector('h1')?.textContent).toBe('Source b'))
  expect(root.querySelector<HTMLInputElement>('[aria-label="调试规则"]')?.value).toBe('')
  enterText(root.querySelector<HTMLInputElement>('[aria-label="调试规则"]')!, 'h1@text')
  enterText(root.querySelector<HTMLTextAreaElement>('[aria-label="输入样本"]')!, '<h1>synthetic B</h1>')
  await nextTick()
  button('运行调试')!.click()
  expect.soft(run.mock.calls[1]?.[0]).toBe('b')
  if (outcome === 'success') a.resolve(result('a'))
  else a.reject(new Error('debug-error-a'))
  await settle()
  expect.soft(button('运行调试')?.classList.contains('is-loading')).toBe(true)
  expect.soft(root.textContent).not.toMatch(/debug-result-a|debug-error-a/)
  if (run.mock.calls[1]?.[0] !== 'b') button('运行调试')!.click()
  b.resolve(result('b'))
  await vi.waitFor(() => expect(root.querySelector('.debug-output')?.textContent).toBe('debug-result-b'))
  expect(button('运行调试')?.classList.contains('is-loading')).toBe(false)
})

it('UI-01-013 keeps a dirty book draft until the user explicitly discards it', async () => {
  const load = vi.spyOn(api, 'book').mockImplementation(async id => ({ ...book(id), book_type: 'local', status: 'unknown' }))
  const confirm = vi.spyOn(ElMessageBox, 'confirm').mockRejectedValueOnce('cancel').mockResolvedValueOnce(accepted)
  const { root, router } = await mount(BookEditorView, '/edit/:bookId', '/edit/a')
  const name = () => root.querySelector<HTMLInputElement>('[aria-label="编辑书名"]')
  await vi.waitFor(() => expect(name()?.disabled).toBe(false))
  enterText(name()!, 'unsaved draft A')
  await nextTick()
  await router.push('/edit/b')
  expect(router.currentRoute.value.params.bookId).toBe('a')
  expect(name()?.value).toBe('unsaved draft A')
  expect(load).toHaveBeenCalledTimes(1)
  await router.push('/edit/b')
  await vi.waitFor(() => expect(name()?.value).toBe('Book b'))
  await router.push('/edit/c')
  await vi.waitFor(() => expect(name()?.value).toBe('Book c'))
  expect(confirm).toHaveBeenCalledTimes(2)
})

it('UI-01-013 keeps late mappings with their old editor on a clean route change', async () => {
  const oldBindings = deferred<Model<'BookSourceMapping'>[]>()
  vi.spyOn(api, 'book').mockImplementation(async id => ({ ...book(id), status: 'unknown' }))
  vi.spyOn(api, 'mappings').mockImplementation(id => id === 'a' ? oldBindings.promise : Promise.resolve([]))
  vi.spyOn(api, 'sources').mockResolvedValue({ items: [], page: 1, page_size: 20, total: 0 })
  vi.spyOn(api, 'source').mockResolvedValue(source('source'))
  const { root, router } = await mount(BookEditorView, '/edit/:bookId', '/edit/a')
  await vi.waitFor(() => expect(api.mappings).toHaveBeenCalledWith('a',expect.any(AbortSignal)))
  await router.push('/edit/b')
  await vi.waitFor(() => expect(root.querySelector<HTMLInputElement>('[aria-label="编辑书名"]')?.value).toBe('Book b'))
  oldBindings.resolve([{ id: 'old', source_id: 'source', source_name: 'late-binding-a' } as Model<'BookSourceMapping'>])
  await settle()
  expect(root.textContent).not.toContain('late-binding-a')
})

it('CF-0292 rejects writes after the current route fails to load', async () => {
  vi.spyOn(api, 'source').mockResolvedValueOnce(source('a')).mockRejectedValueOnce(new ApiError(500, 'internal_error', null))
  const save = vi.spyOn(api, 'updateSource').mockResolvedValue(source('a'))
  const remove = vi.spyOn(api, 'deleteSource').mockResolvedValue(undefined)
  vi.spyOn(ElMessageBox, 'confirm').mockResolvedValue(accepted)
  const { root, router, button } = await mount(SourceEditorView, '/source/:sourceId', '/source/a')
  await vi.waitFor(() => expect(root.querySelector('h1')?.textContent).toBe('Source a'))
  await router.push('/source/b'); await settle()
  root.querySelector('form')!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
  await settle()
  button('删除书源')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
  await settle()
  expect(save).not.toHaveBeenCalled()
  expect(remove).not.toHaveBeenCalled()
})

it('CF-0292 ignores the old source and saves and deletes the loaded source', async () => {
  const a = deferred<Model<'Source'>>(), b = deferred<Model<'Source'>>()
  vi.spyOn(api, 'source').mockReturnValueOnce(a.promise).mockReturnValueOnce(b.promise)
  const save = vi.spyOn(api, 'updateSource').mockResolvedValue(source('b'))
  const remove = vi.spyOn(api, 'deleteSource').mockResolvedValue(undefined)
  vi.spyOn(ElMessageBox, 'confirm').mockResolvedValue(accepted)
  const { root, router, button } = await mount(SourceEditorView, '/source/:sourceId', '/source/a')
  await router.push('/source/b')
  b.resolve(source('b'))
  await vi.waitFor(() => expect(root.querySelector('h1')?.textContent).toBe('Source b'))
  a.resolve(source('a')); await settle()
  expect(root.querySelector('h1')?.textContent).toBe('Source b')
  enterText(root.querySelector<HTMLInputElement>('[aria-label="书源名称"]')!, 'Edited Source b');await nextTick()
  root.querySelector('form')!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
  await vi.waitFor(() => expect(save).toHaveBeenCalledExactlyOnceWith('b', {version:source('b').version,book_source_name:'Edited Source b'}))
  await vi.waitFor(() => expect(button('删除书源')?.disabled).toBe(false))
  button('删除书源')!.click()
  await vi.waitFor(() => expect(remove).toHaveBeenCalledExactlyOnceWith('b'))
})

it.each(['during polling', 'after navigation', 'completed', 'missing', 'poll failure'])('CF-0295 keeps confirmation bound to its task %s', async scenario => {
  await db.jobs.clear()
  for (const id of ['a', 'b']) await db.jobs.put({ key: bookKey('fixture', id), owner: 'fixture', bookId: id, job: job(id) })
  const confirmation = deferred<typeof accepted>(), polling = deferred<Model<'Job'>>()
  vi.spyOn(ElMessageBox, 'confirm').mockReturnValue(confirmation.promise)
  vi.spyOn(api, 'book').mockImplementation(async id => book(id))
  vi.spyOn(api, 'mappings').mockResolvedValue([])
  let count = 0
  const get = vi.spyOn(api, 'job').mockImplementation(async id => {
    if (id === 'a' && ++count === 2) return polling.promise
    return job(id, count >= 3 && id === 'a' ? 'canceled' : 'running')
  })
  const cancel = vi.spyOn(api, 'cancelJob').mockResolvedValue(undefined)
  const { root, router, button } = await mount(CacheTaskView, '/cache/:bookId', '/cache/a')
  await vi.waitFor(() => expect(button('取消缓存任务')?.disabled).toBe(false))
  button('取消缓存任务')!.click()
  if (scenario === 'after navigation') {
    await router.push('/cache/b')
    await vi.waitFor(() => expect(get).toHaveBeenCalledWith('b'))
  } else {
    button('刷新任务')!.click()
    await vi.waitFor(() => expect(get).toHaveBeenCalledTimes(2))
  }
  confirmation.resolve(accepted)
  await settle()
  if (scenario === 'missing') polling.reject(new ApiError(404, 'not_found', null))
  else if (scenario === 'poll failure') polling.reject(new TypeError('offline'))
  else polling.resolve(job('a', scenario === 'completed' ? 'succeeded' : 'running'))
  await settle()
  if (scenario === 'during polling') {
    await vi.waitFor(() => expect(cancel).toHaveBeenCalledExactlyOnceWith('a'))
    await vi.waitFor(() => expect(root.querySelector('[role=status]')?.textContent).toContain('已取消'))
  } else {
    if (scenario === 'completed') await vi.waitFor(() => expect(root.querySelector('[role=status]')?.textContent).toContain('已完成'))
    if (scenario === 'missing') await vi.waitFor(() => expect(root.textContent).toContain('任务记录不可用'))
    if (scenario === 'poll failure') await vi.waitFor(() => expect(root.textContent).toContain('已暂停刷新'))
    expect(cancel).not.toHaveBeenCalled()
  }
})

it.each(['success', 'failure'])('CF-0376 isolates late cache %s after switching books', async outcome => {
  await Promise.all([db.positions.clear(), db.books.clear(), db.chapters.clear()])
  const a = deferred<Model<'Job'>>(), b = deferred<Model<'Job'>>()
  vi.spyOn(api, 'book').mockImplementation(async id => book(id))
  vi.spyOn(api, 'settings').mockResolvedValue({})
  const chapter: Model<'Chapter'> = { id: 1, chapter_index: 0, sort_order: 0, title: 'Chapter', normalized_title: 'chapter',
    url: 'https://fixture.invalid/chapter', is_volume: false, word_count: 2, is_overridden: false }
  vi.spyOn(api, 'chapters').mockImplementation(async id => ({ book_id: id, source_id: 'source', total: 1, items: [chapter] }))
  vi.spyOn(api, 'progress').mockImplementation(async id => ({ book_id: id, chapter_index: 0, char_offset: 0, chapter_ratio: 0, version: 1 }) as Model<'Progress'>)
  vi.spyOn(api, 'saveProgress').mockImplementation(async (id, data, version) => ({ ...data, book_id: id, version: version + 1 }) as Model<'Progress'>)
  vi.spyOn(api, 'content').mockResolvedValue({ chapter, source_id: 'source', content: 'fixture chapter', cached: false, word_count: 2, is_overridden: false })
  const submit = vi.spyOn(api, 'cacheBook').mockReturnValueOnce(a.promise).mockReturnValueOnce(b.promise)
  const { root, router, button } = await mount(ReaderView, '/reader/:bookId', '/reader/a')
  const start = async () => {
    await vi.waitFor(() => expect(button('设置')?.disabled).toBe(false))
    if (!button('15 章')) button('设置')!.click()
    await nextTick()
    button('15 章')!.click()
  }
  await start()
  await vi.waitFor(()=>expect(submit.mock.calls[0]?.[0]).toBe('a'))
  await router.push('/reader/b')
  await start()
  await vi.waitFor(()=>expect(submit.mock.calls[1]?.[0]).toBe('b'))
  if (outcome === 'success') a.resolve(job('a'))
  else a.reject(new Error('book A failure'))
  await settle()
  expect(root.querySelector('.reader-notice')?.textContent).toContain('正在提交缓存任务')
  expect(root.querySelector('#reader-settings')).not.toBeNull()
  b.resolve(job('b'))
  await vi.waitFor(() => expect(root.querySelector('.reader-notice')?.textContent).toContain('已提交缓存任务'))
  expect(root.querySelector('#reader-settings')).toBeNull()
})

it('A08 loads raw unknown numeric lexemes and submits only modified rules or header', async () => {
 const raw = JSON.stringify(source('a')).replace('"rules":{}','"rules":{"future":{"code":9007199254740993,"decimal":0.1234567890123456789}},"header":{"X-Future":9007199254740993}')
 const calls: string[] = []
 const network = vi.fn(async (_path: string | URL | Request, init?: RequestInit) => {
   if (init?.method === 'PUT') calls.push(String(init.body))
   return new Response(raw, {status:200,headers:{'Content-Type':'application/json'}})
 })
 vi.stubGlobal('fetch',network)
 try {
   const { root } = await mount(SourceEditorView,'/source/:sourceId','/source/a')
   const rules=()=>root.querySelector<HTMLTextAreaElement>('[aria-label="解析规则 JSON"]')!
   const header=()=>root.querySelector<HTMLTextAreaElement>('[aria-label="请求头 JSON"]')!
   await vi.waitFor(()=>expect(rules().value).toContain('future'))
   expect.soft(rules().value).toContain('9007199254740993')
   expect.soft(header().value).toContain('9007199254740993')
   enterText(root.querySelector<HTMLInputElement>('[aria-label="书源名称"]')!, 'Renamed fixture')
   root.querySelector('form')!.dispatchEvent(new Event('submit',{bubbles:true,cancelable:true}))
   await vi.waitFor(()=>expect(calls).toHaveLength(1))
   expect.soft(JSON.parse(calls[0])).not.toHaveProperty('rules')
   expect.soft(JSON.parse(calls[0])).not.toHaveProperty('header')
   await vi.waitFor(()=>expect(root.textContent).toContain('书源已保存'))
   enterText(rules(),'{"future":{"code":9007199254740993,"decimal":0.1234567890123456789},"edit":true}')
   root.querySelector('form')!.dispatchEvent(new Event('submit',{bubbles:true,cancelable:true}))
   await vi.waitFor(()=>expect(calls).toHaveLength(2))
   expect(calls[1]).toContain('9007199254740993')
   expect(calls[1]).toContain('0.1234567890123456789')
   expect(JSON.parse(calls[1])).not.toHaveProperty('header')
 } finally { vi.unstubAllGlobals() }
})
