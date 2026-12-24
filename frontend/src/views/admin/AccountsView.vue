<script setup lang="ts">
import { computed, onMounted, ref, watch, inject } from 'vue'
import { routerKey } from 'vue-router'
import { ApiError, changePasswordSession, getSessionGeneration, jsonBody, renameSession, request } from '@/api/client'
import { useUser } from '@/stores/user'
import { passwordChecks, passwordRules, validManagedPassword as valid } from './managedPassword'
const router = inject(routerKey, null)
function goSettings(event: MouseEvent) {
  if (!router || event.defaultPrevented || event.button !== 0 || event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return
  event.preventDefault()
  void router.push('/settings')
}
type Account={id:string;username:string;disabled:boolean}
const user=useUser()
const admin=computed(()=>user.user?.role==='admin')
const current=ref(''), next=ref(''), confirm=ref(''), name=ref(''), temporary=ref('')
const renameCurrent=ref(''), renameName=ref('')
const usernamePattern=/^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$/
const users=ref<Account[]>([]), cursor=ref(''), busy=ref(false), message=ref('')
const nextChecks=computed(()=>passwordChecks(next.value))
const initialChecks=computed(()=>passwordChecks(temporary.value))
const show=ref(false), showInitial=ref(false), initialConfirm=ref('')
const createNotice=ref(''), listNotice=ref(''), recent=ref<Account>()
const passwordMismatch=computed(()=>initialConfirm.value!==temporary.value)
const validName=computed(()=>usernamePattern.test(name.value))
const canCreate=computed(()=>!busy.value&&validName.value&&valid(temporary.value)&&!passwordMismatch.value)
const recentOutsidePage=computed(()=>recent.value&&!users.value.some(row=>row.id===recent.value?.id)?recent.value:undefined)
watch(()=>user.user?.id,()=>{users.value=[];cursor.value='';current.value='';next.value='';confirm.value='';temporary.value='';name.value='';renameCurrent.value='';renameName.value='';show.value=false;showInitial.value=false;initialConfirm.value='';createNotice.value='';listNotice.value='';recent.value=undefined;message.value=''})
async function change() {
 if(busy.value)return
 if(!valid(next.value)||next.value!==confirm.value||!current.value){message.value='请填写当前密码，并确认新密码满足下方规则且两次一致。';return}
 busy.value=true;message.value=''
 try {
  await changePasswordSession(current.value,next.value)
  window.location.replace('/login?passwordChanged=1')
 }catch(e){
   message.value=e instanceof ApiError && e.code==='invalid_current_password'?'当前密码不正确。':
     e instanceof ApiError && e.code==='password_change_unconfirmed'?'结果未确认。请重新打开登录页验证密码，不要重复提交。':
     e instanceof ApiError && e.status===429?'操作过于频繁，请稍后再试。':'改密未完成，请检查登录状态及输入。'
 }finally{current.value='';next.value='';confirm.value='';busy.value=false}
}
async function rename() {
 if(busy.value)return
 if(!usernamePattern.test(renameName.value)||!renameCurrent.value){message.value='请填写有效的新用户名及当前密码。';return}
 if(renameName.value.toLowerCase()===user.user?.username.toLowerCase()){message.value='请输入不同的用户名，不能只调整大小写。';return}
 busy.value=true;message.value=''
 try {
  await renameSession(renameCurrent.value,renameName.value)
  window.location.replace('/login?usernameChanged=1')
 }catch(e){
  const code=e instanceof ApiError?e.code:''
  message.value=code==='invalid_current_password'?'当前密码不正确。':
    code==='account_conflict'?'该用户名已被使用，请换一个。':
    code==='account_rename_unavailable'?'当前实例尚未启用改名，请联系部署管理员。':
    code==='username_change_unconfirmed'?'结果未确认。请用新用户名尝试登录，不要重复提交。':
    e instanceof ApiError&&e.status===429?'操作过于频繁，请稍后再试。':'改名未完成，请检查登录状态及输入。'
 }finally{renameCurrent.value='';busy.value=false}
}
async function readPage(after='', generation=getSessionGeneration()) {
 const rows=await request<Account[]>('/auth/users'+(after?'?after='+encodeURIComponent(after):''))
 if(generation!==getSessionGeneration()||!admin.value)return
 users.value=rows;cursor.value=rows.length===50?rows[rows.length-1]?.id??'':''
}
async function load(after = '') {
 if(busy.value||!admin.value)return
 const generation=getSessionGeneration()
 busy.value=true;listNotice.value=''
 try{await readPage(after,generation)}
 catch{if(generation===getSessionGeneration())listNotice.value='无法读取普通用户列表，请刷新重试。'}
 finally{busy.value=false}
}
async function create(){
 if(busy.value||!admin.value)return
 if(!usernamePattern.test(name.value)){createNotice.value='请填写符合格式的用户名。';return}
 if(!valid(temporary.value)){createNotice.value='密码不符合要求，请检查下方规则。';return}
 if(passwordMismatch.value){createNotice.value='两次输入的密码不一致。';return}
 const generation=getSessionGeneration()
 const active=()=>generation===getSessionGeneration()&&admin.value
 busy.value=true;createNotice.value='';listNotice.value=''
 try{
  const created=await request<Account>('/auth/users',{method:'POST',...jsonBody({username:name.value,password:temporary.value})})
  if(!active())return
  recent.value=created
  name.value='';createNotice.value='普通账号已创建：'+created.username
  try{await readPage('',generation)}
  catch{if(active())listNotice.value='账号已创建，但列表未能刷新。请刷新列表，无需重新创建。'}
 }catch(e){
  if(!active())return
  createNotice.value=e instanceof ApiError&&e.code==='account_conflict'?'该用户名已被使用，请换一个。':
   e instanceof ApiError&&e.status===403?'权限不足，或当前 HTTPS 入口未通过安全校验。请确认管理员身份与访问地址。':
   e instanceof ApiError&&e.status===401?'登录已失效，请重新登录后再试。':
   e instanceof ApiError&&e.status===400?'用户名或密码不符合要求，请检查输入。':
   e instanceof ApiError&&e.status===429?'操作过于频繁，请稍后再试。':
   e instanceof ApiError&&e.code==='service_unavailable'?'账号服务暂不可用，创建结果未确认。请先刷新列表。':
   '创建结果未确认，请先刷新列表，不要重复提交。'
 }finally{temporary.value='';initialConfirm.value='';showInitial.value=false;busy.value=false}
}
async function toggle(row:Account){
 if(busy.value||!admin.value)return
 busy.value=true
 try{
  await request('/auth/users/'+encodeURIComponent(row.id),{method:'PATCH',...jsonBody({disabled:!row.disabled})})
  row.disabled=!row.disabled;message.value=row.disabled?'已停用并撤销旧会话。':'已恢复，用户需重新登录。'
 }catch{message.value='操作未确认，请先刷新列表。'}finally{busy.value=false}
}
onMounted(()=>{if(admin.value)void load()})
</script>
<template>
 <main class="page-width settings-density accounts-page">
  <a href="/settings" class="muted back-link" @click="goSettings">← 阅读设置</a>
    <h1>账号与安全</h1>
  <p v-if="user.user">当前用户名：<strong>{{user.user.username}}</strong> · {{admin ? '管理员' : '普通用户'}}</p>
  <p role="status" v-if="message">{{message}}</p>
  <form class="surface account-form" @submit.prevent="change">
   <h2>修改自己的密码</h2>
   <label>当前密码 <input v-model="current" type="password" autocomplete="current-password"></label>
   <label>新密码 <input v-model="next" :type="show ? 'text' : 'password'" autocomplete="new-password" aria-describedby="new-password-rules" required></label>
   <ul id="new-password-rules" class="password-rules"><li v-for="[key,label] in passwordRules" :key="key">{{ nextChecks[key] && next ? '满足' : '要求' }}：{{label}}</li></ul>
   <label>再次输入 <input v-model="confirm" :type="show ? 'text' : 'password'" autocomplete="new-password" required></label>
   <p v-if="confirm && confirm !== next" role="status">两次输入的新密码不一致。</p>
   <label class="show-password"><input v-model="show" type="checkbox"> 显示新密码</label>
   <button :disabled="busy">{{busy?'处理中…':'保存并退出所有设备'}}</button>
  </form>
  <form id="change-username" class="surface account-form" @submit.prevent="rename">
   <h2>修改用户名</h2>
   <p>原密码不变，所有设备都需要用新用户名重新登录。</p>
   <label>新用户名 <input v-model="renameName" autocomplete="off" autocapitalize="none" spellcheck="false" maxlength="64" aria-describedby="username-rules" required></label>
   <p id="username-rules">1–64 个字符，以英文字母或数字开头，其余可用字母、数字、点、下划线和连字符。不区分大小写。</p>
   <label>改名用当前密码 <input v-model="renameCurrent" type="password" autocomplete="current-password" required></label>
   <button type="submit" :disabled="busy">保存用户名并退出所有设备</button>
  </form>
  <section v-if="admin" id="ordinary-accounts" class="surface">
   <h2>普通用户管理</h2>
   <p>普通用户只能看到自己的书架、书源和阅读记录。停用会撤销该账号的会话，不会删除其数据。</p>
   <form class="account-form" @submit.prevent="create">
    <label>普通用户用户名 <input v-model="name" autocomplete="off" autocapitalize="none" spellcheck="false" maxlength="64" aria-describedby="username-rules" required></label>
    <p v-if="name && !validName" role="status">用户名格式不符合上方规则。</p>
    <label>密码 <input v-model="temporary" :type="showInitial ? 'text' : 'password'" autocomplete="new-password" aria-describedby="initial-password-rules" required></label>
    <ul id="initial-password-rules" class="password-rules"><li v-for="[key,label] in passwordRules" :key="key">{{ initialChecks[key] && temporary ? '满足' : '要求' }}：{{label}}</li></ul>
    <label>确认密码 <input id="confirm-ordinary-password" v-model="initialConfirm" :type="showInitial ? 'text' : 'password'" autocomplete="new-password" aria-describedby="ordinary-password-match" :aria-invalid="Boolean(initialConfirm && passwordMismatch)" required></label>
    <p v-if="initialConfirm && passwordMismatch" id="ordinary-password-match" role="status">两次输入的密码不一致。</p>
    <label class="show-password"><input id="show-ordinary-password" v-model="showInitial" type="checkbox"> 显示密码</label>
    <button type="submit" :disabled="!canCreate">创建普通账号</button>
    <p v-if="createNotice" role="status">{{createNotice}}</p>
   </form>
   <p v-if="listNotice" role="status">{{listNotice}}</p>
   <p v-if="recentOutsidePage">刚创建的账号：<strong>{{recentOutsidePage.username}}</strong>（不在当前页）</p>
   <p v-if="!users.length && !busy && !listNotice">本页没有普通用户。</p>
   <ul v-else class="account-list">
    <li v-for="row in users" :key="row.id"><div><strong>{{row.username}}</strong><span class="account-meta">普通用户 · {{row.disabled?'已停用':'可用'}}</span></div><button type="button" :aria-label="(row.disabled?'恢复 ':'停用 ')+row.username" :disabled="busy" @click="toggle(row)">{{row.disabled?'恢复':'停用'}}</button></li>
   </ul>
   <div class="button-row"><button type="button" :disabled="busy" @click="load()">从第一页刷新</button>
   <button v-if="cursor" type="button" :disabled="busy" @click="load(cursor)">下一页</button></div>
  </section>
 </main>
</template>

<style scoped>
.accounts-page { grid-template-columns: minmax(0, 1fr); }
.account-form { display: grid; gap: 8px; max-width: 36rem; }
.account-form label:not(.show-password) { display: grid; gap: 4px; }

.account-form input:not([type=checkbox]) { min-width: 0; width: 100%; }
.accounts-page button { white-space: normal; min-height: var(--settings-control); max-width: 100%; padding: 6px 12px; border: 1px solid #d6dcd3; border-radius: 6px; background: #edf1ec; color: #24382f; cursor: pointer; }
.account-form input:not([type=checkbox]) { min-height: var(--settings-control); border: 1px solid #d6dcd3; border-radius: 6px; padding: 6px 10px; background: #fff; color: #24382f; }
.account-form > button { background: #315d4d; border-color: #315d4d; color: white; }
.account-list button { color: #a44233; }
.accounts-page button:disabled { opacity: .45; cursor: default; }
.accounts-page :is(button,input,a):focus-visible { outline: 2px solid #315d4d; outline-offset: 2px; }
.show-password { min-height: var(--settings-control); display: flex; gap: 8px; align-items: center; cursor: pointer; }
.account-list { padding: 0; display: grid; gap: 8px; list-style: none; }
.account-list li { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; overflow-wrap: anywhere; gap: 8px; padding: 8px; border-block-end: 1px solid #8883; }
.account-meta { display: block; font-size: .9rem; }
#change-username, #ordinary-accounts { scroll-margin-top: 7rem; }
.password-rules { margin: 0; padding-inline-start: 1.25rem; font-size: .875rem; display: grid; gap: 2px; }
.account-form p { margin: 0; }
@media (min-width: 800px) {
  .accounts-page { grid-template-columns: repeat(2, minmax(0, 1fr)); align-items: start; }
  .accounts-page > :is(a,h1,p,section) { grid-column: 1 / -1; }
  .accounts-page > form { max-width: none; }
}
</style>
