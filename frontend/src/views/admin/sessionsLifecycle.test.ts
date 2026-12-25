import {createApp,nextTick,type App} from 'vue'
import {afterEach,expect,it,vi} from 'vitest'
import * as client from '@/api/client'
import SessionsView from './SessionsView.vue'
type Device=Awaited<ReturnType<typeof client.listDevices>>[number]
const device=(id:string):Device=>({id,created_at:'',expires_at:'2027-01-01T00:00:00Z',persistent:false})
const current=device('fixture-current'),other=device('fixture-other')
function defer<T>(){let resolve!:(v:T)=>void,reject!:(e:unknown)=>void;const promise=new Promise<T>((a,b)=>{resolve=a;reject=b});return{promise,resolve,reject}}
function session(id='fixture-user',sid=current.id){client.setSession({user:{id,username:id,role:'user',created_at:''},access_token:sid})}
let app:App|undefined,host:HTMLDivElement
afterEach(()=>{app?.unmount();host?.remove();client.setSession(null);vi.restoreAllMocks()})
async function mount(rows:Device[]=[current,other]){
 session()
 const list=vi.spyOn(client,'listDevices').mockResolvedValue(rows),revoke=vi.spyOn(client,'revokeDevice').mockResolvedValue(undefined)
 host=document.createElement('div');document.body.append(host)
 app=createApp(SessionsView);app.mount(host)
 await vi.waitFor(()=>expect(list).toHaveBeenCalledTimes(1));await nextTick()
 const button=(label:string)=>[...host.querySelectorAll<HTMLButtonElement>('button')].find(b=>b.textContent?.trim()===label)
 const click=async(label:string)=>{expect(button(label)).toBeDefined();button(label)!.click();await nextTick()}
 const rowClick=async(label:string)=>{const b=host.querySelector<HTMLButtonElement>('button[aria-label="'+label+'"]');expect(b).not.toBeNull();b!.click();await nextTick()}
 return{list,revoke,click,rowClick,button}
}
it('requires inline confirmation for current and other device; all and single are mutually exclusive',async()=>{
 const x=await mount()
 await x.rowClick('撤销此设备');expect(x.revoke).not.toHaveBeenCalled();expect(host.querySelector('[role=group]')?.textContent).toContain('确认撤销')
 await x.click('取消');expect(host.querySelector('[role=group]')).toBeNull()
 await x.rowClick('撤销当前设备');expect(x.revoke).not.toHaveBeenCalled();expect(x.button('确认撤销当前设备')).toBeDefined()
 await x.click('退出所有设备');expect(host.querySelector('.device-confirm')).toBeNull();expect(x.button('确认退出所有设备')).toBeDefined()
 await x.rowClick('撤销此设备');expect(x.button('确认退出所有设备')).toBeUndefined()
 await x.click('确认撤销');await vi.waitFor(()=>expect(x.revoke).toHaveBeenCalledExactlyOnceWith(other.id))
 expect(host.querySelectorAll('.device-list li')).toHaveLength(1)
 expect(host.textContent).toContain('当前设备')
 expect(host.querySelector('.device-confirm')).toBeNull()
})
it.each(['resolve','reject'] as const)('late old list %s cannot clear new session busy or publish stale data/error',async(outcome)=>{
 const x=await mount();const a=defer<Device[]>(),b=defer<Device[]>()
 x.list.mockImplementationOnce(()=>a.promise).mockImplementationOnce(()=>b.promise)
 await x.rowClick('撤销此设备');await x.click('刷新')
 expect(host.querySelector('.device-confirm')).toBeNull()
 expect(host.querySelector('[role=status]')?.textContent).toContain('正在读取登录设备')
 session('second-user','second-device');await nextTick()
 expect(host.querySelector('.device-list')).toBeNull();expect(x.button('刷新')?.disabled).toBe(false)
 await x.click('刷新');expect(x.button('刷新')?.disabled).toBe(true)
 if(outcome==='resolve')a.resolve([device('stale')]);else a.reject(new Error('old fixture'))
 await nextTick();await Promise.resolve();await nextTick()
 expect(x.button('刷新')?.disabled).toBe(true)
 expect(host.querySelector('[role=alert]')).toBeNull()
 expect(host.querySelector('.device-list')).toBeNull()
 b.resolve([device('second-device')]);await vi.waitFor(()=>expect(x.button('刷新')?.disabled).toBe(false))
 expect(host.querySelectorAll('.device-list li')).toHaveLength(1);expect(host.textContent).toContain('当前设备')
})
it('late revoke cannot dismiss a newer session confirmation',async()=>{
 const x=await mount();const a=defer<void>()
 x.revoke.mockImplementationOnce(()=>a.promise)
 await x.rowClick('撤销此设备');await x.click('确认撤销')
 expect(host.querySelector('[role=status]')?.textContent).toContain('正在撤销登录设备')
 session('second-user','second-device');await nextTick()
 x.list.mockResolvedValue([device('second-device')]);await x.click('刷新');await vi.waitFor(()=>expect(host.textContent).toContain('当前设备'))
 await x.click('退出所有设备');expect(x.button('确认退出所有设备')).toBeDefined()
 a.reject(new Error('old failure'));await nextTick();await Promise.resolve();await nextTick()
 expect(x.button('确认退出所有设备')).toBeDefined();expect(host.querySelector('[role=alert]')).toBeNull()
})
it('shows populated pagination progress, uses last cursor, and keeps list while loading',async()=>{
 const rows=Array.from({length:100},(_,i)=>device('fixture-'+i))
 const x=await mount(rows);const pending=defer<Device[]>()
 x.list.mockImplementationOnce(()=>pending.promise)
 await x.click('加载下一页')
 expect(x.list).toHaveBeenLastCalledWith('fixture-99')
 expect(host.querySelectorAll('.device-list li')).toHaveLength(100)
 expect(host.querySelector('[role=status]')?.textContent).toContain('正在加载更多登录设备')
 expect(x.button('刷新')?.disabled).toBe(true)
 pending.resolve([device('next')]);await vi.waitFor(()=>expect(host.querySelectorAll('.device-list li')).toHaveLength(101))
 expect(host.querySelector('[role=status]')).toBeNull();expect(x.button('加载下一页')).toBeUndefined()
})
it('empty status and confirmed failure are distinct; failed revocation preserves row',async()=>{
 const x=await mount([])
 expect(host.querySelector('[role=status]')?.textContent).toContain('暂无可显示')
 x.list.mockRejectedValueOnce(new Error('fixture read error'));await x.click('刷新');await vi.waitFor(()=>expect(host.querySelector('[role=alert]')).not.toBeNull())
 expect(host.querySelector('[role=status]')).toBeNull()
 x.list.mockResolvedValue([other]);await x.click('刷新');await vi.waitFor(()=>expect(host.querySelectorAll('.device-list li')).toHaveLength(1))
 x.revoke.mockRejectedValueOnce(new Error('fixture revoke error'));await x.rowClick('撤销此设备');await x.click('确认撤销')
 await vi.waitFor(()=>expect(host.querySelector('[role=alert]')).not.toBeNull())
 expect(host.querySelectorAll('.device-list li')).toHaveLength(1);expect(host.querySelector('.device-confirm')).toBeNull()
})
