<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { getSession, getSessionGeneration, sessionEvents } from '@/api/client'
import { cachedBookCover, coverBase, invalidateBookCover, loadBookCover } from './coverCache'

const props = defineProps<{ title: string; bookId?: string; shelfOwner?: string; url?: string | null; base?: string | null; local?: boolean }>()
const host = ref<HTMLElement>(), visible = ref(false), src = ref('')
const proxy = ref(false)
const owner = ref(getSession()?.user.id)
const generation=ref(getSessionGeneration())
let observer: IntersectionObserver | undefined
let foreground = false
const label = computed(() => props.local ? '私人藏书' : '在线阅读')
const shortTitle = computed(() => Array.from(props.title).slice(0, 6).join(''))

function syncOwner() { owner.value = getSession()?.user.id; generation.value=getSessionGeneration() }
onMounted(() => {
  sessionEvents.addEventListener('change', syncOwner)
  syncOwner()
  if (!host.value || typeof IntersectionObserver === 'undefined') { visible.value = true; return }
  observer = new IntersectionObserver(entries => {
    const observed = entries.find(entry => entry.isIntersecting)
    if (observed) {
      const rect = observed.boundingClientRect
      foreground = Boolean(rect && rect.top < window.innerHeight && rect.bottom > 0 && rect.left < window.innerWidth && rect.right > 0)
      visible.value = true
      observer?.disconnect()
    }
  }, { rootMargin: '160px' })
  observer.observe(host.value)
})
onBeforeUnmount(() => {
  sessionEvents.removeEventListener('change', syncOwner)
  observer?.disconnect()
})

function showDirect() {
  proxy.value = false
  src.value = ''
  try {
    const raw = props.url ?? ''
    const base = props.base?.startsWith('http') ? props.base : undefined
    const url = new URL(raw.startsWith('//') && !base ? 'https:' + raw : raw, base)
    if (['http:', 'https:'].includes(url.protocol) && !url.username && !url.password) src.value = url.href
  } catch { /* Invalid external cover. */ }
}
function onImageError(event: Event) {
  if ((event.currentTarget as HTMLImageElement).getAttribute('src') !== src.value) return
  if (proxy.value) showDirect()
  else src.value = ''
}
watch(() => [visible.value, props.bookId, props.url, owner.value, props.base, props.shelfOwner, props.local, generation.value] as const, async ([shown, id, raw, user, base, shelfOwner, local, startGeneration], _, cleanup) => {
  const coverKey = raw || (local && id ? 'local:imported-cover' : '')
  const context = coverBase(coverKey, base)
  src.value = ''
  proxy.value = false
  if (shelfOwner !== undefined && shelfOwner !== user) return
  if (id && user) {
    invalidateBookCover(user, id, coverKey || undefined, context)
    const cached = coverKey ? cachedBookCover(user, id, coverKey, context) : undefined
    if (cached) { proxy.value = true; src.value = cached; return }
  }
  if (!shown || !coverKey) return
  if (!id) { showDirect(); return }
  if (!user) return
  let current = true
  cleanup(() => { current = false })
  try {
    const url = await loadBookCover(user, id, coverKey, context, foreground)
    if (!current || getSession()?.user.id !== user || getSessionGeneration()!==startGeneration) return
    proxy.value = true
    src.value = url
  } catch { if (current && getSession()?.user.id === user && getSessionGeneration()===startGeneration) showDirect() }
}, { immediate: true, flush: 'sync' })
</script>

<template>
  <span ref="host" class="book-cover" :class="{ local, 'has-image': Boolean(src) }">
    <img v-if="src" class="book-cover-img" :src="src" :alt="title" referrerpolicy="no-referrer" @error="onImageError" :key="src" />
    <template v-else><span>{{ shortTitle }}</span><small v-if="bookId">{{ label }}</small></template>
  </span>
</template>
