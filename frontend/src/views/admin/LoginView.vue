<script setup lang="ts">
import 'element-plus/dist/index.css'
import { onBeforeUnmount, ref } from 'vue'
import { useRouter, useRoute } from 'vue-router'
import { ElForm, ElFormItem, ElInput, ElButton, ElAlert } from 'element-plus'
import { useUser } from '@/stores/user'
import { loginMessage } from '@/api/platformDiagnostics'
import { errorText } from '@/api/client'
import { safeLoginRedirect } from '@/router'
const user = useUser(), router = useRouter(), route = useRoute()
const username = ref(''), password = ref(''), busy = ref(false), remember = ref(false), error = ref('')
let submission = 0
let pending: { username: string; password: string } | undefined
onBeforeUnmount(() => { submission++; pending = undefined })
async function retryLogout() {
  try { await user.logout(); error.value='' }
  catch (e) { error.value=errorText(e) }
}
async function submit() {
  const submittedUsername = username.value.trim()
  const submittedPassword = password.value
  if (!submittedUsername || !submittedPassword) { error.value = '请输入用户名和密码'; return }
  if (pending?.username === submittedUsername && pending.password === submittedPassword) return
  const attempt = ++submission
  pending = { username: submittedUsername, password: submittedPassword }
  busy.value = true; error.value = ''
  try {
    const established = await user.login(submittedUsername, submittedPassword, remember.value)
    if (!established || attempt !== submission) return
    await router.replace(safeLoginRedirect(route.query.redirect))
  } catch (e) {
    if (attempt === submission) error.value = loginMessage(e, window.isSecureContext)
  } finally {
    if (attempt === submission) { pending = undefined; busy.value = false }
  }
}
</script>
<template>
  <main class="login-layout">
    <section class="login-intro"><span class="eyebrow">YLReader · 私人书房</span><h1>把时间，<br>留给好故事。</h1><p>你的书架、你的书源，<br>还有随时可以继续的一页。</p></section>
    <section class="login-panel"><span class="eyebrow">欢迎回来</span><h2>走进你的书房</h2><p class="muted">使用自托管实例的账户登录</p>
      <p v-if="route.query.passwordChanged === '1'" role="status">密码已更新，请使用新密码重新登录。</p>
      <p v-if="route.query.usernameChanged === '1'" role="status">用户名已更新，请使用新用户名和原密码登录。</p>
      <p v-if="route.query.credentialsChanged === '1'" role="status">用户名和密码已更新，请使用新用户名和新密码重新登录。</p>
      <ElAlert v-if="error" :title="error" type="error" :closable="false" show-icon />
      <p v-if="user.state==='logout-unconfirmed'" role="alert">退出结果尚未确认。<button type="button" @click="retryLogout">重试退出</button></p>
      <ElForm label-position="top" @submit.prevent="submit">
        <ElFormItem label="用户名"><ElInput v-model="username" aria-label="用户名" autocomplete="username" /></ElFormItem>
        <ElFormItem label="密码"><ElInput v-model="password" aria-label="密码" type="password" show-password autocomplete="current-password" /></ElFormItem>
        <label class="remember-login"><input v-model="remember" type="checkbox" />保持登录状态</label>
        <ElButton type="primary" native-type="submit" :loading="busy" class="login-submit">登录书房</ElButton>
      </ElForm>
    </section>
  </main>
</template>
<style scoped>
.login-panel :deep(.el-input) { min-width: 0; }
.login-panel :deep(.el-input__wrapper) {
  --el-input-focus-border-color: #39725e;
  min-height: 44px;
  padding-inline: 14px;
  border-radius: var(--radius-control);
}
.login-panel :deep(.el-input__wrapper.is-focus) { box-shadow: 0 0 0 2px var(--el-input-focus-border-color) inset; }
.login-panel :deep(.el-input__inner) { font-size: 16px; }
.remember-login {
  display: flex;
  align-items: center;
  gap: 10px;
  width: fit-content;
  min-height: 44px;
  font-size: 14px;
  cursor: pointer;
}
.remember-login input {
  width: 18px;
  height: 18px;
  margin: 0;
  accent-color: var(--accent);
  cursor: inherit;
}
.remember-login input:focus-visible { outline: 2px solid var(--accent); outline-offset: 3px; }
.login-panel :deep(.login-submit) { min-height: 44px; border-radius: var(--radius-control); }
.login-panel :deep(.login-submit:focus-visible) { outline: 2px solid #39725e; outline-offset: 3px; }
.login-panel :deep(.el-alert--error) {
  --el-color-error: #a33434;
  margin-block: 12px 16px;
}
</style>
