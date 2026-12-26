<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { getSession, getSessionGeneration, sessionEvents } from '@/api/client'
import { cachedBookCover, coverBase, invalidateBookCover, loadBookCover, prioritizeBookCover, retainBookCover } from './coverCache'

const props = defineProps<{ title: string; bookId?: string; revision?: number; shelfOwner?: string; url?: string | null; base?: string | null; local?: boolean }>()
const host = ref<HTMLElement>(), visible = ref(false), src = ref('')
const imageReady = ref(false)
watch(src, () => { imageReady.value = false }, { flush: 'sync' })
const owner = ref(getSession()?.user.id)
const generation=ref(getSessionGeneration())
let observer: IntersectionObserver | undefined, viewportObserver: IntersectionObserver | undefined
let foreground = false
let retainedKey = '', release: (() => void) | undefined
function unpin() { release?.(); release = undefined; retainedKey = '' }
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
      if (!foreground && host.value) {
        viewportObserver = new IntersectionObserver(views => {
          if (!views.some(view => view.isIntersecting)) return
          foreground = true
          const id = props.bookId, user = owner.value, raw = props.url || (props.local && id ? 'local:imported-cover' : '')
          if (id && user && raw && (props.shelfOwner === undefined || props.shelfOwner === user)) {
            prioritizeBookCover(user, id, raw, coverBase(raw, props.base), props.revision)
          }
          viewportObserver?.disconnect()
        })
        viewportObserver.observe(host.value)
      }
    }
  }, { rootMargin: '160px' })
  observer.observe(host.value)
})
onBeforeUnmount(() => {
  unpin()
  sessionEvents.removeEventListener('change', syncOwner)
  observer?.disconnect()
  viewportObserver?.disconnect()
})

function showDirect() {
  src.value = ''
  try {
    const raw = props.url ?? ''
    const base = props.base?.startsWith('http') ? props.base : undefined
    const url = new URL(raw.startsWith('//') && !base ? 'https:' + raw : raw, base)
    if (['http:', 'https:'].includes(url.protocol) && !url.username && !url.password) src.value = url.href
  } catch { /* Invalid external cover. */ }
}
function onImageLoad(event: Event) {
  if ((event.currentTarget as HTMLImageElement).getAttribute('src') === src.value) imageReady.value = true
}
function onImageError(event: Event) {
  if ((event.currentTarget as HTMLImageElement).getAttribute('src') !== src.value) return
  src.value = ''
}
watch(() => [visible.value, props.bookId, props.url, owner.value, props.base, props.shelfOwner, props.local, generation.value, props.revision] as const, async ([shown, id, raw, user, base, shelfOwner, local, startGeneration, revision], _, cleanup) => {
  const coverKey = raw || (local && id ? 'local:imported-cover' : '')
  const context = coverBase(coverKey, base)
  const identity = id && user && coverKey && (shelfOwner === undefined || shelfOwner === user)
    ? JSON.stringify([user, startGeneration, id, coverKey, context, revision]) : ''
  if (retainedKey !== identity) unpin()
  if (shelfOwner !== undefined && shelfOwner !== user) {
    src.value = ''
    return
  }
  if (id && user) {
    invalidateBookCover(user, id, coverKey || undefined, context, revision)
    const cached = coverKey ? cachedBookCover(user, id, coverKey, context, revision) : undefined
    // A remounted card can already have this decoded Blob when the observer
    // fires. Do not clear and reassign the same src in one Vue render batch:
    // the DOM image survives, but no new load event would restore imageReady.
    if ((cached || shown) && coverKey && !release) {
      retainedKey = identity
      release = retainBookCover(user, id, coverKey, context, revision)
    }
    if (cached) { src.value = cached; return }
  }
  src.value = ''
  if (!shown || !coverKey) return
  if (!id) { showDirect(); return }
  if (!user) return
  let current = true
  cleanup(() => { current = false })
  try {
    const url = await loadBookCover(user, id, coverKey, context, foreground, revision)
    if (!current || getSession()?.user.id !== user || getSessionGeneration()!==startGeneration) return
    src.value = url
  } catch {
    // On-shelf images use the authenticated route exclusively. An upstream
    // miss and a policy refusal intentionally do not expose different errors.
    // Unbound discovery cards still use the existing public-cover behavior.
  }
}, { immediate: true, flush: 'sync' })
</script>

<template>
  <span ref="host" class="book-cover" :class="{ local, 'has-image': imageReady }">
    <img v-if="src" class="book-cover-img" :src="src" :alt="title" referrerpolicy="no-referrer" decoding="async" :class="{ pending: !imageReady }" @load="onImageLoad" @error="onImageError" :key="src" />
    <template v-if="!imageReady"><span>{{ shortTitle }}</span><small v-if="bookId">{{ label }}</small></template>
  </span>
</template>

<style scoped>
.book-cover-img.pending { opacity: 0; }
</style>
