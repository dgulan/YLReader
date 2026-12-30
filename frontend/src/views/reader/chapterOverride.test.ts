import { createApp, h, nextTick, ref, type App } from 'vue'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { api } from '@/api/reader'
import { setSession, type Model } from '@/api/client'
import ChapterOverrideDialog from './ChapterOverrideDialog.vue'

let app: App
let host: HTMLDivElement
const bookId = ref('book-1')
const isOverridden = ref(false)
const stale = ref(false)
const updatedEvents: number[] = []
const child = ref<InstanceType<typeof ChapterOverrideDialog>>()

if (!HTMLDialogElement.prototype.showModal) {
  Object.defineProperty(HTMLDialogElement.prototype, 'showModal', { configurable: true, writable: true, value() {} })
}
if (!HTMLDialogElement.prototype.close) {
  Object.defineProperty(HTMLDialogElement.prototype, 'close', { configurable: true, writable: true, value() {} })
}

beforeEach(() => {
  for(const k of Object.keys(sessionStorage))if(k.startsWith("ylreader:unconfirmed-reader:"))sessionStorage.removeItem(k)
  bookId.value = 'book-1'
  isOverridden.value = false
  stale.value = false
  updatedEvents.length = 0
  setSession({
    access_token: 'a',
    refresh_token: 'r',
    token_type: 'Bearer',
    expires_in: 900,
    user: { id: 'u1', username: 'reader', role: 'user', token_version: 1, created_at: '' },
  })
  vi.spyOn(HTMLDialogElement.prototype, 'showModal').mockImplementation(function (this: HTMLDialogElement) {
    this.open = true
  })
  vi.spyOn(HTMLDialogElement.prototype, 'close').mockImplementation(function (this: HTMLDialogElement) {
    this.open = false
  })
  host = document.createElement('div')
  document.body.append(host)
  app = createApp({
    render: () =>
      h(ChapterOverrideDialog, {
        ref: child,
        bookId: bookId.value,
        chapterIndex: 3,
        overrideRevision: "observed-revision",
        chapterTitle: '第四章 试抓测试',
        isOverridden: isOverridden.value,
        stale: stale.value,
        onUpdated: (idx: number) => updatedEvents.push(idx),
      }),
  })
  app.mount(host)
})

afterEach(() => {
  app?.unmount()
  host?.remove()
  setSession(null)
  vi.restoreAllMocks()
})

it('submits trial fetch override, displays content_preview, and clears override', async () => {
  vi.spyOn(api, 'sources').mockResolvedValue({
    items: [{ id: 's2', book_source_name: '备用源二', book_source_type: 0, enabled: true }],
    page: 1,
    page_size: 100,
    total: 1,
  } as Model<'SourcePage'>)
  const setSpy = vi.spyOn(api, 'setChapterOverride').mockResolvedValue({
    book_id: 'book-1',
    chapter_index: 3,
    source_id: 's2',
    source_name: '备用源二',
    chapter_url: 'https://s2.example.com/c/3',
    content_preview: '这是试抓回来的正文前512字符预览内容',
    status: 'active',
    created_at: '',
    updated_at: '',
  })
  const delSpy = vi.spyOn(api, 'deleteChapterOverride').mockResolvedValue(undefined)

  await child.value!.open()
  await nextTick()

  const input = host.querySelector<HTMLInputElement>('input[type="url"]')!
  input.value = 'https://s2.example.com/c/3'
  input.dispatchEvent(new Event('input'))
  const form = host.querySelector('form')!
  form.dispatchEvent(new Event('submit', { cancelable: true }))

  await vi.waitFor(() => expect(host.textContent).toContain('这是试抓回来的正文前512字符预览内容'))
  expect(setSpy).toHaveBeenCalledTimes(1)
  expect(setSpy).toHaveBeenCalledWith('book-1', 3, { chapter_url: 'https://s2.example.com/c/3' }, expect.any(AbortSignal))
  expect(updatedEvents).toEqual([3])

  isOverridden.value = true
  await nextTick()
  const clearBtn = [...host.querySelectorAll('button')].find(b => b.textContent?.includes('清除本章覆盖'))!
  clearBtn.click()
  await vi.waitFor(() => expect(delSpy).toHaveBeenCalledTimes(1))
  expect(delSpy).toHaveBeenCalledWith('book-1', 3, expect.any(AbortSignal), 'observed-revision')
  expect(updatedEvents).toEqual([3, 3])
})

