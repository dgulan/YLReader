import 'fake-indexeddb/auto'
import Dexie from 'dexie'
import { createApp, h, nextTick, type App } from 'vue'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError, setSession, type Model } from '@/api/client'
import { api } from '@/api/reader'
import { bookKey, db } from '@/db/chapters'
import CacheTaskView from './CacheTaskView.vue'

let app: App | undefined
let host: HTMLDivElement
const owner = 'cache-fixture-owner', id = 'cache-fixture-book'
beforeEach(async () => {
  await db.jobs.clear()
  setSession({ access_token: 'fixture', refresh_token: 'fixture', token_type: 'Bearer', expires_in: 900, user: { id: owner, username: 'fixture', role: 'user', token_version: 1, created_at: '' } })
  host = document.createElement('div')
  document.body.append(host)
})
afterEach(() => { app?.unmount(); app = undefined; host?.remove(); setSession(null); vi.restoreAllMocks() })
async function open(recovery = false) {
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { path: '/cache/:bookId', component: CacheTaskView },
    { path: '/bookshelf', component: { render: () => h('div') } },
  ] })
  await router.push('/cache/' + id + (recovery ? '?jobId=fixture-job' : ''))
  app = createApp({ render: () => h(RouterView) })
  app.use(router)
  app.mount(host)
  await nextTick()
}
describe('TestOPT17CacheTaskBookError', () => {
  it('shows_the_temporary_failure_instead_of_only_the_unavailable_book_header', async () => {
    vi.spyOn(api, 'book').mockRejectedValueOnce(new ApiError(503, 'temporarily_unavailable', null))
    await open()
    await vi.waitFor(() => expect(host.textContent).toContain('书籍已删除或当前不可用'))
    expect(host.querySelector('.el-alert__title')?.textContent, 'OPT17_CACHE_BOOK_ERROR: read failure must be visible').toContain('temporarily_unavailable')
    expect(host.textContent).not.toContain('提交后台缓存')
  })
  it('keeps_confirmed_task_recovery_when_the_book_read_fails', async () => {
    const job: Model<'Job'> = { id: 'fixture-job', type: 'full_cache', status: 'succeeded', progress: 100, created_at: '' }
    await db.jobs.put({ key: bookKey(owner, id), owner, bookId: id, job })
    vi.spyOn(api, 'book').mockRejectedValueOnce(new ApiError(404, 'not_found', null))
    const read = vi.spyOn(api, 'job').mockResolvedValueOnce(job)
    await open(true)
    await vi.waitFor(() => expect(host.querySelector('[role="status"]')?.textContent).toContain('已完成'))
    expect(read).toHaveBeenCalledExactlyOnceWith('fixture-job')
    expect(host.querySelector('.el-alert__title')?.textContent, 'OPT17_CACHE_BOOK_ERROR: recovery must not suppress book read failure').toContain('not_found')
    expect(host.textContent).not.toContain('提交后台缓存')
  })
  it('shows_no_load_alert_for_a_valid_local_book', async () => {
    vi.spyOn(api, 'book').mockResolvedValueOnce({ id, book_type: 'local', name: '本地样书', author: '', status: 'unknown', total_chapters: 1, version: 1, created_at: '', updated_at: '' })
    await open()
    await vi.waitFor(() => expect(host.textContent).toContain('本地书无需后台网络缓存'))
    expect(host.querySelector('.el-alert__title')).toBeNull()
  })
})

