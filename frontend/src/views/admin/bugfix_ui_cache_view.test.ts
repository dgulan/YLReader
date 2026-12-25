import 'fake-indexeddb/auto'
import { createApp, h, nextTick, type App } from 'vue'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { afterEach, expect, it, vi } from 'vitest'
import { setSession, type Model } from '@/api/client'
import { api } from '@/api/reader'
import ReplaceRulesView from './ReplaceRulesView.vue'
let app:App|undefined,host:HTMLDivElement
afterEach(()=>{app?.unmount();host?.remove();setSession(null);vi.restoreAllMocks()})
it('YLB-038 view clears abandoned draft and permits navigation after recovered session',async()=>{
 const login=(id:string,session:string)=>setSession({user:{id,username:id,role:'user',created_at:''},access_token:session})
 login('owner-a','a')
 const read=vi.spyOn(api,'replaceRules').mockResolvedValue([])
 let reject!: (e:Error)=>void
 vi.spyOn(api,'createReplaceRule').mockImplementation(()=>new Promise((_resolve,r)=>{reject=r}))
 const router=createRouter({history:createMemoryHistory(),routes:[{path:'/rules',component:ReplaceRulesView},{path:'/settings',component:{render:()=>h('div','settings')}}]})
 await router.push('/rules');host=document.createElement('div');document.body.append(host)
 app=createApp({render:()=>h(RouterView)}).use(router);app.mount(host)
 await vi.waitFor(()=>expect(host.textContent).toContain('暂无净化规则'))
 const fill=async(label:string,value:string)=>{const el=host.querySelector<HTMLInputElement|HTMLTextAreaElement>(`[aria-label="${label}"]`)!;el.value=value;el.dispatchEvent(new Event('input',{bubbles:true}));await nextTick()}
 await fill('规则名称','old private draft');await fill('替换表达式','old private pattern')
 host.querySelector('.rules-editor form')!.dispatchEvent(new Event('submit',{bubbles:true,cancelable:true}))
 await vi.waitFor(()=>expect(reject).toBeDefined())
 setSession(null);reject(new Error('old request'));await nextTick()
 login('owner-a','restored');await vi.waitFor(()=>expect(read).toHaveBeenCalledTimes(2))
 await vi.waitFor(()=>expect(host.textContent).toContain('暂无净化规则'))
 expect(host.querySelector<HTMLInputElement>('[aria-label="规则名称"]')?.value).toBe('')
 expect(host.textContent).not.toContain('有未保存修改')
 await router.push('/settings');expect(router.currentRoute.value.path).toBe('/settings')
})