it('R2-FE06 aborts a stalled override mutation without reporting success', async () => {
  vi.spyOn(api,'sources').mockResolvedValue({items:[],page:1,page_size:100,total:0})
  const request = vi.spyOn(api,'setChapterOverride').mockReturnValue(new Promise(() => {}))
  await child.value!.open()
  await nextTick()
  vi.useFakeTimers()
  try {
    const input = host.querySelector<HTMLInputElement>('input[type=url]')!
    input.value='https://fixture.invalid/override'
    input.dispatchEvent(new Event('input'))
    host.querySelector('form')!.dispatchEvent(new Event('submit',{cancelable:true}))
    await vi.advanceTimersByTimeAsync(15001)
    expect(request.mock.calls[0]![3]?.aborted).toBe(true)
    expect(host.querySelector<HTMLButtonElement>('button[autofocus]')!.disabled).toBe(false)
    expect(host.textContent).toContain('未确认')
    expect(updatedEvents).toEqual([])
  } finally { vi.useRealTimers() }
})

it('R1-FE FE06 no repeat mutation after uncertain deadline',async()=>{
 vi.spyOn(api,'sources').mockResolvedValue({items:[],page:1,page_size:100,total:0})
 const request=vi.spyOn(api,'setChapterOverride').mockReturnValue(new Promise(()=>{}))
 await child.value!.open();await nextTick();vi.useFakeTimers()
 try{const input=host.querySelector<HTMLInputElement>('input[type=url]')!;input.value='https://fixture.invalid/override';input.dispatchEvent(new Event('input'))
 const form=host.querySelector('form')!;form.dispatchEvent(new Event('submit',{cancelable:true}));await vi.advanceTimersByTimeAsync(15001);expect(host.textContent).toContain('未确认')
 form.dispatchEvent(new Event('submit',{cancelable:true}));await nextTick();console.log({calls:request.mock.calls.length,updatedEvents});expect(request).toHaveBeenCalledTimes(1)
 }finally{vi.useRealTimers()}
})

it('R1-FE F3 uncertain clear is fenced after dialog reopen until authoritative state confirms',async()=>{
 isOverridden.value=true;await nextTick()
 vi.spyOn(api,'sources').mockResolvedValue({items:[],page:1,page_size:100,total:0})
 const clear=vi.spyOn(api,'deleteChapterOverride').mockReturnValue(new Promise(()=>{}))
 const toc=vi.spyOn(api,'chapters').mockResolvedValue({items:[{chapter_index:3,is_overridden:true,is_volume:false}]} as Model<'ChapterList'>)
 await child.value!.open();await nextTick();vi.useFakeTimers()
 const button=()=>[...host.querySelectorAll('button')].find(b=>b.textContent?.includes('清除本章覆盖'))!
 try{
  button().click();await vi.advanceTimersByTimeAsync(15001);expect(host.textContent).toContain('未确认');button().click();expect(clear).toHaveBeenCalledTimes(1)
  host.querySelector<HTMLButtonElement>('button[autofocus]')!.click();await child.value!.open();await nextTick()
  expect(button().disabled).toBe(true);expect(toc).toHaveBeenCalled();expect(clear).toHaveBeenCalledTimes(1)
  host.querySelector<HTMLButtonElement>('button[autofocus]')!.click();toc.mockResolvedValue({items:[{chapter_index:3,is_overridden:false,is_volume:false}]} as Model<'ChapterList'>)
  await child.value!.open();await nextTick();expect(updatedEvents).toEqual([3]);expect(clear).toHaveBeenCalledTimes(1)
 }finally{vi.useRealTimers()}
})

