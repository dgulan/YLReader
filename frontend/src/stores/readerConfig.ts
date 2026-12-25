import { defineStore } from 'pinia'
import { computed, onScopeDispose, ref } from 'vue'
import { api } from '@/api/reader'
import { errorText, getSession, sessionEvents } from '@/api/client'
import { RequestDeadlineError, withDeadline } from '@/api/deadline'
import { db } from '@/db/chapters'
import { defaultPreferences, parsePreferences, type PreferencePatch, type ReaderTheme } from './readerPreferences'
export const scrollPalette = { '--reader-bg': '#EAE4DA', '--reader-ink': '#313131', '--reader-muted': '#60594F' }
const themeKey = (owner: string) => 'ylreader-device-theme:' + owner
export const useReaderConfig = defineStore('readerConfig', () => {
  const values = ref(defaultPreferences()), pending = ref<PreferencePatch>({}), loading = ref(false), saving = ref(false)
  const syncError = ref(''), cacheError = ref('')
  const error = computed(() => [syncError.value, cacheError.value].filter(Boolean).join('。'))
  const saveStatus = computed(() => loading.value ? '正在读取设置…' : saving.value ? '正在同步设置…' : dirty.value
    ? (cacheError.value ? '设置尚未同步，本机也未确认保存，请保持页面打开并重试' : '设置已保存在本机，等待同步')
    : syncError.value ? '暂未确认云端设置' : cacheError.value ? '云端已同步，本机缓存不可用' : '阅读设置已同步')
  const useScroll = ref(false)
  const theme = computed(() => useScroll.value ? 'scroll' : values.value.theme), fontSize = computed(() => values.value.fontSize), dirty = computed(() => Object.keys(pending.value).length > 0)
  let owner: string | undefined, generation = 0, initial: Promise<void> | undefined, task: Promise<void> | undefined
  const requests = new Set<AbortController>()
  function reset() {
    generation++
    for (const controller of requests) controller.abort()
    requests.clear()
    useScroll.value = false; owner = undefined; initial = undefined; task = undefined; values.value = defaultPreferences(); pending.value = {}; loading.value = false; saving.value = false; syncError.value = ''; cacheError.value = ''
  }
  async function ownedRequest<T>(request: (signal: AbortSignal) => Promise<T>) {
    const controller = new AbortController()
    requests.add(controller)
    try {
      return await withDeadline(deadline => {
        deadline.addEventListener('abort', () => controller.abort(deadline.reason), { once: true })
        return request(controller.signal)
      })
    }
    finally { requests.delete(controller) }
  }
  function same(token: number) { return token === generation && owner === getSession()?.user.id }
  async function cache(token: number) {
    if (!owner || !same(token)) return
    try {
      await db.preferences.put({ owner, values: { ...values.value }, pending: { ...pending.value } })
      if (same(token)) cacheError.value = ''
    } catch {
      if (same(token)) cacheError.value = '本机设置缓存不可用，请保持联网并重试同步'
    }
  }
  function report(e: unknown) { syncError.value = e instanceof RequestDeadlineError ? (cacheError.value ? '阅读设置同步等待超时，请重试同步' : '阅读设置同步等待超时，本机设置已保留，请重试同步') : e instanceof TypeError ? '当前无法连接，阅读设置尚未同步' : errorText(e) }
  async function sync() {
    if (task) return task
    if (!owner || loading.value || !same(generation)) return
    const token = generation
    task = (async () => {
      saving.value = true; syncError.value = ''
      try {
        await cache(token)
        while (same(token) && dirty.value) {
          const sent = { ...pending.value }
          const result = await ownedRequest(signal => api.patchSettings(sent, signal))
          if (!same(token)) return
          const next = { ...pending.value }
          for (const key of Object.keys(sent) as (keyof PreferencePatch)[]) if (next[key] === sent[key]) delete next[key]
          pending.value = next
          values.value = parsePreferences({ ...result, ...next })
          await cache(token)
        }
      } catch (e) { if (same(token)) report(e) }
      finally { if (same(token)) { saving.value = false; task = undefined } }
    })()
    return task
  }
  function initialize(userId: string): Promise<void> {
    if (owner === userId && initial) return initial
    reset(); owner = userId; const token = generation; loading.value = true
    if (same(token)) {
      try { useScroll.value = localStorage.getItem(themeKey(userId)) === 'scroll' } catch { /* Existing theme still works. */ }
    }
    initial = (async () => {
      try {
        const local = await db.preferences.get(userId).catch(() => undefined)
        if (!same(token)) return
        if (local) {
          const cached = parsePreferences({ 'reader.theme': local.values?.theme, 'reader.font_size': local.values?.fontSize })
          values.value = cached
          const patch: PreferencePatch = {}
          if (local.pending?.['reader.theme'] === null || local.pending?.['reader.theme'] === cached.theme) patch['reader.theme'] = local.pending['reader.theme']
          if (local.pending?.['reader.font_size'] === null || local.pending?.['reader.font_size'] === cached.fontSize) patch['reader.font_size'] = local.pending['reader.font_size']
          pending.value = patch
        }
        const remote = await ownedRequest(signal => api.settings(signal))
        if (!same(token)) return
        values.value = parsePreferences({ ...remote, ...pending.value })
        await cache(token)
      } catch (e) { if (same(token)) report(e) }
      finally { if (same(token)) loading.value = false }
      if (same(token) && dirty.value && !syncError.value) await sync()
    })()
    return initial
  }
  function update(patch: PreferencePatch) {
    if (loading.value || !owner || !same(generation)) return
    pending.value = { ...pending.value, ...patch }
    values.value = parsePreferences({ 'reader.theme': values.value.theme, 'reader.font_size': values.value.fontSize, ...patch })
    void cache(generation); void sync()
  }
  function setDeviceTheme(scroll: boolean) {
    if (!owner || !same(generation) || loading.value) return false
    if (useScroll.value === scroll) return true
    try {
      if (scroll) localStorage.setItem(themeKey(owner), 'scroll')
      else localStorage.removeItem(themeKey(owner))
      useScroll.value = scroll
      return true
    } catch {
      cacheError.value = '无法在本机保存阅读主题，原设置已保留'
      return false
    }
  }
  function setTheme(value: string) {
    if (value === 'scroll') { setDeviceTheme(true); return }
    if (['day', 'night', 'paper', 'green'].includes(value) && setDeviceTheme(false)) {
      update({ 'reader.theme': value as ReaderTheme })
    }
  }
  function setFont(value: number) { if (Number.isFinite(value)) update({ 'reader.font_size': Math.max(14, Math.min(32, Math.round(value))) }) }
  function changeFont(delta: number) { setFont(fontSize.value + delta) }
  function restoreDefaults() { if (setDeviceTheme(false)) update({ 'reader.theme': null, 'reader.font_size': null }) }
  async function reload() {
    const token = generation
    if (!owner || !same(token) || loading.value || saving.value || dirty.value) return
    loading.value = true
    try {
      const remote = await ownedRequest(signal => api.settings(signal))
      if (!same(token)) return
      values.value = parsePreferences({ ...remote, ...pending.value })
      syncError.value = ''
      await cache(token)
    } catch (e) { if (same(token)) report(e) }
    finally { if (same(token)) loading.value = false }
  }
  async function retry() { if (dirty.value) await sync(); else await reload() }
  function sessionChanged() { if (owner && getSession()?.user.id !== owner) reset() }
  function online() { if (dirty.value || syncError.value) void retry() }
  sessionEvents.addEventListener('change', sessionChanged); window.addEventListener('online', online)
  onScopeDispose(() => { reset(); sessionEvents.removeEventListener('change', sessionChanged); window.removeEventListener('online', online) })
  return { theme, fontSize, loading, saving, dirty, error, saveStatus, initialize, sync, retry, reload, setTheme, setFont, changeFont, restoreDefaults }
})
