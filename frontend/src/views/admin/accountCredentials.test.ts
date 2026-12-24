import { createApp, nextTick, type App } from 'vue'
import { createPinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { afterEach, expect, it, vi } from 'vitest'
import { setSession } from '@/api/client'
import { useUser } from '@/stores/user'
import AccountsView from './AccountsView.vue'

let app:App|undefined,host:HTMLDivElement
afterEach(()=>{app?.unmount();host?.remove();setSession(null);vi.unstubAllGlobals()})
async function mount(failure?:{status:number;code:string}){
 const actor={id:'aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa',username:'fixture',role:'user' as const,created_at:''}
 setSession({user:actor,access_token:actor.id})
 const f=vi.fn(async (_path:string,_init:RequestInit)=>failure?Response.json({error:{code:failure.code}},{status:failure.status}):new Response(null,{status:204}))
 vi.stubGlobal('fetch',f)
 const pinia=createPinia(),router=createRouter({history:createMemoryHistory(),routes:[{path:'/settings/accounts',component:AccountsView},{path:'/login',component:{template:'<p>login</p>'}}]})
 await router.push('/settings/accounts')
 app=createApp(AccountsView);app.use(pinia).use(router);host=document.createElement('div');document.body.append(host);app.mount(host)
 const form=host.querySelector<HTMLFormElement>('#change-username')!
 expect(form).not.toBeNull();expect(host.querySelectorAll('main > form')).toHaveLength(1)
 const current=form.querySelector<HTMLInputElement>('input[name="current-password"]')!,name=form.querySelector<HTMLInputElement>('input[name="account-new-handle"]')!,pw=form.querySelector<HTMLInputElement>('input[name="new-password"]')!,confirm=form.querySelector<HTMLInputElement>('input[name="confirm-new-password"]')!
 const fill=async(el:HTMLInputElement,v:string)=>{el.value=v;el.dispatchEvent(new Event('input',{bubbles:true}));await nextTick()}
 const submit=()=>form.dispatchEvent(new Event('submit',{bubbles:true,cancelable:true}))
 return {f,form,router,store:useUser(pinia),current,name,pw,confirm,fill,submit}
}
it.each([
 ['renamed','','username','usernameChanged'],['','NewPass99','password','passwordChanged'],['renamed','NewPass99','credentials','credentialsChanged']
])('submits one self-service request and redirects once (%s %s)',async(name,pw,path,query)=>{
 const x=await mount();const replace=vi.spyOn(x.router,'replace')
 await x.fill(x.current,'OldPass99');await x.fill(x.name,name);await x.fill(x.pw,pw);await x.fill(x.confirm,pw);x.submit()
 await vi.waitFor(()=>expect(x.router.currentRoute.value.query[query]).toBe('1'))
 expect(replace).toHaveBeenCalledTimes(1);expect(x.f).toHaveBeenCalledTimes(1);expect(x.f.mock.calls[0]![0]).toBe('/api/v1/auth/'+path)
 const body=JSON.parse(String(x.f.mock.calls[0]![1].body))
 expect(body).toEqual({current_password:'OldPass99',...(name?{new_username:name}:{}),...(pw?{new_password:pw}:{})})
 expect(x.current.value).toBe('');expect(x.pw.value).toBe('');expect(x.confirm.value).toBe('')
})
it('rejects empty changes, case-only rename and mismatched password; no autofill username attribute',async()=>{
 const x=await mount()
 expect(x.current.autocomplete).toBe('current-password');expect(x.name.autocomplete).toBe('off');expect(x.name.getAttribute('autocapitalize')).toBe('none');expect(x.name.getAttribute('spellcheck')).toBe('false');expect(x.name.maxLength).toBe(64)
 expect(x.pw.autocomplete).toBe('new-password');expect(x.confirm.autocomplete).toBe('new-password')
 await x.fill(x.current,'OldPass99');x.submit();await nextTick();expect(host.textContent).toContain('请至少填写新用户名或新密码')
 await x.fill(x.name,'FIXTURE');x.submit();await nextTick();expect(host.textContent).toContain('不能只调整大小写')
 await x.fill(x.name,'renamed');await x.fill(x.pw,'NewPass99');await x.fill(x.confirm,'Different9');x.submit();await nextTick();expect(x.f).not.toHaveBeenCalled()
 x.store.user={id:'other',username:'other',role:'user',created_at:''};await nextTick()
 for(const el of [x.current,x.name,x.pw,x.confirm])expect(el.value).toBe('')
})
it.each([[422,'invalid_current_password','当前密码不正确'],[409,'account_conflict','该用户名已被使用'],[503,'account_rename_unavailable','尚未启用改名'],[500,'unknown','结果未确认']] as const)('reports %s and clears secrets',async(status,code,msg)=>{
 const x=await mount({status,code})
 await x.fill(x.current,'OldPass99');await x.fill(x.name,'renamed');await x.fill(x.pw,'NewPass99');await x.fill(x.confirm,'NewPass99');x.submit()
 await vi.waitFor(()=>expect(host.textContent).toContain(msg))
 expect(x.f).toHaveBeenCalledTimes(1);expect(x.current.value).toBe('');expect(x.pw.value).toBe('');expect(x.confirm.value).toBe('')
})
