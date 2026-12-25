import 'fake-indexeddb/auto'
import {createApp,h,nextTick,type App} from 'vue'
import {createPinia} from 'pinia'
import {createMemoryHistory,createRouter,RouterView} from 'vue-router'
import {afterEach,expect,it,vi} from 'vitest'
import {setSession,type Model} from '@/api/client'
import {api} from '@/api/reader'
import SettingsView from './SettingsView.vue'
let app:App|undefined,host:HTMLDivElement
afterEach(()=>{app?.unmount();host?.remove();setSession(null);vi.restoreAllMocks()})
it('shows a single unified edit link and removes old admin affordance immediately on account switch',async()=>{
 const a={id:'fixture-admin',username:'alice',role:'admin' as const,created_at:''}
 const b={id:'fixture-regular',username:'bob',role:'user' as const,created_at:''}
 setSession({user:a,access_token:'a'})
 let resolve!:(value:Model<'User'>)=>void
 const me=vi.spyOn(api,'me').mockResolvedValueOnce(a).mockImplementationOnce(()=>new Promise(r=>{resolve=r}))
 vi.spyOn(api,'settings').mockResolvedValue({})
 const router=createRouter({history:createMemoryHistory(),routes:[{path:'/',component:SettingsView},...['/settings/accounts','/settings/sessions','/admin','/settings/replace-rules'].map(path=>({path,component:{render:()=>h('div')}}))]})
 await router.push('/')
 host=document.createElement('div');document.body.append(host)
 app=createApp({render:()=>h(RouterView)}).use(createPinia()).use(router);app.mount(host)
 await vi.waitFor(()=>expect(host.textContent).toContain('alice'))
 const links=()=>[...host.querySelectorAll<HTMLAnchorElement>('.account-security a')]
 expect(links().filter(a=>a.getAttribute('href')==='/settings/accounts'||a.getAttribute('href')==='/settings/accounts#change-username')).toHaveLength(1)
 expect(links().some(a=>a.textContent?.includes('修改账号与密码'))).toBe(true)
 expect(links().some(a=>a.getAttribute('href')==='/settings/accounts#ordinary-accounts')).toBe(true)
 setSession({user:b,access_token:'b'});await nextTick()
 expect(host.textContent).not.toContain('alice');expect(links().some(a=>a.getAttribute('href')==='/settings/accounts#ordinary-accounts')).toBe(false)
 expect(me).toHaveBeenCalledTimes(2)
 resolve(b);await vi.waitFor(()=>expect(host.textContent).toContain('bob'))
 setSession(null);await nextTick();expect(host.textContent).not.toContain('bob');expect(me).toHaveBeenCalledTimes(2)
})
