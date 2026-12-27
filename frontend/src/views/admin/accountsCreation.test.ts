import { createApp, nextTick, type App } from 'vue'
import { createPinia } from 'pinia'
import { afterEach, expect, it, vi } from 'vitest'
import { setSession } from '@/api/client'
import { useUser } from '@/stores/user'
import AccountsView from './AccountsView.vue'

let app: App | undefined, host: HTMLDivElement
afterEach(() => { app?.unmount(); host?.remove(); setSession(null); vi.unstubAllGlobals() })

async function setup(failure?: { status: number; code: string }) {
  const actor = {id:'fixture-admin', username:'admin', role:'admin' as const, created_at:''}
  setSession({user:actor,access_token:'fixture-session'})
  const created = {id:'fixture-ordinary', username:'second', disabled:false}
  let present = false
  const fetcher = vi.fn(async (path: string, options: RequestInit) => {
    expect(path).toBe('/api/v1/auth/users')
    if (options.method==='GET') return Response.json(present ? [created] : [])
    expect(options.method).toBe('POST')
    expect(JSON.parse(String(options.body))).toEqual({username:'second', password:'SevenAa9'})
    if (failure) return Response.json({error:{code:failure.code}}, {status:failure.status})
    present = true
    return Response.json(created, {status:201})
  })
  vi.stubGlobal('fetch', fetcher)
  const pinia = createPinia()
  const store = useUser(pinia); store.user=actor
  app=createApp(AccountsView);app.use(pinia)
  host=document.createElement('div');document.body.append(host);app.mount(host)
  const form=host.querySelector<HTMLFormElement>('#ordinary-accounts form')!
  await vi.waitFor(()=>expect(host.textContent).toContain("本页没有普通用户。"))
  await vi.waitFor(()=>expect(fetcher).toHaveBeenCalledTimes(1))
  const inputs=form.querySelectorAll<HTMLInputElement>('input')
  async function fill(el: HTMLInputElement, value: string) {
    el.value=value;el.dispatchEvent(new Event('input',{bubbles:true}));await nextTick()
  }
  function submit(){form.dispatchEvent(new Event('submit',{bubbles:true,cancelable:true}))}
  await fill(inputs[0]!, 'second');await fill(inputs[1]!, 'SevenAa9')
  return {fetcher, form, fill, submit, confirmation:form.querySelector<HTMLInputElement>('#confirm-ordinary-password')!}
}

it('does not post a mismatched confirmation, then confirms success and refreshes the real list request', async () => {
  const {fetcher, form, fill, submit, confirmation}=await setup()
  expect(confirmation).not.toBeNull()
  await fill(confirmation, 'Different1')
  expect(form.querySelector('button')!.disabled).toBe(true)
  submit();await nextTick();expect(fetcher).toHaveBeenCalledTimes(1)
  expect(form.textContent).toContain('两次输入的密码不一致')
  await fill(confirmation, 'SevenAa9')
  submit()
  await vi.waitFor(()=>expect(host.querySelector('.account-list')?.textContent).toContain('second'))
  expect(form.textContent).toContain('普通账号已创建：second')
  expect(fetcher.mock.calls.map(([,r])=>r.method)).toEqual(['GET','POST','GET'])
})

it.each([
  [409,'account_conflict','该用户名已被使用'],
  [400,'validation_error','用户名或密码不符合要求'],
  [403,'forbidden','权限不足'],
] as const)('reports the confirmed service outcome %s instead of general uncertainty',async (status,code,notice)=>{
  const {fetcher, form, fill, submit, confirmation}=await setup({status,code})
  await fill(confirmation,'SevenAa9')
  await vi.waitFor(()=>expect(form.querySelector('button')?.disabled).toBe(false))
  submit()
  await vi.waitFor(()=>expect(fetcher.mock.calls.map(([,r])=>r.method)).toEqual(['GET','POST']))
  await vi.waitFor(()=>expect(form.textContent).toContain(notice))
  expect(fetcher.mock.calls.map(([,r])=>r.method)).toEqual(['GET','POST'])
})

it('YLB-039 reloads returning admin and ignores old toggle rejection and busy reset',async()=>{
 const owner=(id:string,role:'admin'|'user')=>({id,username:id,role,created_at:''})
 setSession({user:owner('admin-a','admin'),access_token:'session-a'})
 let rejectOld!: (e:Error)=>void, finishNew!: (r:Response)=>void
 let reads=0
 const fetcher=vi.fn((_path:string,options:RequestInit)=>{
  if(options.method==='PATCH')return new Promise<Response>((_,reject)=>{rejectOld=reject})
  reads++
  if(reads===1)return Promise.resolve(Response.json([{id:'aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa',username:'oldrow',disabled:false}]))
  return new Promise<Response>(resolve=>{finishNew=resolve})
 })
 vi.stubGlobal('fetch',fetcher)
 app=createApp(AccountsView);app.use(createPinia());host=document.createElement('div');document.body.append(host);app.mount(host)
 await vi.waitFor(()=>expect(host.textContent).toContain('oldrow'))
 host.querySelector<HTMLButtonElement>('button[aria-label="停用 oldrow"]')!.click()
 await vi.waitFor(()=>expect(rejectOld).toBeDefined())
 setSession({user:owner('regular','user'),access_token:'session-user'});await nextTick()
 setSession({user:owner('admin-b','admin'),access_token:'session-b'});await nextTick()
 await vi.waitFor(()=>expect(reads).toBe(2))
 rejectOld(new Error('old-session failure'));await nextTick();await Promise.resolve()
 expect(host.textContent).not.toContain('操作未确认')
 const refresh=[...host.querySelectorAll('button')].find(b=>b.textContent?.includes('从第一页刷新'))!
 expect(refresh.disabled).toBe(true)
 finishNew(Response.json([{id:'bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb',username:'newrow',disabled:false}]))
 await vi.waitFor(()=>expect(host.textContent).toContain('newrow'))
 expect(host.textContent).not.toContain('oldrow')
})

it('P2-24 clears successful initial password before stalled account list reload',async()=>{
 const {fetcher,form,fill,submit,confirmation}=await setup();let finish!:(r:Response)=>void
 fetcher.mockImplementationOnce(async()=>Response.json({id:'fixture-ordinary',username:'second',disabled:false},{status:201})).mockImplementationOnce(()=>new Promise(r=>{finish=r}))
 await fill(confirmation,'SevenAa9');await vi.waitFor(()=>expect(form.querySelector('button')?.disabled).toBe(false));submit();await vi.waitFor(()=>expect(finish).toBeDefined())
 try{expect(form.querySelectorAll<HTMLInputElement>('input')[1]!.value).toBe('');expect(confirmation.value).toBe('')}finally{finish(Response.json([]))}
})
