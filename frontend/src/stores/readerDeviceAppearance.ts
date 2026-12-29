import Dexie, { type Table } from 'dexie'
import { computed, onScopeDispose, ref, shallowRef } from 'vue'
import { getSession, getSessionGeneration, sessionEvents } from '@/api/client'
import { throwIfAborted, withDeadline } from '@/api/deadline'

export const DEVICE_FONT_LIMIT = 50 * 1024 * 1024
const LEGACY_LIMIT = 2 * 1024 * 1024
const SYSTEM = 'system-ui, -apple-system, BlinkMacSystemFont, "PingFang SC", "Microsoft YaHei", sans-serif'
const SERIF = '"Songti SC", "Noto Serif SC", SimSun, serif'
type Choice = 'system' | 'serif' | 'custom'
type Apply = (action: () => void) => void | Promise<void>
type Slot = { owner: string; choice: Choice; font?: Blob; digest?: string }
const fonts = new Dexie('ylreader-device-appearance')
fonts.version(1).stores({ slots: 'owner' })
const slots: Table<Slot, string> = fonts.table('slots')
let nextFace = 0

function validateSize(size: number) {
  if (!Number.isSafeInteger(size) || size < 12 || size > DEVICE_FONT_LIMIT) throw new Error('font size')
}
function validateBytes(buffer: ArrayBuffer) {
  validateSize(buffer.byteLength)
  const tag = String.fromCharCode(...new Uint8Array(buffer, 0, 4))
  if (tag !== '\0\x01\0\0' && !['OTTO', 'wOFF', 'wOF2'].includes(tag)) throw new Error('font format')
}
async function decode(buffer: ArrayBuffer) {
  validateBytes(buffer)
  if (typeof FontFace === 'undefined' || !document.fonts?.add) throw new Error('FontFace unavailable')
  const face = new FontFace('YLReaderLocal' + ++nextFace, buffer)
  return withDeadline(() => face.load(), 12_000)
}
async function fingerprint(buffer: ArrayBuffer) {
  validateBytes(buffer)
  if (!globalThis.crypto?.subtle) return undefined
  return Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256', buffer)),
    byte => byte.toString(16).padStart(2, '0')).join('')
}

const legacyKey = (owner: string) => 'ylreader-device-font:' + owner
function legacy(owner: string): Slot | undefined {
  const raw = localStorage.getItem(legacyKey(owner))
  if (!raw) return
  if (raw.length > Math.ceil(LEGACY_LIMIT / 3) * 4 + 128) throw new Error('legacy font size')
  const old = JSON.parse(raw)
  const bytes = typeof old.font === 'string' ? Uint8Array.from(atob(old.font), c => c.charCodeAt(0)) : undefined
  if (bytes && bytes.byteLength > LEGACY_LIMIT) throw new Error('legacy font size')
  return { owner, choice: old.choice === 'serif' ? 'serif' : old.choice === 'custom' && bytes ? 'custom' : 'system',
    font: bytes && new Blob([bytes]) }
}
function clearLegacy(owner: string) {
  try { localStorage.removeItem(legacyKey(owner)) } catch { /* The committed IndexedDB slot takes precedence. */ }
}

async function writeSlot(slot: Slot, signal: AbortSignal) {
  await fonts.transaction('rw', slots, async tx => {
    throwIfAborted(signal)
    const abort = () => { try { tx.abort() } catch { /* Transaction already ended. */ } }
    signal.addEventListener('abort', abort, { once: true })
    tx.on('complete', () => signal.removeEventListener('abort', abort))
    tx.on('abort', () => signal.removeEventListener('abort', abort))
    await slots.put(slot)
  })
}

