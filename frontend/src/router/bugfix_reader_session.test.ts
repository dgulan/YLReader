import { afterEach, expect, it } from 'vitest'
import router from './index'
import { setSession } from '@/api/client'
afterEach(()=>setSession(null))
it('returns a signed-in login redirect to a product path only',async()=>{
  setSession({user:{id:'fixture-owner',username:'fixture',role:'user',created_at:''}})
  await router.replace({name:'login',query:{redirect:'/reader/book-1'}})
  expect(router.currentRoute.value.fullPath).toBe('/reader/book-1')
  for(const redirect of ['//outside.invalid','/\\outside.invalid','/login?redirect=/admin']){
    await router.replace({name:'login',query:{redirect}})
    expect(router.currentRoute.value.path).toBe('/bookshelf')
  }
})