const onlineBook:Model<'Book'>={id,name:'在线样书',author:'',status:'unknown',book_type:'online',active_source_id:'one',total_chapters:10,version:1,created_at:'',updated_at:''}
const sourceMapping:Model<'BookSourceMapping'>={id:'map-one',book_id:id,source_id:'one',source_name:'源一',sync_status:'pending',book_url:'https://cache.fixture.invalid/book'}
const toc:Awaited<ReturnType<typeof api.chapters>>={book_id:id,source_id:'one',total:10,items:[]}
function defer<T>(){let resolve!:(v:T)=>void,reject!:(e:unknown)=>void;const promise=new Promise<T>((a,b)=>{resolve=a;reject=b});return{promise,resolve,reject}}
function mockOnline(){
  vi.spyOn(api,'book').mockResolvedValue(onlineBook)
  vi.spyOn(api,'mappings').mockResolvedValue([sourceMapping])
  return vi.spyOn(api,'chapters').mockResolvedValue(toc)
}
const card=()=>host.querySelector('section[aria-label="缓存任务状态"]')!
const button=(text:string)=>[...host.querySelectorAll<HTMLButtonElement>('button')].find(b=>b.textContent?.trim()===text)
describe('Cache task clear status and chapter range',()=>{
  it('shows loading for selected-job navigation, then task-only notice without loading mappings',async()=>{
    const d=defer<Model<'Book'>>()
    vi.spyOn(api,'book').mockImplementationOnce(()=>d.promise)
    const mappings=vi.spyOn(api,'mappings').mockResolvedValue([])
    await open(true)
    expect(host.textContent).toContain('正在打开书籍…');expect(host.textContent).not.toContain('书籍已删除或当前不可用')
    expect(host.textContent).not.toContain('当前仅查看指定缓存任务')
    d.resolve(onlineBook)
    await vi.waitFor(()=>expect(host.textContent).toContain('当前仅查看指定缓存任务，新建任务表单已隐藏'))
    expect(mappings).not.toHaveBeenCalled();expect(button('提交后台缓存')).toBeUndefined()
  })
  it('renders a live valid scope, inverted range hint and disables inputs while rereading the directory',async()=>{
    const chapters=mockOnline(),submit=vi.spyOn(api,'cacheBook').mockRejectedValue(new Error('must not submit invalid fixture'))
    await open()
    await vi.waitFor(()=>expect(host.textContent).toContain('将缓存第 1–10 章，共 10 章'))
    const first=()=>host.querySelector<HTMLInputElement>('input[aria-label="缓存起始章"]')!,last=()=>host.querySelector<HTMLInputElement>('input[aria-label="缓存结束章"]')!
    async function fill(el:HTMLInputElement,v:string){expect(el).not.toBeNull();el.value=v;el.dispatchEvent(new Event('input',{bubbles:true}));el.dispatchEvent(new Event('change',{bubbles:true}));await nextTick()}
    await fill(first(),'3');await fill(last(),'7');await vi.waitFor(()=>expect(host.textContent).toContain('将缓存第 3–7 章，共 5 章'))
    await fill(first(),'8');await fill(last(),'4');await vi.waitFor(()=>expect(host.textContent).toContain('起始章不能大于结束章'))
    await vi.waitFor(()=>expect(button('提交后台缓存')?.disabled).toBe(false))
    button('提交后台缓存')!.click();await nextTick();expect(submit).not.toHaveBeenCalled()
    const pending=defer<typeof toc>();chapters.mockImplementationOnce(()=>pending.promise)
    await vi.waitFor(()=>expect(button('重新读取目标目录')?.disabled).toBe(false))
    const requests=chapters.mock.calls.length
    button('重新读取目标目录')!.click();await nextTick()
    expect(chapters).toHaveBeenCalledTimes(requests+1)
    expect(host.textContent).toContain('正在读取目标目录')
    expect(first().disabled).toBe(true);expect(last().disabled).toBe(true);expect(host.textContent).not.toContain('将缓存第')
    pending.resolve({...toc,total:0})
    await vi.waitFor(()=>expect(host.textContent).toContain('目标书源没有可读章节'))
    expect(host.textContent).not.toContain('将缓存第')
  })
  it('distinguishes reading an absent task, empty record and unavailable local task state',async()=>{
    mockOnline()
    const pending=defer<Awaited<ReturnType<typeof db.jobs.get>>>()
    vi.spyOn(db.jobs,'get').mockImplementationOnce(()=>new Dexie.Promise((resolve,reject)=>{void pending.promise.then(resolve,reject)}))
    await open()
    await vi.waitFor(()=>expect(card().textContent).toContain('正在读取任务状态'))
    expect(card().textContent).not.toContain('本机尚无任务记录')
    pending.resolve(undefined)
    await vi.waitFor(()=>expect(card().textContent).toContain('本机尚无任务记录'))
  })
  it('explains an unreadable local task status and blocks submission',async()=>{
    mockOnline();vi.spyOn(db.jobs,'get').mockRejectedValueOnce(new Error('fixture storage failure'))
    await open()
    await vi.waitFor(()=>expect(card().textContent).toContain('本机任务记录暂不可用'))
    await vi.waitFor(()=>expect(host.textContent).toContain('本机任务状态暂不可用'))
    expect(button('提交后台缓存')?.disabled).toBe(true);expect(button('刷新任务')?.disabled).toBe(true)
  })
  it.each(['confirmed','unconfirmed'] as const)('shows populated task sync and corresponding blocked reason (%s)',async(outcome)=>{
    mockOnline()
    const job:Model<'Job'>={id:'fixture-job',type:'full_cache',status:'queued',progress:0,created_at:''}
    await db.jobs.put({key:bookKey(owner,id),owner,bookId:id,job})
    const pending=defer<Model<'Job'>>();vi.spyOn(api,'job').mockImplementationOnce(()=>pending.promise)
    await open();await vi.waitFor(()=>expect(card().textContent).toContain('正在同步任务状态'))
    expect(card().textContent).toContain('fixture-job')
    if(outcome==='confirmed')pending.resolve(job);else pending.reject(new TypeError('fixture offline'))
    await vi.waitFor(()=>expect(host.textContent).toContain(outcome==='confirmed'?'当前已有进行中的缓存任务':'当前任务状态待核实'))
    expect(button('提交后台缓存')?.disabled).toBe(true)
  })
})