// One local Blob per account. Legacy preferences are migrated after validation;
// the old value is removed only after the replacement transaction commits.
export function useReaderDeviceAppearance(apply: Apply = action => action(), pinnedOwner?: string) {
  const choice = ref<Choice>('system'), custom = ref(false), busy = ref(false), error = ref('')
  const face = shallowRef<FontFace>()
  const currentOwner = () => {
    const account = getSession()?.user.id
    return pinnedOwner && pinnedOwner !== account ? undefined : account
  }
  let owner = currentOwner(), generation = getSessionGeneration(), lifetime = new AbortController()
  let stored: Slot | undefined
  const family = computed(() => choice.value === 'serif' ? SERIF
    : choice.value === 'custom' && face.value ? face.value.family + ', ' + SYSTEM : SYSTEM)
  function release(next?: FontFace) {
    const prior = face.value
    face.value = next; custom.value = Boolean(next)
    if (prior && prior !== next) document.fonts.delete(prior)
  }
  function reset() {
    lifetime.abort(); lifetime = new AbortController()
    release(); stored = undefined; choice.value = 'system'; busy.value = false; error.value = ''
  }
  function still(signal: AbortSignal) {
    return !signal.aborted && !!owner && owner === currentOwner() && generation === getSessionGeneration()
  }
  async function reflect(signal: AbortSignal, action: () => void) {
    let done = false
    const guarded = () => { if (!done && still(signal)) { done = true; action() } }
    try { await apply(guarded) } finally { guarded() }
  }
  async function restore() {
    const account = owner, signal = lifetime.signal
    if (!account) return
    busy.value = true
    let old: Slot | undefined
    try {
      let indexed: Slot | undefined
      try { indexed = await slots.get(account) } catch { /* Old settings can still be read if IndexedDB is unavailable. */ }
      if (!still(signal)) return
      const next = indexed ?? (old = legacy(account))
      if (!next) return
      if (next.choice === 'serif') choice.value = 'serif'
      if (next.font) {
        validateSize(next.font.size)
        const bytes = await withDeadline(() => next.font!.arrayBuffer(), 15_000)
        if (bytes.byteLength !== next.font.size) throw new Error('font length changed')
        const registered = await decode(bytes)
        if (!still(signal)) return
        document.fonts.add(registered)
        release(registered)
        if (next.choice === 'custom') choice.value = 'custom'
        next.digest ??= await fingerprint(bytes)
      }
      if (!still(signal)) return
      stored = next
      if (old) {
        try { await writeSlot(next, signal); if (still(signal)) clearLegacy(account) }
        catch { if (still(signal)) error.value = '旧字体仍可使用，但未能迁移到本机字体库' }
      }
    } catch { if (still(signal)) error.value = '本机字体无法恢复，已使用可用字体' }
    finally { if (still(signal)) busy.value = false }
  }
  let ready = restore()
  function sessionChanged() {
    const next = currentOwner(), currentGeneration = getSessionGeneration()
    if (next === owner && currentGeneration === generation) return
    reset(); owner = next; generation = currentGeneration; ready = restore()
  }
  sessionEvents.addEventListener('change', sessionChanged)
  onScopeDispose(() => { sessionEvents.removeEventListener('change', sessionChanged); reset() })

  async function updateSlot(value: Choice, keepFont: boolean) {
    const account = owner, signal = lifetime.signal
    if (!account || busy.value) return
    error.value = ''; busy.value = true
    const next = { owner: account, choice: value, font: keepFont ? stored?.font : undefined,
      digest: keepFont ? stored?.digest : undefined }
    try {
      await writeSlot(next, signal)
      if (!still(signal)) return
      clearLegacy(account)
      await reflect(signal, () => { if (!keepFont) release(); stored = next; choice.value = value })
    } catch { if (still(signal)) error.value = '本机字体未能保存，已保留原有设置' }
    finally { if (still(signal)) busy.value = false }
  }
  function select(value: string) {
    if (value === choice.value || (value !== 'system' && value !== 'serif' && !(value === 'custom' && custom.value))) return
    return updateSlot(value, true)
  }
  async function importFont(file?: File) {
    const account = owner, signal = lifetime.signal
    if (!file || !account || busy.value) return
    error.value = ''; busy.value = true
    let staged: FontFace | undefined
    try {
      if (!Number.isSafeInteger(file.size) || file.size < 12 || file.size > DEVICE_FONT_LIMIT) {
        error.value = file.size > DEVICE_FONT_LIMIT ? '请选择不超过 50 MiB 的字体' : '字体文件不完整'
        return
      }
      const buffer = await withDeadline(() => file.arrayBuffer(), 15_000)
      if (!still(signal)) return
      if (buffer.byteLength !== file.size) throw new Error('font length changed')
      const digest = await fingerprint(buffer)
      if (!still(signal)) return
      if (digest && digest === stored?.digest && face.value) {
        if (choice.value === 'custom') return
        busy.value = false
        await updateSlot('custom', true)
        return
      }
      const next = await decode(buffer)
      if (!still(signal)) return
      document.fonts.add(next)
      staged = next
      // Persist the File as a plain Blob when available; avoid a second 50 MiB copy.
      const blob = file instanceof Blob ? file.slice(0, file.size, file.type) : new Blob([buffer])
      const candidate: Slot = { owner: account, choice: 'custom', font: blob, digest }
      try { await writeSlot(candidate, signal) }
      catch { if (still(signal)) error.value = '本机字体未能保存，已保留原有设置'; return }
      if (!still(signal)) return
      clearLegacy(account)
      await reflect(signal, () => { release(next); staged = undefined; stored = candidate; choice.value = 'custom' })
    } catch { if (still(signal)) error.value = '字体无法读取或解码，原设置未更改' }
    finally { if (staged) document.fonts.delete(staged); if (still(signal)) busy.value = false }
  }
  function remove() {
    if (custom.value) return updateSlot(choice.value === 'custom' ? 'system' : choice.value, false)
  }
  return { choice, family, custom, busy, error, select, importFont, remove, ready: () => ready }
}
