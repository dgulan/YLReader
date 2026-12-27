import 'fake-indexeddb/auto'
import { createApp, h, nextTick, ref, type App } from 'vue'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { ElMessageBox } from 'element-plus'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { setSession, type Model } from '@/api/client'
import { api } from '@/api/reader'
import { db } from '@/db/chapters'
import BookEditorView from './BookEditorView.vue'

let app: App | undefined
let host: HTMLDivElement

function login(id: string) {
  setSession({
    access_token: `synthetic-a-${id}`,
    refresh_token: `synthetic-r-${id}`,
    token_type: 'Bearer',
    expires_in: 900,
    user: { id, username: id, role: 'user', token_version: 1, created_at: '' },
  })
}

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason: unknown) => void
  const promise = new Promise<T>((ok, fail) => { resolve = ok; reject = fail })
  return { promise, resolve, reject }
}

function makeBook(overrides: Partial<Model<'Book'>> = {}): Model<'Book'> {
  return {
    id: 'book-1',
    book_type: 'online',
    name: '长书名测试作品：山海漫游与星辰归途全集',
    author: '测试作者甲',
    intro: '这是一段简洁清晰的持久化作品简介。',
    status: 'serializing',
    active_source_id: 'src-1',
    active_book_url: 'https://book.fixture.invalid/1',
    latest_chapter_title: '第 88 章 归程',
    total_chapters: 88,
    needs_source: false,
    override_count: 0,
    version: 2,
    created_at: '',
    updated_at: '',
    progress: {
      book_id: 'book-1',
      chapter_index: 9,
      char_offset: 120,
      chapter_ratio: 0.5,
      chapter_title: '第 10 章 启航',
      version: 3,
    },
    ...overrides,
  } as Model<'Book'>
}

const buttonByText = (text: string) =>
  [...host.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent?.trim() === text)

async function settle() {
  await Promise.resolve()
  await new Promise(resolve => setTimeout(resolve, 0))
  await nextTick()
}

beforeEach(async () => {
  host = document.createElement('div')
  document.body.append(host)
  await db.open()
  await Promise.all([db.books.clear(), db.chapters.clear(), db.jobs.clear(), db.positions.clear()])
  login('owner-a')
  vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unconfigured synthetic fetch'))))
})

afterEach(() => {
  app?.unmount()
  app = undefined
  host.remove()
  setSession(null)
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

async function mountDialog(initialId = 'book-1') {
  const currentId = ref(initialId)
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/bookshelf', component: { render: () => h(BookEditorView, { bookId: currentId.value }) } },
      { path: '/reader/:bookId', name: 'reader', component: { render: () => h('div', 'reader') } },
    ],
  })
  await router.push('/bookshelf')
  app = createApp({ render: () => h(RouterView) })
  app.use(router)
  app.mount(host)
  await nextTick()
  return { currentId, router }
}

