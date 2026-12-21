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