const fixtureSourcePage={items:[{id:'s2',book_source_name:'测试书源',book_source_type:0,enabled:true}],page:1,page_size:100,total:1} as Model<'SourcePage'>
const fixtureOverride={book_id:'book-1',chapter_index:3,source_id:'s2',source_name:'测试书源',chapter_url:'https://fixture.invalid/good',content_preview:'修订后成功正文',status:'active',created_at:'',updated_at:''} as Model<'ChapterOverride'>
function submitAddress(url:string){
 const input=host.querySelector<HTMLInputElement>('input[type=url]')!;input.value=url;input.dispatchEvent(new Event('input'))
 const select=host.querySelector<HTMLSelectElement>('select')!;select.value='s2';select.dispatchEvent(new Event('change'))
 host.querySelector('form')!.dispatchEvent(new Event('submit',{cancelable:true}))
}
const submitButton=()=>host.querySelector<HTMLButtonElement>('button[type=submit]')!
const closeDialog=()=>host.querySelector<HTMLButtonElement>('button[autofocus]')!.click()
const testError=async(status:number,code:string)=>{const {ApiError}=await import('@/api/client');return new ApiError(status,code,{error:{code,message:'明确试抓失败'}})}
it.each([[502,'source_request_failed'],[502,'response_too_large'],[502,'redirect_limit'],[504,'source_timeout'],[504,'sandbox_timeout']] as const)('R2-R1-02 explicit trial failure allows corrected URL and reopen: %s %s',async(status,code)=>{
 vi.spyOn(api,'sources').mockResolvedValue(fixtureSourcePage)
 vi.spyOn(api,'chapters').mockResolvedValue({items:[{chapter_index:3,is_overridden:false,is_volume:false}]} as Model<'ChapterList'>)
 const request=vi.spyOn(api,'setChapterOverride').mockRejectedValueOnce(await testError(status,code)).mockResolvedValue(fixtureOverride)
 await child.value!.open();submitAddress('https://fixture.invalid/bad')
 await vi.waitFor(()=>expect(host.querySelector('[role=alert]')).not.toBeNull())
 expect(updatedEvents).toEqual([])
 expect(submitButton().disabled).toBe(false)
 closeDialog();await child.value!.open();await nextTick()
 expect(submitButton().disabled).toBe(false)
 submitAddress('https://fixture.invalid/good')
 await vi.waitFor(()=>expect(updatedEvents).toEqual([3]))
 expect(request).toHaveBeenCalledTimes(2);expect(request.mock.calls[1]![2]).toEqual({chapter_url:'https://fixture.invalid/good',source_id:'s2'})
})
it('R2-R1-02 explicit trial failure does not block clearing an existing override',async()=>{
 isOverridden.value=true;await nextTick();vi.spyOn(api,'sources').mockResolvedValue(fixtureSourcePage)
 vi.spyOn(api,'setChapterOverride').mockRejectedValue(await testError(502,'source_request_failed'))
 const clear=vi.spyOn(api,'deleteChapterOverride').mockResolvedValue(undefined)
 await child.value!.open();submitAddress('https://fixture.invalid/bad');await vi.waitFor(()=>expect(host.querySelector('[role=alert]')).not.toBeNull())
 const btn=[...host.querySelectorAll('button')].find(b=>b.textContent?.includes('清除本章覆盖'))!
 expect(btn.disabled).toBe(false);btn.click();await vi.waitFor(()=>expect(updatedEvents).toEqual([3]));expect(clear).toHaveBeenCalledTimes(1)
})
it.each([[502,'http_error'],[504,'http_error'],[500,'internal_error'],[503,'service_unavailable'],[502,'source_timeout'],[504,'source_request_failed'],[502,'session_account_changed']] as const)('R2-R1-02 unknown or mismatched error remains fenced: %s %s',async(status,code)=>{
 vi.spyOn(api,'sources').mockResolvedValue(fixtureSourcePage);vi.spyOn(api,'chapters').mockResolvedValue({items:[{chapter_index:3,is_overridden:false,is_volume:false}]} as Model<'ChapterList'>)
 const request=vi.spyOn(api,'setChapterOverride').mockRejectedValue(await testError(status,code))
 await child.value!.open();submitAddress('https://fixture.invalid/bad');await vi.waitFor(()=>expect(host.textContent).toContain('未确认'))
 closeDialog();await child.value!.open();await nextTick();expect(submitButton().disabled).toBe(true);submitAddress('https://fixture.invalid/good');expect(request).toHaveBeenCalledTimes(1)
})
it.each([new TypeError('offline'),new SyntaxError('invalid JSON')])('R2-R1-02 transport or parse ambiguity remains fenced: %s',async(error)=>{
 vi.spyOn(api,'sources').mockResolvedValue(fixtureSourcePage);const request=vi.spyOn(api,'setChapterOverride').mockRejectedValue(error)
 await child.value!.open();submitAddress('https://fixture.invalid/bad');await vi.waitFor(()=>expect(host.textContent).toContain('未确认'));expect(submitButton().disabled).toBe(true)
 submitAddress('https://fixture.invalid/good');expect(request).toHaveBeenCalledTimes(1)
})

