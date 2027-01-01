<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useUser } from '@/stores/user'
import { useReaderConfig } from '@/stores/readerConfig'
import { restoreSession, sessionEvents, sessionRecoverySnapshot } from '@/api/client'
import { resolveThemeColor, syncDocumentThemeColor } from '@/utils/themeColor'
const route = useRoute(), router = useRouter(), user = useUser()
const readerConfig = useReaderConfig()
watch(() => user.user?.id, id => { if (id) void readerConfig.initialize(id) }, { immediate: true })
const isLoginRoute = computed(() => route.name === 'login' || route.path === '/login')
const shell = computed(() => user.signedIn && route.name !== 'reader' && !isLoginRoute.value)
// Retain the reading URL during unknown recovery, but never mount the old
// account's reading route under a directly replaced, confirmed account.
const readerOwner = ref<string | null>(null)
const readerOwnerChanged = computed(() => route.name === 'reader' && user.signedIn &&
  readerOwner.value !== null && readerOwner.value !== user.user?.id)
const renderView = computed(() => (user.signedIn && !readerOwnerChanged.value) || isLoginRoute.value)
const readerSurface = computed(() => route.name === 'reader' && renderView.value)
watch([readerSurface, () => readerConfig.theme], ([active, theme]) => {
  const color = resolveThemeColor(active ? 'reader' : undefined, theme)
  syncDocumentThemeColor(color, undefined, { surface: active, dark: active && theme === 'night' })
}, { immediate: true })
onBeforeUnmount(() => syncDocumentThemeColor(resolveThemeColor(undefined, ''), undefined, { surface: false }))
watch([() => route.name, () => user.state, () => user.user?.id], ([name, state, id]) => {
  if (name !== 'reader') { readerOwner.value = null; return }
  if (state !== 'signed-in' || !id) return
  if (readerOwnerChanged.value) { void router.replace('/bookshelf'); return }
  readerOwner.value = id
}, { immediate: true })
const retentionVisible = ref(false)
const logoutButton = ref<HTMLButtonElement | null>(null)
const retentionKey = 'ylreader:logout-notice-seen'
let seenOwner: string | null = null
let retentionTimer: ReturnType<typeof setTimeout> | undefined
try { seenOwner = sessionStorage.getItem(retentionKey) } catch { /* Component memory fallback. */ }
function dismissRetention() {
  if (retentionTimer !== undefined) clearTimeout(retentionTimer)
  retentionTimer = undefined
  retentionVisible.value = false
}
function clearRetentionMarker() {
  seenOwner = null
  try { sessionStorage.removeItem(retentionKey) } catch { /* Component memory fallback. */ }
}
function closeRetention() {
  dismissRetention()
  logoutButton.value?.focus()
}
watch([() => user.state, () => user.user?.id, shell], ([state, owner, active]) => {
  // Unknown is session recovery (including refresh), not a confirmed logout.
  if (state === 'signed-out' || state === 'logout-unconfirmed' ||
      (state === 'signed-in' && owner && seenOwner !== null && seenOwner !== owner)) {
    clearRetentionMarker()
    dismissRetention()
  }
  if (state !== 'signed-in' || !owner || !active) {
    dismissRetention()
    return
  }
  if (seenOwner === owner) return
  dismissRetention()
  seenOwner = owner
  try { sessionStorage.setItem(retentionKey, owner) } catch { /* Keep the in-memory owner. */ }
  retentionVisible.value = true
  retentionTimer = setTimeout(dismissRetention, 5000)
}, { immediate: true, flush: 'sync' })
onBeforeUnmount(dismissRetention)
const loginRequired = () => user.state === 'signed-out' || user.state === 'logout-unconfirmed'
async function ensureLoginRoute() {
  if (!loginRequired() || isLoginRoute.value || !route.matched.length) return
  const target = { name: 'login', query: { redirect: route.fullPath } }
  const failure = await router.replace(target)
  if (failure && loginRequired() && !isLoginRoute.value) {
    await nextTick()
    if (loginRequired() && !isLoginRoute.value) await router.replace({ name: 'login', query: { redirect: route.fullPath } })
  }
}
watch(() => [user.state, route.fullPath] as const, () => {
  if (loginRequired() && !isLoginRoute.value) void ensureLoginRoute()
}, { immediate: true })
const recovery = ref(sessionRecoverySnapshot())
function syncRecovery() { recovery.value = sessionRecoverySnapshot() }
sessionEvents.addEventListener('recovery', syncRecovery)
onBeforeUnmount(() => sessionEvents.removeEventListener('recovery', syncRecovery))
function retryConfirmation() { void restoreSession().catch(() => {}) }
async function logout() { try { await user.logout() } catch { /* Login view surfaces unconfirmed receipt. */ } finally { await ensureLoginRoute() } }
</script>
<template>
  <header v-if="shell" class="site-header"><RouterLink class="brand" to="/bookshelf"><span class="brand-mark">阅</span> YLReader</RouterLink><nav aria-label="主导航"><RouterLink to="/bookshelf">书架</RouterLink><RouterLink to="/admin">书源</RouterLink><RouterLink to="/settings">设置</RouterLink></nav><div class="account"><span>{{ user.user?.display_name || user.user?.username }}</span><button ref="logoutButton" class="text-button" aria-describedby="logout-retention" @click="logout">退出</button></div></header>
  <div v-if="shell" :class="{ 'logout-retention': retentionVisible }">
    <p id="logout-retention" :class="{ 'sr-only': !retentionVisible }">退出后，已保存的本机阅读数据及未同步更改会保留在此浏览器中。同一账号重新登录后可继续使用。共用设备请使用独立的浏览器配置文件。</p>
    <button v-if="retentionVisible" type="button" class="retention-close text-button" aria-label="关闭本地数据提示" @click="closeRetention">×</button>
  </div>
  <RouterView v-if="renderView" :key="route.name === 'reader' ? 'reader:' + user.generation : undefined" />
  <main v-else-if="user.state === 'unknown'" class="session-recovery" role="status">
    <p>{{ recovery.error ? '登录状态确认失败' : '正在确认登录状态…' }}</p>
    <p v-if="recovery.error" class="session-recovery-error" role="alert">{{ recovery.error }}</p>
    <button type="button" :disabled="recovery.checking" @click="retryConfirmation">{{ recovery.checking ? '确认中…' : '重试确认' }}</button>
  </main>
</template>

<style scoped>
.session-recovery { padding: 24px; text-align: center; }
.session-recovery-error { margin: 8px auto 14px; max-width: 360px; color: #9c3d2d; font-size: 14px; line-height: 1.5; }
.logout-retention {
  display: flex;
  align-items: center;
  gap: 8px;
  margin: 0;
  padding: 6px max(14px, calc((100vw - 1116px) / 2));
  background: #fcfbf8;
  color: #49594f;
  font-size: 12px;
  line-height: 1.5;
  text-align: right;
}
.logout-retention p { margin: 0; flex: 1; min-width: 0; }
.retention-close { flex: 0 0 44px; min-height: 32px; font-size: 20px; line-height: 1; }
.sr-only {
  position: absolute;
  width: 1px;
  height: 1px;
  padding: 0;
  margin: -1px;
  overflow: hidden;
  clip: rect(0, 0, 0, 0);
  clip-path: inset(50%);
  white-space: nowrap;
  border: 0;
}
@media (max-width: 650px) {
  .logout-retention { text-align: left; }
  .retention-close { min-height: 44px; }
}
</style>