describe('UX-REQ03-01 book detail overview and edit separation', () => {
  it('opens in read-only overview without triggering writes, separates edit form via explicit button, and never displays unsaved draft as persisted intro', async () => {
    const book = makeBook()
    vi.spyOn(api, 'book').mockResolvedValue(book)
    vi.spyOn(api, 'mappings').mockResolvedValue([
      { id: 'm1', book_id: book.id, source_id: 'src-1', source_name: '主书源甲', book_url: 'https://book.fixture.invalid/1', sync_status: 'active' } as Model<'BookSourceMapping'>,
    ])
    vi.spyOn(api, 'sources').mockResolvedValue({ items: [], page: 1, page_size: 100, total: 0 })
    const updateSpy = vi.spyOn(api, 'updateBook')

    await mountDialog(book.id)
    await vi.waitFor(() => expect(host.querySelector('.overview-intro-text')?.textContent).toContain('持久化作品简介'))

    // Read-only detail never triggers write or external fetch
    expect(updateSpy).not.toHaveBeenCalled()
    expect(host.textContent).toContain(book.name)
    expect(host.textContent).toContain('测试作者甲')
    expect(host.textContent).toContain('主书源甲')
    expect(host.textContent).toContain('当前读至：第 10 章')
    expect(buttonByText('继续阅读')).toBeDefined()
    expect(buttonByText('编辑信息')).toBeDefined()
    // Edit form is lazy/separated and not shown on initial overview
    expect(host.querySelector('input[aria-label="编辑书名"]')).toBeNull()

    // Enter explicit edit view
    buttonByText('编辑信息')!.click()
    await vi.waitFor(() => expect(host.querySelector('textarea[aria-label="编辑简介"]')).not.toBeNull())
    expect(buttonByText('返回详情')).toBeDefined()

    // Modify draft intro without saving
    const introInput = host.querySelector<HTMLTextAreaElement>('textarea[aria-label="编辑简介"]')!
    introInput.value = '这是未保存的草稿简介'
    introInput.dispatchEvent(new Event('input', { bubbles: true }))
    await nextTick()
    expect(host.textContent).toContain('有未保存修改')

    // Return to overview -> must still display persisted intro, NOT unsaved draft
    buttonByText('返回详情')!.click()
    await nextTick()
    expect(host.querySelector('.overview-intro-text')?.textContent).toContain('持久化作品简介')
    expect(host.querySelector('.overview-intro-text')?.textContent).not.toContain('未保存的草稿简介')
    expect(updateSpy).not.toHaveBeenCalled()
  })

  it('collapses/expands long plain-text intro safely and handles null intro, missing cover, and zero-chapter local book without fabricating progress', async () => {
    const longIntro = '第一段：' + '山川湖海皆入画卷。'.repeat(24) + '<script>window.__xss=1</script>'
    const onlineBook = makeBook({ id: 'book-long', intro: longIntro })
    const localBook = makeBook({
      id: 'book-local',
      book_type: 'local',
      name: '本地无简介藏书',
      author: '',
      intro: null as unknown as string,
      active_source_id: null,
      active_book_url: null,
      cover_url: null,
      latest_chapter_title: null,
      total_chapters: 0,
      progress: undefined,
    })
    vi.spyOn(api, 'book').mockImplementation(async id => id === 'book-long' ? onlineBook : localBook)
    vi.spyOn(api, 'mappings').mockResolvedValue([])
    vi.spyOn(api, 'sources').mockResolvedValue({ items: [], page: 1, page_size: 100, total: 0 })

    const { currentId } = await mountDialog('book-long')
    await vi.waitFor(() => expect(buttonByText('展开全部')).toBeDefined())
    expect(host.querySelector('.overview-intro-text')?.classList.contains('is-collapsed')).toBe(true)
    expect(host.querySelector('script')).toBeNull()

    buttonByText('展开全部')!.click()
    await nextTick()
    expect(host.querySelector('.overview-intro-text')?.classList.contains('is-collapsed')).toBe(false)
    expect(host.querySelector('.overview-intro-text')?.textContent).toContain('<script>window.__xss=1</script>')
    expect(buttonByText('收起简介')).toBeDefined()

    buttonByText('收起简介')!.click()
    await nextTick()
    expect(host.querySelector('.overview-intro-text')?.classList.contains('is-collapsed')).toBe(true)

    // Switch to local book with null intro & 0 chapters
    currentId.value = 'book-local'
    await vi.waitFor(() => expect(host.textContent).toContain('本地无简介藏书'))
    expect(host.textContent).toContain('本地书籍')
    expect(host.textContent).toContain('暂无作品简介')
    expect(host.querySelector('.overview-cover')).not.toBeNull()
    expect(host.querySelector('.overview-cover img')).toBeNull()
    expect(host.textContent).not.toContain('剩余 0 章')
    expect(host.querySelector('.overview-progress progress')).toBeNull()
    expect(buttonByText('展开全部')).toBeUndefined()
  })

  it('retries failed initial load read-only without updateBook and ignores late responses after book or account change', async () => {
    const emptyOnline = makeBook({ id: 'book-retry', intro: '' })
    const slowOld = deferred<Model<'Book'>>()
    const getBook = vi.spyOn(api, 'book')
      .mockRejectedValueOnce(new Error('synthetic-book-load-fail'))
      .mockResolvedValueOnce(emptyOnline)
      .mockReturnValueOnce(slowOld.promise)
      .mockResolvedValueOnce(makeBook({ id: 'book-next', name: '新书目标', intro: '新书简介' }))
    vi.spyOn(api, 'mappings').mockResolvedValue([])
    vi.spyOn(api, 'sources').mockResolvedValue({ items: [], page: 1, page_size: 100, total: 0 })
    const updateSpy = vi.spyOn(api, 'updateBook').mockResolvedValue({ ...emptyOnline, version: 3, intro: '刷新所得简介' })
    vi.spyOn(ElMessageBox, 'confirm').mockResolvedValue('confirm' as Awaited<ReturnType<typeof ElMessageBox.confirm>>)

    const { currentId } = await mountDialog('book-retry')
    await vi.waitFor(() => expect(host.textContent).toContain('synthetic-book-load-fail'))

    // Initial load failure retry MUST be read-only (must NOT trigger refresh_intro write)
    buttonByText('重试加载')!.click()
    await vi.waitFor(() => expect(host.textContent).toContain('暂无作品简介'))
    expect(getBook).toHaveBeenCalledTimes(2)
    expect(updateSpy).not.toHaveBeenCalled()

    // Switch book while another load is pending -> late response ignored
    currentId.value = 'book-old'
    await nextTick()
    currentId.value = 'book-next'
    await vi.waitFor(() => expect(host.textContent).toContain('新书目标'))
    slowOld.resolve(makeBook({ id: 'book-old', name: '过期旧书', intro: '旧书简介' }))
    await settle()
    expect(host.textContent).toContain('新书目标')
    expect(host.textContent).not.toContain('过期旧书')

    // Account change clears state and ignores late responses
    login('owner-b')
    await nextTick()
    expect(host.textContent).not.toContain('新书目标')
  })

  it('keeps standalone edit route and dirty draft guard intact', async () => {
    const book = makeBook({ id: 'standalone-1', book_type: 'local', intro: '原简介' })
    vi.spyOn(api, 'book').mockResolvedValue(book)
    const confirmSpy = vi.spyOn(ElMessageBox, 'confirm').mockRejectedValueOnce('cancel')
    const router = createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/books/:bookId/edit', component: BookEditorView },
        { path: '/bookshelf', component: { render: () => h('div', 'shelf') } },
      ],
    })
    await router.push('/books/standalone-1/edit')
    app = createApp({ render: () => h(RouterView) })
    app.use(router)
    app.mount(host)
    await vi.waitFor(() => expect(host.querySelector<HTMLInputElement>('input[aria-label="编辑书名"]')?.value).toBe(book.name))
    const nameInput = host.querySelector<HTMLInputElement>('input[aria-label="编辑书名"]')!
    nameInput.value = '草稿标题'
    nameInput.dispatchEvent(new Event('input', { bubbles: true }))
    await nextTick()
    await router.push('/bookshelf')
    expect(confirmSpy).toHaveBeenCalledTimes(1)
    expect(router.currentRoute.value.path).toBe('/books/standalone-1/edit')
  })
})