it('R2-R1-02 explicit rejected mutation does not persist through same-tab remount',async()=>{
 vi.spyOn(api,'sources').mockResolvedValue(fixtureSourcePage)
 vi.spyOn(api,'chapters').mockResolvedValue({items:[{chapter_index:3,is_overridden:false,is_volume:false}]} as Model<'ChapterList'>)
 const request=vi.spyOn(api,'setChapterOverride').mockRejectedValueOnce(await testError(502,'source_request_failed')).mockResolvedValue(fixtureOverride)
 await child.value!.open();submitAddress('https://fixture.invalid/bad');await vi.waitFor(()=>expect(host.querySelector('[role=alert]')).not.toBeNull())
 app.unmount();app=createApp({render:()=>h(ChapterOverrideDialog,{ref:child,bookId:bookId.value,chapterIndex:3,chapterTitle:'第四章',isOverridden:false,onUpdated:(idx:number)=>updatedEvents.push(idx)})});app.mount(host)
 await child.value!.open();await nextTick();expect(submitButton().disabled).toBe(false)
 submitAddress('https://fixture.invalid/good');await vi.waitFor(()=>expect(updatedEvents).toEqual([3]));expect(request).toHaveBeenCalledTimes(2)
})
it('R2-R1-02 a 502 with unverified business envelope is not an explicit trial rejection',async()=>{
 const {ApiError}=await import('@/api/client');vi.spyOn(api,'sources').mockResolvedValue(fixtureSourcePage)
 const request=vi.spyOn(api,'setChapterOverride').mockRejectedValue(new ApiError(502,'source_request_failed',null))
 await child.value!.open();submitAddress('https://fixture.invalid/bad');await vi.waitFor(()=>expect(host.textContent).toContain('未确认'))
 expect(submitButton().disabled).toBe(true);submitAddress('https://fixture.invalid/good');expect(request).toHaveBeenCalledTimes(1)
})

it('lets the reader clear a stale record without describing it as active', async () => {
  stale.value = true
  await nextTick()
  vi.spyOn(api, 'sources').mockResolvedValue(fixtureSourcePage)
  const clear = vi.spyOn(api, 'deleteChapterOverride').mockResolvedValue(undefined)
  await child.value!.open()
  expect(host.textContent).toContain('单章覆盖已失效')
  expect(host.textContent).not.toContain('当前正在使用')
  Array.from(host.querySelectorAll('button')).find(b => b.textContent?.includes('清除本章覆盖'))!.click()
  await vi.waitFor(() => expect(updatedEvents).toEqual([3]))
  expect(clear).toHaveBeenCalledOnce()
})
