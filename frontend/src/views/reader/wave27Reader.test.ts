import 'fake-indexeddb/auto'
import { createApp, effectScope, h, nextTick, ref, type App } from 'vue'
import { createPinia } from 'pinia'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { ApiError, setSession, type Model } from '@/api/client'
import { api } from '@/api/reader'
import { bookKey, db } from '@/db/chapters'
import { useCacheTask } from '@/views/admin/cacheTask'
import ReaderView from '@/views/reader/ReaderView.vue'

let app: App | undefined, host: HTMLDivElement
function login(id: string) {
  setSession({ access_token:'synthetic-test-a',refresh_token:'synthetic-test-r',token_type:'Bearer',expires_in:900,
    user:{ id,username:id,role:'user',token_version:1,created_at:'' } })
}
function held() {
  let resolve!: (job:Model<'Job'>)=>void
  let reject!: (error:unknown)=>void
  const promise=new Promise<Model<'Job'>>((yes,no)=>{resolve=yes;reject=no})
  return {promise,resolve,reject}
}
const job = (id: string,status: Model<'Job'>['status']='queued'):Model<'Job'> =>
  ({ id,type:'full_cache',status,progress:0,created_at:'' })
const section = { id:1,chapter_index:0,sort_order:0,title:'chapter-0',normalized_title:'chapter-0',url:'https://fixture.invalid/chapter',is_volume:false,is_overridden:false,word_count:5 }
const scopes: ReturnType<typeof effectScope>[]=[]
beforeEach(async ()=>{
  for (const name of ['showModal','close'] as const) {
    if (!HTMLDialogElement.prototype[name]) Object.defineProperty(HTMLDialogElement.prototype,name,{
      configurable:true, writable:true, value(this:HTMLDialogElement) { this.open = name==='showModal' },
    })
  }
  if (!Range.prototype.getBoundingClientRect) Object.defineProperty(Range.prototype,'getBoundingClientRect',{
    configurable:true, value:()=>new DOMRect(0,100,1,1),
  })
  await db.open()
  await Promise.all([db.books.clear(),db.chapters.clear(),db.jobs.clear(),db.positions.clear(),db.preferences.clear()])
  login('owner-a')
  host=document.createElement('div')
  document.body.append(host)
  vi.stubGlobal('fetch',vi.fn(()=>Promise.reject(new Error('unconfigured synthetic fetch'))))
  vi.spyOn(api,'settings').mockResolvedValue({})
  vi.spyOn(api,'book').mockImplementation(async id=>({
    id,name:id,author:'',book_type:id==='local'?'local':'online',status:'unknown',needs_source:false,override_count:0,total_chapters:150,
    active_source_id:'source-'+id,version:1,created_at:'',updated_at:'',
  }))
  vi.spyOn(api,'chapters').mockImplementation(async id=>({book_id:id,source_id:'source-'+id,total:150,items:[section]}))
  vi.spyOn(api,'progress').mockImplementation(async id=>({book_id:id,chapter_index:0,char_offset:0,chapter_ratio:0,version:1}))
  vi.spyOn(api,'saveProgress').mockImplementation(async (id,data,version)=>({ ...data,book_id:id,version:version+1 }))
  vi.spyOn(api,'content').mockImplementation(async id=>({chapter:section,content:'fixture-'+id,cached:false,word_count:5,
    source_id:'source-'+id,is_overridden:false,prev_chapter_index:null,next_chapter_index:null}))
})
afterEach(()=>{
  app?.unmount()
  app=undefined
  for(const scope of scopes.splice(0)) scope.stop()
  host.remove()
  setSession(null)
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})
const button = (label:string) => [...host.querySelectorAll('button')].find(e=>e.textContent?.trim()===label)
const cacheButton = (n:number)=>button(n+' 章')
const status = ()=>[...host.querySelectorAll('[role="status"]')].map(el=>el.textContent).join(' ')
async function ready(id:string) {
  await vi.waitFor(()=>expect(host.textContent).toContain('fixture-'+id))
  await vi.waitFor(()=>expect(button('设置')?.disabled).toBe(false))
}
async function mount(id:string) {
  const r=createRouter({history:createMemoryHistory(),routes:[
    { path:'/reader/:bookId', name:'reader', component:ReaderView },
    { path:'/bookshelf',name:'bookshelf',component:{render:()=>h('div')} },
    { path:'/login',name:'login',component:{render:()=>h('div')} },
  ]})
  await r.push('/reader/'+id)
  app=createApp({render:()=>h(RouterView)})
  app.use(createPinia()); app.use(r); app.mount(host)
  await ready(id)
  return r
}
async function settings() {
  if (button('设置')?.getAttribute('aria-expanded')!=='true') button('设置')!.click()
  await nextTick()
}
it('W27 0374 hides unusable cache actions for local books only',async()=>{
  const submit=vi.spyOn(api,'cacheBook').mockResolvedValue(job('online-job'))
  const router=await mount('local')
  await settings()
  expect.soft(cacheButton(15)).toBeUndefined()
  expect.soft(button('书签')).toBeTruthy()
  cacheButton(15)?.click()
  expect.soft(submit).not.toHaveBeenCalled()
  await router.push('/reader/online')
  await ready('online')
  await settings()
  expect(cacheButton(15)?.disabled).toBe(false)
  cacheButton(15)!.click()
  await vi.waitFor(()=>expect(submit).toHaveBeenLastCalledWith('online',{ from_chapter:0,to_chapter:14 }))
})
it('W27 0303 records accepted job for the task controller and exact cancel',async()=>{
  vi.spyOn(api,'cacheBook').mockResolvedValue(job('quick-accepted'))
  const lookup=vi.spyOn(api,'job').mockResolvedValueOnce(job('quick-accepted')).mockResolvedValueOnce(job('quick-accepted','canceled'))
  const cancel=vi.spyOn(api,'cancelJob').mockResolvedValue(undefined)
  await mount('online'); await settings(); cacheButton(15)!.click()
  await vi.waitFor(()=>expect(status()).toContain('已提交缓存任务'))
  const row=await db.jobs.get(bookKey('owner-a','online'))
  expect(row).toMatchObject({owner:'owner-a',bookId:'online',job:{id:'quick-accepted'}})
  expect(await db.jobs.get(bookKey('owner-b','online'))).toBeUndefined()
  const scope=effectScope()
  scopes.push(scope)
  const controller=scope.run(()=>useCacheTask(ref('online')))!
  await controller.load()
  expect(controller.job.value?.id).toBe('quick-accepted')
  await controller.cancel()
  expect(cancel).toHaveBeenCalledExactlyOnceWith('quick-accepted')
  expect(lookup.mock.calls).toEqual([['quick-accepted'],['quick-accepted']])
})
it('W27 0303 keeps rejection and stale receipt out of storage',async()=>{
  const old=held()
  const submit=vi.spyOn(api,'cacheBook').mockRejectedValueOnce(new ApiError(422,'unprocessable_entity',null))
    .mockRejectedValueOnce(new ApiError(409,'conflict',null)).mockReturnValueOnce(old.promise)
  const router=await mount('online')
  await settings()
  cacheButton(15)!.click()
  await vi.waitFor(()=>expect(status()).toContain('unprocessable_entity'))
  cacheButton(15)!.click()
  await vi.waitFor(()=>expect(status()).toContain('conflict'))
  expect(await db.jobs.count()).toBe(0)
  cacheButton(15)!.click()
  await vi.waitFor(()=>expect(submit).toHaveBeenCalledTimes(3))
  await router.push('/reader/other')
  await ready('other')
  old.resolve(job('old-book'))
  await nextTick()
  expect(status()).not.toContain('已提交缓存任务')
  expect(await db.jobs.count()).toBe(0)
  expect(submit).toHaveBeenCalledTimes(3)
})
it('W27 0375 suppresses duplicate clicks and keeps a successful status',async()=>{
  const first=held(), duplicate=held()
  const submit=vi.spyOn(api,'cacheBook').mockReturnValueOnce(first.promise).mockReturnValueOnce(duplicate.promise)
  await mount('online'); await settings()
  cacheButton(15)!.click()
  await nextTick()
  expect.soft(cacheButton(15)?.disabled).toBe(true)
  expect.soft(cacheButton(50)?.disabled).toBe(false)
  cacheButton(15)!.click()
  await vi.waitFor(()=>expect(submit).toHaveBeenCalledTimes(1))
  first.resolve(job('once'))
  await nextTick()
  duplicate.reject(new ApiError(409,'conflict',null))
  if(submit.mock.calls.length===1) await duplicate.promise.catch(()=>undefined)
  await vi.waitFor(()=>expect(status()).toContain('已提交缓存任务'))
  await settings()
  expect(cacheButton(15)?.disabled).toBe(false)
})
it('W27 0375 permits distinct requests and explicit retry without late overwrite',async()=>{
  const older=held(), later=held()
  const submit=vi.spyOn(api,'cacheBook').mockReturnValueOnce(older.promise).mockReturnValueOnce(later.promise)
    .mockRejectedValueOnce(new ApiError(409,'conflict',null)).mockResolvedValueOnce(job('retried'))
  await mount('online'); await settings()
  cacheButton(15)!.click()
  cacheButton(50)!.click()
  await vi.waitFor(()=>expect(submit).toHaveBeenCalledTimes(2))
  later.resolve(job('more'))
  await vi.waitFor(()=>expect(status()).toContain('–50'))
  older.reject(new Error('late failure'))
  await nextTick(); await nextTick()
  expect(status()).toContain('–50')
  await settings()
  cacheButton(15)!.click()
  await vi.waitFor(()=>expect(status()).toContain('conflict'))
  cacheButton(15)!.click()
  await vi.waitFor(()=>expect(status()).toContain('–15'))
  expect(submit.mock.calls.map(([,range])=>range.to_chapter)).toEqual([14,49,14,14])
})
it('W27 0375 clears old account status and discards a disposed submission',async()=>{
  const old=held()
  const submit=vi.spyOn(api,'cacheBook').mockResolvedValueOnce(job('ok')).mockReturnValueOnce(old.promise)
  await mount('online'); await settings(); cacheButton(15)!.click()
  await vi.waitFor(()=>expect(status()).toContain('已提交缓存任务'))
  await settings()
  cacheButton(50)!.click()
  await vi.waitFor(()=>expect(submit).toHaveBeenCalledTimes(2))
  login('owner-b')
  await nextTick()
  expect.soft(status()).not.toContain('正在提交')
  expect.soft(cacheButton(15)).toBeUndefined()
  app!.unmount()
  app=undefined
  old.resolve(job('late-account'))
  await nextTick()
  expect(await db.jobs.get(bookKey('owner-b','online'))).toBeUndefined()
  expect(submit).toHaveBeenCalledTimes(2)
})
