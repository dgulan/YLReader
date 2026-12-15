<script setup lang="ts">
import { computed, nextTick, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useUser } from '@/stores/user'
import { useReaderConfig } from '@/stores/readerConfig'
const route = useRoute(), router = useRouter(), user = useUser()
const readerConfig = useReaderConfig()
watch(() => user.user?.id, id => { if (id) void readerConfig.initialize(id) }, { immediate: true })
const isLoginRoute = computed(() => route.name === 'login' || route.path === '/login')
const shell = computed(() => user.signedIn && route.name !== 'reader' && !isLoginRoute.value)
const renderView = computed(() => user.signedIn || isLoginRoute.value)
async function ensureLoginRoute() {
  if (user.signedIn || isLoginRoute.value || !route.matched.length) return
  const failure = await router.replace('/login')
  if (failure && !user.signedIn && !isLoginRoute.value) {
    await nextTick()
    if (!user.signedIn && !isLoginRoute.value) await router.replace('/login')
  }
}
watch(() => [user.signedIn, route.fullPath] as const, ([signedIn]) => {
  if (!signedIn && !isLoginRoute.value) void ensureLoginRoute()
})
async function logout() { try { await user.logout() } catch { /* Login view surfaces unconfirmed receipt. */ } finally { await ensureLoginRoute() } }
</script>
<template>
  <header v-if="shell" class="site-header"><RouterLink class="brand" to="/bookshelf"><span class="brand-mark">阅</span> YLReader</RouterLink><nav aria-label="主导航"><RouterLink to="/bookshelf">书架</RouterLink><RouterLink to="/admin">书源</RouterLink><RouterLink to="/settings">设置</RouterLink></nav><div class="account"><span>{{ user.user?.display_name || user.user?.username }}</span><button class="text-button" aria-describedby="logout-retention" @click="logout">退出</button></div></header>
  <p v-if="shell" id="logout-retention" class="logout-retention">退出后，已保存的本机阅读数据及未同步更改会保留在此浏览器中。同一账号重新登录后可继续使用。共用设备请使用独立的浏览器配置文件。</p>
  <RouterView v-if="renderView" />
</template>

<style scoped>
.logout-retention {
  margin: 0;
  padding: 6px max(14px, calc((100vw - 1116px) / 2));
  background: #fcfbf8;
  color: #49594f;
  font-size: 12px;
  line-height: 1.5;
  text-align: right;
}
</style>
