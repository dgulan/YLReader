import 'fake-indexeddb/auto'
import {createApp,h,nextTick,type App} from 'vue'
import {createPinia} from 'pinia'
import {createMemoryHistory,createRouter,RouterView} from 'vue-router'
import {afterEach,beforeEach,expect,it,vi} from 'vitest'
import {setSession,type Model} from '@/api/client'
import {api} from '@/api/reader'
import {db,type CachedPreferences} from '@/db/chapters'
import {useReaderConfig} from '@/stores/readerConfig'
import SettingsView from './SettingsView.vue'

let app:App|undefined, host:HTMLDivElement
const user={id:'font-edit-unit',username:'reader',role:'user',created_at:''} as Model<'User'>
let peer:ReturnType<typeof useReaderConfig>|undefined
beforeEach(async()=>{await db.preferences.clear();setSession({user,access_token:'fixture'})})
afterEach(()=>{peer?.$dispose();peer=undefined;app?.unmount();host?.remove();setSession(null);vi.restoreAllMocks()})
async function start(row?:CachedPreferences){
 let cloud:Model<'Settings'>={'reader.font_size':20,'reader.theme':'paper'}
 if(row)await db.preferences.put(row)
 vi.spyOn(api,'me').mockResolvedValue(user)
 vi.spyOn(api,'settings').mockImplementation(async()=>({...cloud}))
 const patch=vi.spyOn(api,'patchSettings').mockImplementation(async patch=>{
  for(const [k,v] of Object.entries(patch)){if(v===null)delete cloud[k];else cloud[k]=v}
  return {...cloud}
 })
 const pinia=createPinia(),store=useReaderConfig(pinia);await store.initialize(user.id)
 const select=vi.spyOn(store,'setFont')
 const router=createRouter({history:createMemoryHistory(),routes:[{path:'/',component:SettingsView},...['/settings/accounts','/settings/sessions','/admin','/settings/replace-rules','/other'].map(path=>({path,component:{render:()=>h('div')}}))]})
 await router.push('/')
 host=document.createElement('div');document.body.append(host)
 app=createApp({render:()=>h(RouterView)}).use(pinia).use(router);app.mount(host)
 await nextTick()
 const input=host.querySelector<HTMLInputElement>('input[aria-label="正文字号"]')!
 expect(input).toBeTruthy()
 const settle=async()=>{await nextTick();await vi.waitFor(()=>expect(store.saving).toBe(false));await nextTick()}
 const type=async(value:string)=>{input.focus();input.value=value;input.dispatchEvent(new Event('input',{bubbles:true}));await settle()}
 const finish=async()=>{input.dispatchEvent(new Event('change',{bubbles:true}));input.blur();await settle()}
 const edit=async(value:string)=>{await type(value);await finish()}
 const control=async(dir:'increase'|'decrease')=>{const b=host.querySelector('.el-input-number__'+dir)!;b.dispatchEvent(new MouseEvent('mousedown',{button:0,bubbles:true}));document.dispatchEvent(new MouseEvent('mouseup',{button:0,bubbles:true}));await settle()}
 return {store,select,patch,input,type,finish,edit,control,router,settle,cloud:()=>cloud}
}
it('B01/B02: one native input followed by the same change/blur model emission sends one intent, never two',async()=>{
 const x=await start()
 for(const n of [21,22,23]){await x.edit(String(n));expect(x.store.fontSize).toBe(n)}
 expect(x.select.mock.calls.map(c=>c[0])).toEqual([21,22,23])
 expect(x.patch.mock.calls.map(c=>c[0])).toEqual([{'reader.font_size':21},{'reader.font_size':22},{'reader.font_size':23}])
 expect(x.cloud()['reader.font_size']).toBe(23)
 expect((await db.preferences.get(user.id))?.values.fontSize).toBe(23)
})
it('B03/B04/B05: a later blur of the same native edit does not duplicate the model request',async()=>{
 const x=await start()
 await x.type('24')
 x.input.dispatchEvent(new KeyboardEvent('keydown',{key:'Enter',code:'Enter',bubbles:true}))
 await x.finish()
 x.input.dispatchEvent(new KeyboardEvent('keydown',{key:'Tab',code:'Tab',bubbles:true}))
 host.querySelector<HTMLHeadingElement>('h1')!.click()
 await x.settle()
 expect(x.select.mock.calls.map(c=>c[0])).toEqual([24])
 expect(x.patch).toHaveBeenCalledTimes(1)
})
it('B06/B07/B08: clear/reinput, rapid native edits, and separate +/- controls preserve newest real intents',async()=>{
 const x=await start();await x.type('');expect(x.select).not.toHaveBeenCalled()
 await x.type('25');await x.type('26');await x.finish()
 await x.control('increase');await x.control('decrease');await x.control('increase')
 expect(x.select.mock.calls.map(c=>c[0])).toEqual([25,26,27,26,27])
 expect(x.cloud()['reader.font_size']).toBe(27)
 expect((await db.preferences.get(user.id))?.values.fontSize).toBe(27)
})
it('B09: a fresh native edit selecting the same value is a distinct user intent, not a global no-op',async()=>{
 const x=await start();await x.edit('23')
 expect(x.select).toHaveBeenCalledTimes(1);expect(x.patch).toHaveBeenCalledTimes(1)
 await x.edit('23')
 expect(x.select.mock.calls.map(c=>c[0])).toEqual([23,23])
 expect(x.patch.mock.calls.map(c=>c[0])).toEqual([{'reader.font_size':23},{'reader.font_size':23}])
})
it('B10: selecting the same displayed unresolved value explicitly still submits and resolves the conflict',async()=>{
 const x=await start({owner:user.id,values:{fontSize:21,theme:'paper'},pending:{'reader.font_size':21},pendingWriters:{'reader.font_size':'unobserved'},unresolved:{'reader.font_size':'unobserved'}})
 expect(x.store.saveStatus).toContain('冲突');expect(x.patch).not.toHaveBeenCalled()
 await x.edit('21')
 expect(x.select.mock.calls.map(c=>c[0])).toEqual([21])
 expect(x.patch.mock.calls.map(c=>c[0])).toEqual([{'reader.font_size':21}])
 expect(x.store.saveStatus).toBe('阅读设置已同步')
 expect((await db.preferences.get(user.id))?.unresolved??{}).toEqual({})
})
it('B11: if a peer changes the actual model while a native edit remains open, later explicit confirmation survives',async()=>{
 const x=await start();await x.type('21')
 peer=useReaderConfig(createPinia());await peer.initialize(user.id)
 peer.setFont(26);await peer.sync()
 await vi.waitFor(()=>expect(x.store.fontSize).toBe(26))
 // The native control's unfinished draft is still 21, despite peer model 26.
 expect(x.input.value).toBe('21')
 await x.finish()
 expect(x.select.mock.calls.map(c=>c[0])).toEqual([21,21])
 expect(x.patch.mock.calls.map(c=>c[0])).toEqual([{'reader.font_size':21},{'reader.font_size':26},{'reader.font_size':21}])
 expect(x.store.fontSize).toBe(21)
})
it('B13/B14: one failed keyboard intent is preserved in IndexedDB; blur does not blindly retry and navigation preserves the draft',async()=>{
 const x=await start();x.patch.mockRejectedValue(new TypeError('offline'))
 await x.edit('29')
 expect(x.select.mock.calls.map(c=>c[0])).toEqual([29])
 expect(x.patch).toHaveBeenCalledTimes(1)
 expect((await db.preferences.get(user.id))?.pending).toMatchObject({'reader.font_size':29})
 await x.router.push('/other')
 expect((await db.preferences.get(user.id))?.pending).toMatchObject({'reader.font_size':29})
 expect(x.store.saveStatus).not.toBe('阅读设置已同步')
})
