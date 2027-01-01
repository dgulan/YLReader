<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { getSession, getSessionGeneration, sessionEvents } from '@/api/client'
import {
  cachedBookCover,
  cachedSearchCover,
  coverBase,
  invalidateBookCover,
  loadBookCover,
  loadSearchCover,
  prioritizeBookCover,
  prioritizeSearchCover,
  retainBookCover,
  retainSearchCover,
} from './coverCache'

const props = defineProps<{ title: string; bookId?: string; sourceId?: string | null; revision?: number; shelfOwner?: string; searchGeneration?: number; url?: string | null; base?: string | null; local?: boolean }>()
const emit = defineEmits<{ failed: [] }>()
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
  const isSearchCover = !props.bookId && Boolean(props.sourceId)
  observer = new IntersectionObserver(entries => {
    const observed = entries.find(entry => entry.isIntersecting)
    if (observed) {
      const rect = observed.boundingClientRect
      foreground = Boolean(rect && rect.top < window.innerHeight && rect.bottom > 0 && rect.left < window.innerWidth && rect.right > 0)
      visible.value = true
      if (!isSearchCover) observer?.disconnect()
      if (!foreground && host.value && !viewportObserver) {
        viewportObserver = new IntersectionObserver(views => {
          if (!views.some(view => view.isIntersecting)) return
          foreground = true
          const id = props.bookId, source = props.sourceId, user = owner.value, raw = props.url || (props.local && id ? 'local:imported-cover' : '')
          if (id && user && raw && (props.shelfOwner === undefined || props.shelfOwner === user)) {
            prioritizeBookCover(user, id, raw, coverBase(raw, props.base), props.revision)
          } else if (!id && source && user && props.url &&
            (props.shelfOwner === undefined || props.shelfOwner === user) &&
            (props.searchGeneration === undefined || props.searchGeneration === generation.value)) {
            prioritizeSearchCover(user, source, props.url, props.base ?? '')
          }
          viewportObserver?.disconnect()
          viewportObserver = undefined
        })
        viewportObserver.observe(host.value)
      }
    } else if (isSearchCover && visible.value) {
      // Unpin search covers outside the overscan window so LRU eviction and
      // queued-request cancellation remain effective on long result lists.
      foreground = false
      visible.value = false
      viewportObserver?.disconnect()
      viewportObserver = undefined
      unpin()
      src.value = ''
    }
  }, { rootMargin: isSearchCover ? '400px' : '160px' })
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
  if (!props.bookId && props.sourceId) emit('failed')
}
watch(() => [visible.value, props.bookId, props.sourceId, props.url, owner.value, props.base, props.shelfOwner, props.searchGeneration, props.local, generation.value, props.revision] as const, async ([shown, id, sourceId, raw, user, base, shelfOwner, searchGen, local, startGeneration, revision], _, cleanup) => {
  const coverKey = raw || (local && id ? 'local:imported-cover' : '')
  const context = coverBase(coverKey, base)
  const searchBase = base ?? ''
  const effectiveRevision = coverKey === 'local:imported-cover' ? revision : undefined
  const ownerMatches = shelfOwner === undefined || shelfOwner === user
  const searchGenMatches = !(!id && sourceId) || searchGen === undefined || searchGen === startGeneration
  const identity = id && user && coverKey && ownerMatches
    ? JSON.stringify([user, startGeneration, id, coverKey, context, effectiveRevision])
    : !id && sourceId && user && raw && ownerMatches && searchGenMatches && shown
      ? JSON.stringify(['search', user, startGeneration, sourceId, raw, searchBase])
      : ''
  if (retainedKey !== identity) unpin()
  if (!ownerMatches || !searchGenMatches) {
    src.value = ''
    return
  }
  if (id && user) {
    invalidateBookCover(user, id, coverKey || undefined, context, effectiveRevision)
    const cached = coverKey ? cachedBookCover(user, id, coverKey, context, effectiveRevision) : undefined
    // A remounted card can already have this decoded Blob when the observer
    // fires. Do not clear and reassign the same src in one Vue render batch:
    // the DOM image survives, but no new load event would restore imageReady.
    if ((cached || shown) && coverKey && !release) {
      retainedKey = identity
      release = retainBookCover(user, id, coverKey, context, effectiveRevision)
    }
    if (cached) { src.value = cached; return }
  } else if (!id && sourceId && user && raw && shown) {
    const cached = cachedSearchCover(user, sourceId, raw, searchBase)
    if (!release) {
      retainedKey = identity
      release = retainSearchCover(user, sourceId, raw, searchBase)
    }
    if (cached) { src.value = cached; return }
  }
  src.value = ''
  if (!shown || !coverKey) return
  if (!id && !sourceId) { showDirect(); return }
  if (!user) return
  let current = true
  cleanup(() => { current = false })
  try {
    const url = id
      ? await loadBookCover(user, id, coverKey, context, foreground, effectiveRevision)
      : await loadSearchCover(user, sourceId!, raw!, searchBase, foreground)
    if (!current || getSession()?.user.id !== user || getSessionGeneration()!==startGeneration) return
    src.value = url
  } catch {
    // Proxied covers fail closed to the generated cover placeholder without
    // leaking upstream errors or falling back to blocked mixed-content fetches.
    if (current && !id && sourceId && getSession()?.user.id === user && getSessionGeneration() === startGeneration) {
      emit('failed')
    }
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
@media (prefers-reduced-motion: no-preference) {
  .book-cover-img { transition: opacity var(--dur-ui, 160ms) var(--ease-out-ui, cubic-bezier(0.23, 1, 0.32, 1)); }
}
</style>