it('YLB-039 book overview uses already cached shelf cover revision',async()=>{
 const { loadBookCover }=await import('./coverCache')
 const book=makeBook({cover_url:'https://cover.fixture.invalid/warm.png',version:17})
 vi.spyOn(api,'book').mockResolvedValue(book);vi.spyOn(api,'mappings').mockResolvedValue([])
 vi.spyOn(api,'source').mockResolvedValue({id:'src-1',book_source_name:'fixture'} as Model<'Source'>)
 vi.spyOn(api,'sources').mockResolvedValue({items:[],page:1,page_size:100,total:0})
 // Keep the observer deliberately offscreen: only the synchronous revision
 // hit can display the prewarmed Blob before any observer callback.
 vi.stubGlobal('IntersectionObserver',class { observe(){} disconnect(){} })
 const RealURL=URL;let seq=0
 vi.stubGlobal('URL',class extends RealURL{static createObjectURL(){return 'blob:batch6-'+(++seq)}static revokeObjectURL(){}})
 const fetcher=vi.fn(async()=>new Response(new Blob(['synthetic']),{headers:{'Content-Type':'image/png'}}));vi.stubGlobal('fetch',fetcher)
 const pre=await loadBookCover('owner-a',book.id,book.cover_url!,'',false,book.version)
 await mountDialog(book.id)
 await vi.waitFor(()=>expect(host.querySelector('.overview-cover img')?.getAttribute('src')).toBe(pre))
 expect(fetcher).toHaveBeenCalledTimes(1)
})

it('P2-23 standalone navigation escapes and aborts a stalled book detail read',async()=>{
 let seen:AbortSignal|undefined,finish!:(v:Model<'Book'>)=>void
 const read=vi.spyOn(api,'book').mockImplementation((_id,signal)=>{seen=signal;return new Promise(r=>{finish=r})})
 const router=createRouter({history:createMemoryHistory(),routes:[{path:'/books/:bookId/edit',component:BookEditorView},{path:'/bookshelf',component:{render:()=>h('div','shelf')}}]})
 await router.push('/books/book-1/edit');app=createApp({render:()=>h(RouterView)});app.use(router);app.mount(host)
 await vi.waitFor(()=>expect(read).toHaveBeenCalledOnce())
 try{await router.push('/bookshelf');expect(router.currentRoute.value.path).toBe('/bookshelf');expect(seen?.aborted).toBe(true)}
 finally{finish(makeBook())}
})
