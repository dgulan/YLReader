import manifestText from '../../../public/manifest.webmanifest?raw'
import indexHTML from '../../../index.html?raw'
import { createApp, h, nextTick } from 'vue'
import { createPinia } from 'pinia'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { expect, it, vi } from 'vitest'
import { useUser } from '@/stores/user'
import LoginView from './LoginView.vue'

it('renders the exact YLReader brand using the existing login form and installation identity', async () => {
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/login', component: LoginView }] })
  await router.push('/login?credentialsChanged=1')
  const host = document.createElement('div')
  document.body.append(host)
  const app = createApp({ render: () => h(RouterView) })
  app.use(createPinia()).use(router).mount(host)
  try {
    expect(host.querySelector('.login-intro .eyebrow')?.textContent).toBe('YLReader · 私人书房')
    expect(host.querySelectorAll('form')).toHaveLength(1)
    expect(host.querySelector('[role=status]')?.textContent).toContain('用户名和密码已更新')
    expect(host.querySelector('input[autocomplete="current-password"]')).not.toBeNull()
    const manifest = JSON.parse(manifestText)
    expect(manifest).toMatchObject({ name: 'YLReader', short_name: 'YLReader', start_url: '/bookshelf', scope: '/', icons: [{ src: '/icon.svg' }] })
    expect(manifest.id).toBeUndefined()
    expect(indexHTML).toContain('<title>YLReader</title>')
  } finally { app.unmount(); host.remove() }
})

it('P2-25 uses native form submission only, not an extra password keyup handler',async()=>{
 const router=createRouter({history:createMemoryHistory(),routes:[{path:'/login',component:LoginView}]});await router.push('/login')
 const host=document.createElement('div');document.body.append(host);const pinia=createPinia(), login=vi.spyOn(useUser(pinia),'login').mockResolvedValue(false)
 const app=createApp({render:()=>h(RouterView)});app.use(pinia).use(router).mount(host)
 try{const inputs=[...host.querySelectorAll<HTMLInputElement>('input')].filter(x=>x.type!=='checkbox')
 inputs[0]!.value='fixture';inputs[0]!.dispatchEvent(new Event('input',{bubbles:true}));inputs[1]!.value='fixture-pass';inputs[1]!.dispatchEvent(new Event('input',{bubbles:true}));await nextTick()
 inputs[1]!.dispatchEvent(new KeyboardEvent('keyup',{key:'Enter',bubbles:true}));await nextTick();expect(login).not.toHaveBeenCalled()
 host.querySelector('form')!.dispatchEvent(new Event('submit',{bubbles:true,cancelable:true}));await nextTick();expect(login).toHaveBeenCalledTimes(1)}
 finally{app.unmount();host.remove();vi.restoreAllMocks()}
})
