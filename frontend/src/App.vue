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
async function logout() { await user.logout(); await ensureLoginRoute() }
</script>
<template>
  <header v-if="shell" class="site-header"><RouterLink class="brand" to="/bookshelf"><span class="brand-mark">阅</span> YLReader</RouterLink><nav aria-label="主导航"><RouterLink to="/bookshelf">书架</RouterLink><RouterLink to="/admin">书源</RouterLink><RouterLink to="/settings">设置</RouterLink></nav><div class="account"><span>{{ user.user?.display_name || user.user?.username }}</span><button class="text-button" @click="logout">退出</button></div></header>
  <RouterView v-if="renderView" />
</template>
