import { computed, onScopeDispose, ref, shallowRef } from 'vue'
import { getSession, sessionEvents } from '@/api/client'
import { withDeadline } from '@/api/deadline'

const LIMIT = 2 * 1024 * 1024
const SYSTEM = 'system-ui, -apple-system, BlinkMacSystemFont, "PingFang SC", "Microsoft YaHei", sans-serif'
const SERIF = '"Songti SC", "Noto Serif SC", SimSun, serif'
type Choice = 'system' | 'serif' | 'custom'
type Apply = (action: () => void) => void | Promise<void>
let nextFace = 0

function fontBytes(buffer: ArrayBuffer) {
  const bytes = new Uint8Array(buffer)
  if (bytes.length < 12 || bytes.length > LIMIT) throw new Error('font size')
  const tag = String.fromCharCode(...bytes.subarray(0, 4))
  if (tag !== '\0\x01\0\0' && !['OTTO', 'wOFF', 'wOF2'].includes(tag)) throw new Error('font format')
  return bytes
}
function encode(bytes: Uint8Array) {
  let binary = ''
  for (let i = 0; i < bytes.length; i += 8192) binary += String.fromCharCode(...bytes.subarray(i, i + 8192))
  return btoa(binary)
}
async function decode(buffer: ArrayBuffer) {
  fontBytes(buffer)
  if (typeof FontFace === 'undefined' || !document.fonts?.add) throw new Error('FontFace unavailable')
  const face = new FontFace('YLReaderLocal' + ++nextFace, buffer)
  return withDeadline(() => face.load(), 2000)
}

// One optional device-local slot per account. No change to the offline database,
// server settings or any existing storage key. The filename never leaves the picker.
export function useReaderDeviceAppearance(apply: Apply = action => action(), pinnedOwner?: string) {
  const choice = ref<Choice>('system'), custom = ref(false), busy = ref(false), error = ref('')
  const face = shallowRef<FontFace>()
  let owner = getSession()?.user.id, epoch = 0, encoded: string | undefined
  const key = () => 'ylreader-device-font:' + owner
  const family = computed(() => choice.value === 'serif' ? SERIF
    : choice.value === 'custom' && face.value ? face.value.family + ', ' + SYSTEM : SYSTEM)
  function useRegisteredFace(next?: FontFace) {
    const prior = face.value
    face.value = next; custom.value = Boolean(next)
    if (prior && next !== prior) document.fonts.delete(prior)
  }
  function reset() { epoch++; useRegisteredFace(); encoded = undefined; choice.value = 'system'; busy.value = false; error.value = '' }
  function still(token: number) { return token === epoch && !!owner && owner === getSession()?.user.id }
  async function restore() {
    if (!owner) return
    const token = ++epoch
    try {
      const raw = localStorage.getItem(key())
      if (!raw) return
      if (raw.length > Math.ceil(LIMIT / 3) * 4 + 128) throw new Error('font size')
      const stored = JSON.parse(raw)
      if (stored.choice === 'serif') choice.value = 'serif'
      if (typeof stored.font !== 'string') return
      busy.value = true
      const buffer = Uint8Array.from(atob(stored.font), c => c.charCodeAt(0)).buffer
      const next = await decode(buffer)
      if (!still(token)) return
      document.fonts.add(next)
      useRegisteredFace(next); encoded = stored.font
      if (stored.choice === 'custom') choice.value = 'custom'
    } catch { if (still(token)) error.value = '本机字体无法恢复，已使用可用字体' }
    finally { if (still(token)) busy.value = false }
  }
  let ready = restore()
  function sessionChanged() {
    const account = getSession()?.user.id
    const next = pinnedOwner && pinnedOwner !== account ? undefined : account
    if (next !== owner) { reset(); owner = next; ready = restore() }
  }
  sessionEvents.addEventListener('change', sessionChanged)
  onScopeDispose(() => { sessionEvents.removeEventListener('change', sessionChanged); reset() })
  function persist(next: Choice, bytes?: string) {
    try {
      if (next === 'system' && !bytes) localStorage.removeItem(key())
      else localStorage.setItem(key(), JSON.stringify({ choice: next, font: bytes }))
      return true
    } catch {
      error.value = '本机字体未能保存，已保留原有设置'
      return false
    }
  }
  function select(value: string) {
    if (!owner || busy.value || (value !== 'system' && value !== 'serif' && !(value === 'custom' && custom.value))) return
    const token = epoch
    void apply(() => {
      if (!still(token) || choice.value === value) return
      error.value = ''
      if (persist(value, encoded)) choice.value = value
    })
  }
  async function importFont(file?: File) {
    if (!file || !owner) return
    const token = ++epoch
    error.value = ''; busy.value = true
    try {
      if (file.size < 12 || file.size > LIMIT) { error.value = '请选择不超过 2 MiB 的字体'; return }
      const buffer = await withDeadline(() => file.arrayBuffer(), 2000)
      if (!still(token)) return
      if (buffer.byteLength !== file.size) throw new Error('font length changed')
      const data = encode(fontBytes(buffer))
      const next = data === encoded && face.value ? face.value : await decode(buffer)
      if (!still(token)) return
      await apply(() => {
        if (!still(token)) return
        const newlyRegistered = next !== face.value
        if (newlyRegistered) document.fonts.add(next)
        if (!persist('custom', data)) {
          if (newlyRegistered) document.fonts.delete(next)
          return
        }
        useRegisteredFace(next); encoded = data; choice.value = 'custom'
      })
    } catch { if (still(token)) error.value = '字体无法读取或解码，原设置未更改' }
    finally { if (still(token)) busy.value = false }
  }
  function remove() {
    if (!owner || !custom.value || busy.value) return
    const token = ++epoch
    void apply(() => {
      if (!still(token)) return
      const next = choice.value === 'custom' ? 'system' : choice.value
      error.value = ''
      if (!persist(next)) return
      useRegisteredFace(); encoded = undefined; choice.value = next
    })
  }
  return { choice, family, custom, busy, error, select, importFont, remove, ready: () => ready }
}
