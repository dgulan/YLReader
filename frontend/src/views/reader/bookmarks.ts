import { onScopeDispose, ref, watch, type Ref } from 'vue'
import { api } from '@/api/reader'
import { ApiError, errorText, getSession, sessionEvents, type Model } from '@/api/client'
const bookmarkError = (error: unknown) => error instanceof TypeError ? '当前无法连接，书签未同步，请联网后重试' : errorText(error)

export function bookmarkExcerpt(text: string, offset: number) {
  return Array.from(text).slice(Math.max(0, offset), Math.max(0, offset) + 120).join('')
}

export function useBookmarks(bookId: Ref<string>) {
  const items = ref<Model<'Bookmark'>[]>([]), busy = ref(false), error = ref(''), message = ref('')
  let generation = 0
  let owner = getSession()?.user.id
  let disposed = false
  const current = (token: number) => !disposed && token === generation && Boolean(owner) && getSession()?.user.id === owner
  function reset() { generation++; items.value = []; busy.value = false; error.value = ''; message.value = '' }
  function sessionChanged() {
    const id = getSession()?.user.id
    if (id === owner) return
    owner = id
    reset()
  }
  watch(bookId, reset, { flush: 'sync' })
  sessionEvents.addEventListener('change', sessionChanged)
  onScopeDispose(() => { disposed = true; sessionEvents.removeEventListener('change', sessionChanged); reset() })
  function accessLost(e: unknown) { return e instanceof ApiError && (e.status === 401 || e.status === 403) }
  async function load() {
    if (busy.value || !current(generation)) return
    const token = ++generation, book = bookId.value
    busy.value = true; error.value = ''; message.value = ''
    try { const list = await api.bookmarks(book); if (current(token)) items.value = list }
    catch (e) {
      if (current(token)) {
        if (accessLost(e) || e instanceof ApiError && e.status === 404) items.value = []
        error.value = bookmarkError(e)
      }
    }
    finally { if (current(token)) busy.value = false }
  }
  async function create(position: Model<'BookmarkCreate'>) {
    if (busy.value || !current(generation)) return false
    const token = generation, book = bookId.value
    busy.value = true; error.value = ''; message.value = ''
    try {
      const saved = await api.createBookmark(book, position)
      if (!current(token)) return false
      items.value = [...items.value.filter(b => b.id !== saved.id), saved].sort((a, b) => a.chapter_index - b.chapter_index || a.char_offset - b.char_offset)
      message.value = '书签已保存'; return true
    } catch (e) {
      if (current(token)) {
        if (accessLost(e)) items.value = []
        error.value = e instanceof ApiError && e.status === 409 && e.code !== 'chapter_identity_mismatch'
          ? '此位置已有书签，备注未覆盖，请查看已有书签'
          : bookmarkError(e)
      }
      return false
    } finally { if (current(token)) busy.value = false }
  }
  async function remove(id: string) {
    if (busy.value || !current(generation)) return false
    const token = generation
    busy.value = true; error.value = ''; message.value = ''
    try {
      try { await api.deleteBookmark(id) } catch (e) { if (!(e instanceof ApiError && e.status === 404)) throw e }
      if (!current(token)) return false
      items.value = items.value.filter(b => b.id !== id); message.value = '书签已删除'; return true
    } catch (e) {
      if (current(token)) {
        if (accessLost(e)) items.value = []
        error.value = bookmarkError(e)
      }
      return false
    }
    finally { if (current(token)) busy.value = false }
  }
  return { items, busy, error, message, load, create, remove, reset }
}
