import 'fake-indexeddb/auto'
import { IDBObjectStore } from 'fake-indexeddb'
import Dexie from 'dexie'
import { createApp, h, type App } from 'vue'
import { createPinia } from 'pinia'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { setSession, type Model } from '@/api/client'
import { api } from '@/api/reader'
import { bookKey, db } from '@/db/chapters'
import ReaderView from './ReaderView.vue'
import { useReaderConfig } from '@/stores/readerConfig'
import SettingsView from '@/views/admin/SettingsView.vue'

const { Blob: NativeBlob } = await vi.importActual<{ Blob: typeof Blob }>('node:buffer')
const { webcrypto } = await vi.importActual<{ webcrypto: Crypto }>('node:crypto')
let app: App | undefined
let host: HTMLDivElement | undefined
const owner = 'r2-fixture-reader', bookId = 'r2-fixture-book', source = 'fixture-source'
const key = bookKey(owner, bookId)
const pos = (index: number, offset: number, version: number, ratio = 0): Model<'Progress'> =>
  ({ book_id: bookId, chapter_index: index, char_offset: offset, chapter_ratio: ratio, version })
const row = (index: number, order = index): Model<'Chapter'> => ({
  id: index + 1, chapter_index: index, is_volume: false, is_overridden: false, normalized_title: 'chapter',
  sort_order: order, title: '可读目录条目 ' + index, url: 'https://r2.fixture.invalid/' + index, word_count: 40,
})
const byLabel = (label: string) => [...host!.querySelectorAll<HTMLButtonElement>('button')].find(button => button.textContent?.trim() === label)
const visibleTitle = () => host!.querySelector('article[style]:not([style*="display: none"]) h1,article:not([style]) h1')?.textContent
async function setup(opts: {
  initial: Model<'Progress'>; indices?: number[]; reportedTotal?: number; adjusted?: Model<'Progress'>;
  draft?: { index: number; offset: number; base: Model<'Progress'> }; bookmark?: number;
  extras?: Model<'Chapter'>[]; tocOffline?: boolean; failIndex?: number; hold?: Promise<void>;
  bookType?: 'online' | 'local'; overridden?: boolean; chapterTitle?: string; displayTitle?: string;
}) {
  for (const name of ['showModal', 'close'] as const) if (!HTMLDialogElement.prototype[name]) Object.defineProperty(HTMLDialogElement.prototype, name, {
    configurable: true, value(this: HTMLDialogElement) { this.open = name === 'showModal' },
  })
  if (!Range.prototype.getBoundingClientRect) Object.defineProperty(Range.prototype, 'getBoundingClientRect', {
    configurable: true, value: () => new DOMRect(0, 100, 1, 1),
  })
  await db.open()
  await Promise.all([db.books.clear(), db.chapters.clear(), db.positions.clear(), db.preferences.clear()])
  setSession({ access_token: 'fixture-a', refresh_token: 'fixture-r', token_type: 'Bearer', expires_in: 600,
    user: { id: owner, username: 'reader', role: 'user', token_version: 1, created_at: '' } })
  const draft = opts.draft ? { ...opts.draft, key, owner, dirty: true } : undefined
  if (draft) await db.positions.put(draft)
  const localPut = vi.spyOn(db.positions, 'put')
  const rows = (opts.indices ?? [0, 10]).map(i => ({ ...row(i), display_title: opts.displayTitle, is_overridden: Boolean(opts.overridden) }))
  const total = opts.reportedTotal ?? rows.length
  vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('unexpected fetch'))))
  vi.spyOn(api, 'settings').mockResolvedValue({})
  vi.spyOn(api, 'book').mockImplementation(async id => ({ id, name: 'R2 样书', book_type: opts.bookType ?? 'online',
    status: 'unknown', active_source_id: source, total_chapters: total, version: 1 } as Model<'Book'>))
  const chapterApi = vi.spyOn(api, 'chapters')
  if (opts.tocOffline) chapterApi.mockRejectedValue(new TypeError('synthetic TOC unavailable'))
  else chapterApi.mockImplementation(async id => ({ book_id: id, source_id: source, total, items: [...rows, ...(opts.extras ?? [])] }))
  const progress = vi.spyOn(api, 'progress').mockResolvedValueOnce(opts.initial).mockResolvedValue(opts.adjusted ?? opts.initial)
  const content = vi.spyOn(api, 'content').mockImplementation(async (requestedBook, requested) => {
    if (opts.hold && requestedBook === bookId && requested === 10) await opts.hold
    if (opts.failIndex === requested || !rows.some(c => c.chapter_index === requested)) throw new Error('夹具：没有正文')
    const chapter = { ...row(requested), is_overridden: Boolean(opts.overridden) }
    if (opts.chapterTitle) chapter.title = opts.chapterTitle
    return { chapter, source_id: source, content: '当前是有足够码点校验偏移的合成正文第 ' + requested + ' 章。', cached: false, word_count: 40, is_overridden: Boolean(opts.overridden) }
  })
  const save = vi.spyOn(api, 'saveProgress').mockImplementation(async (_book, data, version) =>
    pos(data.chapter_index, data.char_offset ?? 0, version + 1, data.chapter_ratio ?? 0))
  vi.spyOn(api, 'bookmarks').mockResolvedValue([{ id: 'bookmark-r2', book_id: bookId, chapter_index: opts.bookmark ?? 10,
    char_offset: 4, chapter_title: '夹具书签', created_at: '' }])
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { path: '/bookshelf', name: 'bookshelf', component: { render: () => h('div', '夹具书架') } },
    { path: '/reader/:bookId', name: 'reader', component: ReaderView },
  ] })
  await router.push('/reader/' + bookId)
  host = document.createElement('div')
  document.body.append(host)
  app = createApp({ render: () => h(RouterView) })
  app.use(createPinia()).use(router).mount(host)
  return { localPut, content, progress, save, draft, router }
}

function close() { app?.unmount(); host?.remove(); app = undefined; host = undefined }
const deviceFonts = new Dexie('ylreader-device-appearance')
deviceFonts.version(1).stores({ slots: 'owner' })
const records = deviceFonts.table('slots')
beforeEach(async () => {
  vi.stubGlobal('Blob', NativeBlob)
  vi.stubGlobal('crypto', webcrypto)
  await records.clear()
})
afterEach(() => { close(); setSession(null); localStorage.clear(); vi.unstubAllGlobals(); vi.restoreAllMocks() })

it.each([
  ['第一章 风起', '正文 · 40 字'],
  ['第 1 章 风起', '正文 · 40 字'],
  ['风起', '正文 · 第 1 章 · 40 字'],
])('keeps the original title and shows the chapter number once for %s', async (chapterTitle, details) => {
  await setup({ initial: pos(0, 0, 3), chapterTitle })
  await vi.waitFor(() => expect(visibleTitle()).toBe(chapterTitle))
  expect(host!.querySelector('.reader-kicker')?.textContent).toBe(details)
})

it('uses the live display title and preserves the original directory entry', async () => {
  await setup({ initial: pos(0, 0, 3), displayTitle: '展示章名', chapterTitle: '原始章名' })
  await vi.waitFor(() => expect(visibleTitle()).toBe('展示章名'))
  await vi.waitFor(async () => expect((await db.books.get(key))?.toc.items[0]?.title).toBe('可读目录条目 0'))
})

it('applies the locally saved 书卷 palette through ReaderView without syncing a new server enum', async () => {
  const initial = pos(0, 0, 3); const run = await setup({ initial })
  const patch = vi.spyOn(api, 'patchSettings').mockResolvedValue({ 'reader.theme': 'night' })
  await vi.waitFor(() => expect(visibleTitle()).toContain('0'))
  await vi.waitFor(() => expect(byLabel('设置')?.disabled).toBe(false))
  byLabel('设置')!.click()
  await vi.waitFor(() => expect(host!.querySelector('select[aria-label="阅读主题"]')).not.toBeNull())
  const select = host!.querySelector<HTMLSelectElement>('select[aria-label="阅读主题"]')!
  expect(select).not.toBeNull()
  expect([...select.options].map(o => o.textContent)).toEqual(['日间','夜间','羊皮纸','护眼','书卷'])
  select.value = 'scroll'; select.dispatchEvent(new Event('change'))
  await vi.waitFor(() => expect(host!.querySelector('.reader')?.getAttribute('data-theme')).toBe('scroll'))
  const view = host!.querySelector<HTMLElement>('.reader')!
  expect(view.style.getPropertyValue('--reader-bg')).toBe('#EAE4DA')
  expect(view.style.getPropertyValue('--reader-ink')).toBe('#313131')
  expect(visibleTitle()).toContain('0')
  expect(patch).not.toHaveBeenCalled()
  close()
  const again = await setup({ initial })
  vi.spyOn(api,'settings').mockRejectedValue(new TypeError('synthetic offline'))
  await vi.waitFor(() => expect(host!.querySelector('.reader')?.getAttribute('data-theme')).toBe('scroll'))
  expect(again.content.mock.calls[0]?.[1]).toBe(0)
  expect(run.content.mock.calls[0]?.[1]).toBe(0)
  const state = useReaderConfig()
  state.setTheme('invalid-theme')
  expect(state.theme).toBe('scroll')
  setSession({ access_token:'fixture-b',refresh_token:'fixture-br',token_type:'Bearer',expires_in:600,user:{id:'fixture-other',username:'other',role:'user',token_version:1,created_at:''} })
  await state.initialize('fixture-other')
  expect(state.theme).toBe('paper')
})

it('shows the matching palette in the actual settings preview while leaving other themes intact', async () => {
  await setup({initial:pos(0,0,3)})
  await vi.waitFor(() => expect(visibleTitle()).toContain('0'))
  const state = useReaderConfig()
  state.setTheme('scroll')
  const pinia = createPinia()
  const mount = document.createElement('div')
  document.body.append(mount)
  const preview = createApp(SettingsView)
  const router = createRouter({ history: createMemoryHistory(), routes: [{path:'/settings',component:SettingsView}] })
  await router.push('/settings')
  preview.use(pinia).use(router).mount(mount)
  await useReaderConfig(pinia).initialize(owner)
  try {
    await vi.waitFor(() => {
      const card = mount.querySelector<HTMLElement>('.appearance-preview')!
      expect(card.dataset.theme).toBe('scroll')
      expect(card.style.getPropertyValue('--reader-bg')).toBe('#EAE4DA')
      expect(card.style.getPropertyValue('--reader-ink')).toBe('#313131')
    })
  } finally { preview.unmount(); mount.remove() }
})

it('uses the system family by default and preserves the chapter when a preset changes', async () => {
  const {content, save} = await setup({initial:pos(0,0,3)})
  await vi.waitFor(() => expect(visibleTitle()).toContain('0'))
  expect(host!.querySelector<HTMLElement>('.reader')!.style.getPropertyValue('--reader-family')).toContain('system-ui')
  await vi.waitFor(() => expect(byLabel('设置')?.disabled).toBe(false))
  byLabel('设置')!.click()
  await vi.waitFor(() => expect(host!.querySelector('select[aria-label="正文字体"]')).not.toBeNull())
  const select = host!.querySelector<HTMLSelectElement>('select[aria-label="正文字体"]')!
  select.value = 'serif'; select.dispatchEvent(new Event('change'))
  await vi.waitFor(() => expect(host!.querySelector<HTMLElement>('.reader')!.style.getPropertyValue('--reader-family')).toContain('Songti'))
  expect(visibleTitle()).toContain('0')
  expect(content.mock.calls[0]?.[1]).toBe(0)
  expect(save.mock.calls.every(call => call[1].chapter_index === 0)).toBe(true)
})

it('imports, reopens, and removes a local font; decoder or quota failure preserves the prior selection', async () => {
  const load = vi.fn(async function(this: { family: string }) { return this })
  const add = vi.fn(), del = vi.fn()
  const descriptor = Object.getOwnPropertyDescriptor(document, 'fonts')
  Object.defineProperty(document, 'fonts', { configurable: true, value: { add, delete: del } })
  vi.stubGlobal('FontFace', class { constructor(public family: string) {} load = load })
  const make = (tag: number[], size = 16) => ({ size, arrayBuffer: vi.fn(async () => Uint8Array.from([...tag, ...Array(12).fill(0)]).buffer) })
  async function choose(file: ReturnType<typeof make>) {
    const pick = host!.querySelector<HTMLInputElement>('input[aria-label="导入自定义字体"]')!
    Object.defineProperty(pick,'files',{configurable:true,value:[file]}); pick.dispatchEvent(new Event('change'))
  }
  try {
    await setup({initial:pos(0,0,3)})
    await vi.waitFor(() => expect(visibleTitle()).toContain('0'))
  await vi.waitFor(() => expect(byLabel('设置')?.disabled).toBe(false))
    byLabel('设置')!.click()
    await vi.waitFor(() => expect(host!.querySelector('input[aria-label="导入自定义字体"]')).not.toBeNull())
    await choose(make([0x77,0x4f,0x46,0x32]))
    const family = () => host!.querySelector<HTMLElement>('.reader')!.style.getPropertyValue('--reader-family')
    await vi.waitFor(() => expect(family()).toContain('YLReaderLocal'))
    const prior = family()
    const oversized = make([0,1,0,0], 52_428_801)
    await choose(oversized)
    expect(oversized.arrayBuffer).not.toHaveBeenCalled()
    await vi.waitFor(() => expect(host!.textContent).toContain('不超过 50 MiB'))
    await choose(make([0x3c,0x73,0x76,0x67]))
    await vi.waitFor(() => expect(host!.textContent).toContain('字体无法读取或解码'))
    await vi.waitFor(() => expect(host!.querySelector<HTMLInputElement>('input[type=file]')?.disabled).toBe(false))
    expect(family()).toBe(prior)
    load.mockRejectedValueOnce(new Error('synthetic decode failure'))
    await choose(make([0x4f,0x54,0x54,0x4f]))
    await vi.waitFor(() => expect(host!.textContent).toContain('字体无法读取或解码'))
    expect(family()).toBe(prior)
    const put = IDBObjectStore.prototype.put
    const fail = vi.spyOn(IDBObjectStore.prototype,'put').mockImplementation(function(this: IDBObjectStore, ...args) {
      if (this.name === 'slots') throw new DOMException('full','QuotaExceededError')
      return put.apply(this, args)
    })
    await choose(make([0x77,0x4f,0x46,0x46]))
    await vi.waitFor(() => expect(host!.textContent).toContain('本机字体未能保存'))
    fail.mockRestore()
    expect(family()).toBe(prior)
    close()
    await setup({initial:pos(0,0,3)})
    await vi.waitFor(() => expect(family()).toContain('YLReaderLocal'))
    await vi.waitFor(() => expect(visibleTitle()).toContain('0'))
  await vi.waitFor(() => expect(byLabel('设置')?.disabled).toBe(false))
    byLabel('设置')!.click()
    await vi.waitFor(() => expect(byLabel('移除自定义字体')).toBeDefined())
    byLabel('移除自定义字体')!.click()
    await vi.waitFor(() => expect(family()).not.toContain('YLReaderLocal'))
    expect(family()).not.toContain('YLReaderLocal')
    expect(del).toHaveBeenCalled()
  } finally {
    close()
    if (descriptor) Object.defineProperty(document, 'fonts', descriptor)
    else Reflect.deleteProperty(document,'fonts')
  }
})

it('validates all four supported signatures with a synthetic decoder, ignores duplicate loads, and drops a late file after logout', async () => {
  const load=vi.fn(async function(this:{family:string}) { return this })
  const old=Object.getOwnPropertyDescriptor(document,'fonts')
  const add=vi.fn(), remove=vi.fn()
  Object.defineProperty(document,'fonts',{configurable:true,value:{add,delete:remove}})
  vi.stubGlobal('FontFace',class { constructor(public family:string) {} load=load })
  try {
    await setup({initial:pos(0,0,3)})
    await vi.waitFor(()=>expect(visibleTitle()).toContain('0'))
  await vi.waitFor(() => expect(byLabel('设置')?.disabled).toBe(false))
    byLabel('设置')!.click()
    const input=()=>host!.querySelector<HTMLInputElement>('input[aria-label="导入自定义字体"]')!
    await vi.waitFor(()=>expect(input()).not.toBeNull())
    function choose(bytes: number[], wait?: Promise<void>) {
      const read=vi.fn(async ()=>{ await wait; return Uint8Array.from([...bytes,...Array(12).fill(0)]).buffer })
      Object.defineProperty(input(),'files',{configurable:true,value:[{size:16,arrayBuffer:read}]})
      input().dispatchEvent(new Event('change')); return read
    }
    for (const [i,t] of [[0,[0,1,0,0]],[1,[79,84,84,79]],[2,[119,79,70,70]],[3,[119,79,70,50]]] as const) {
      choose([...t])
      await vi.waitFor(()=>expect(load).toHaveBeenCalledTimes(i+1))
      await vi.waitFor(()=>expect(input().disabled).toBe(false))
    }
    const duplicate = choose([119,79,70,50])
    await vi.waitFor(()=>expect(duplicate).toHaveBeenCalledOnce())
    await vi.waitFor(()=>expect(input().disabled).toBe(false))
    expect(load).toHaveBeenCalledTimes(4)
    let release!:()=>void
    const delayed=new Promise<void>(done=>{release=done})
    const read=choose([79,84,84,79],delayed)
    await vi.waitFor(()=>expect(read).toHaveBeenCalledOnce())
    const persisted=(await records.get(owner)).digest
    setSession(null); release()
    await vi.waitFor(()=>expect(host!.querySelector<HTMLElement>('.reader')?.style.getPropertyValue('--reader-family')).not.toContain('YLReaderLocal'))
    expect((await records.get(owner)).digest).toBe(persisted)
    expect(load).toHaveBeenCalledTimes(4)
    expect(add).toHaveBeenCalled()
    expect(remove).toHaveBeenCalled()
  } finally {
    close()
    if(old) Object.defineProperty(document,'fonts',old)
    else Reflect.deleteProperty(document,'fonts')
  }
})

it('updates the real reader CSS and preview from font A to B, then restores the bytes of B on cold reopen', async () => {
  const descriptor = Object.getOwnPropertyDescriptor(document, 'fonts')
  const registry = new Map<string, number>()
  class SyntheticFace {
    tag: number
    constructor(public family: string, bytes: ArrayBuffer) { this.tag = new Uint8Array(bytes)[4]! }
    async load() { return this }
  }
  const register = vi.fn((face: SyntheticFace) => { registry.set(face.family, face.tag) })
  const release = vi.fn((face: SyntheticFace) => { registry.delete(face.family) })
  Object.defineProperty(document, 'fonts', { configurable: true, value: { add: register, delete: release } })
  vi.stubGlobal('FontFace', SyntheticFace)
  const key = 'ylreader-device-font:' + owner
  const root = () => host!.querySelector<HTMLElement>('.reader')!
  const family = () => root().style.getPropertyValue('--reader-family').split(',')[0]!.trim()
  const picker = () => host!.querySelector<HTMLInputElement>('input[aria-label="导入自定义字体"]')!
  const fontPreview = () => host!.querySelector<HTMLElement>('[aria-label="字体预览"]')!
  const resume = pos(0, 0, 3)
  function selectFile(n: number) {
    const bytes = Uint8Array.from([119, 79, 70, 50, n, ...Array(11).fill(0)])
    Object.defineProperty(picker(), 'files', { configurable: true, value: [{ size: bytes.length, arrayBuffer: async () => bytes.buffer }] })
    picker().dispatchEvent(new Event('change'))
  }
  async function openSettings() {
    await vi.waitFor(() => expect(byLabel('设置')?.disabled).toBe(false))
    byLabel('设置')!.click()
    await vi.waitFor(() => expect(picker()?.disabled).toBe(false))
  }
  try {
    const { content, save } = await setup({ initial: resume })
    await vi.waitFor(() => expect(visibleTitle()).toContain('0'))
    expect(family()).toBe('system-ui')
    await openSettings()
    selectFile(65)
    await vi.waitFor(() => {
      expect(registry.get(family())).toBe(65)
      expect(fontPreview().style.fontFamily).toContain(family())
      expect(picker().disabled).toBe(false)
    })
    const a = family()
    selectFile(66)
    await vi.waitFor(() => expect([...registry.values()]).toEqual([66]))
    const [b] = registry.keys()
    await vi.waitFor(() => {
      expect(family()).toBe(b)
      expect(fontPreview().style.fontFamily).toContain(b)
      expect(picker().disabled).toBe(false)
    })
    expect(family()).not.toBe(a)
    expect(release.mock.calls.map(([face]) => face.family)).toEqual([a])
    const stored = await records.get(owner)
    expect(new Uint8Array(await stored.font.arrayBuffer())[4]).toBe(66)
    expect(localStorage.getItem(key)).toBeNull()
    register.mockImplementationOnce(() => { throw new Error('synthetic font registration failure') })
    selectFile(67)
    await vi.waitFor(() => expect(host!.textContent).toContain('字体无法读取或解码'))
    expect((await records.get(owner)).digest).toBe(stored.digest)
    expect([...registry.entries()]).toEqual([[b, 66]])
    expect(family()).toBe(b)
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      Object.defineProperty(picker(), 'files', { configurable: true, value: [{ size: 16, arrayBuffer: () => new Promise<ArrayBuffer>(() => {}) }] })
      picker().dispatchEvent(new Event('change'))
      await vi.advanceTimersByTimeAsync(15_001)
    } finally { vi.useRealTimers() }
    await vi.waitFor(() => expect(host!.textContent).toContain('字体无法读取或解码'))
    expect((await records.get(owner)).digest).toBe(stored.digest)
    expect(family()).toBe(b)
    const theme = host!.querySelector<HTMLSelectElement>('select[aria-label="阅读主题"]')!
    await vi.waitFor(() => expect(theme.disabled).toBe(false))
    theme.value = 'scroll'; theme.dispatchEvent(new Event('change'))
    await vi.waitFor(() => expect(root().style.getPropertyValue('--reader-bg')).toBe('#EAE4DA'))
    expect(family()).toBe(b)
    expect(visibleTitle()).toContain('0')
    expect(content.mock.calls[0]?.[1]).toBe(0)
    expect(save.mock.calls.every(call => call[1].chapter_index === 0)).toBe(true)
    close()
    expect(registry.size).toBe(0)
    await setup({ initial: resume })
    await vi.waitFor(() => expect(registry.get(family())).toBe(66))
    expect((await records.get(owner)).digest).toBe(stored.digest)
  } finally {
    close()
    if (descriptor) Object.defineProperty(document, 'fonts', descriptor)
    else Reflect.deleteProperty(document, 'fonts')
  }
})

it('migrates a legacy font, accepts exactly 50 MiB as one Blob, and rejects 50 MiB + 1 before reading', async () => {
  const descriptor = Object.getOwnPropertyDescriptor(document, 'fonts')
  Object.defineProperty(document, 'fonts', { configurable: true, value: { add: vi.fn(), delete: vi.fn() } })
  vi.stubGlobal('FontFace', class { constructor(public family: string) {} async load() { return this } })
  const key = 'ylreader-device-font:' + owner
  try {
    localStorage.setItem(key, JSON.stringify({ choice: 'custom', font: btoa('wOF2' + ' '.repeat(12)) }))
    await setup({ initial: pos(0, 0, 3) })
    await vi.waitFor(() => expect(byLabel('设置')?.disabled).toBe(false))
    expect((await records.get(owner)).font.size).toBe(16)
    expect(localStorage.getItem(key)).toBeNull()
    byLabel('设置')!.click()
    const picker = () => host!.querySelector<HTMLInputElement>('input[aria-label="导入自定义字体"]')!
    await vi.waitFor(() => expect(picker()).not.toBeNull())
    const bytes = new Uint8Array(52_428_800)
    bytes.set([119,79,70,50])
    const upload = (file: unknown) => {
      Object.defineProperty(picker(), 'files', { configurable: true, value: [file] })
      picker().dispatchEvent(new Event('change'))
    }
    upload(new Blob([bytes]))
    await vi.waitFor(async () => expect((await records.get(owner)).font.size).toBe(52_428_800), { timeout: 9000 })
    await vi.waitFor(() => expect(picker().disabled).toBe(false))
    const tooLarge = { size: 52_428_801, arrayBuffer: vi.fn() }
    upload(tooLarge)
    expect(tooLarge.arrayBuffer).not.toHaveBeenCalled()
    await vi.waitFor(() => expect(host!.textContent).toContain('不超过 50 MiB'))
    expect((await records.get(owner)).font.size).toBe(52_428_800)
    expect(localStorage.getItem(key)).toBeNull()
  } finally {
    close()
    if (descriptor) Object.defineProperty(document, 'fonts', descriptor)
    else Reflect.deleteProperty(document, 'fonts')
  }
}, 15_000)

it('switches width presets and persists the device value without changing chapter or cloud settings', async () => {
  localStorage.setItem('yreader.reader.width', 'invalid')
  const { content } = await setup({ initial: pos(0,0,3) })
  await vi.waitFor(() => expect(byLabel('设置')?.disabled).toBe(false))
  const width = () => host!.querySelector<HTMLElement>('.reader')!.style.getPropertyValue('--reader-max-width')
  expect(width()).toBe('800px')
  byLabel('设置')!.click()
  await vi.waitFor(() => expect(byLabel('窄栏')).toBeDefined())
  byLabel('窄栏')!.click()
  await vi.waitFor(() => expect(width()).toBe('660px'))
  await vi.waitFor(() => expect(byLabel('宽栏')?.disabled).toBe(false))
  byLabel('宽栏')!.click()
  await vi.waitFor(() => expect(width()).toBe('960px'))
  expect(localStorage.getItem('yreader.reader.width')).toBe('wide')
  expect(content.mock.calls[0]?.[1]).toBe(0)
  close(); await setup({ initial: pos(0,0,3) })
  await vi.waitFor(() => expect(width()).toBe('960px'))
  await vi.waitFor(() => expect(byLabel('设置')?.disabled).toBe(false))
  byLabel('设置')!.click(); await vi.waitFor(() => expect(byLabel('适中')).toBeDefined())
  byLabel('适中')!.click(); await vi.waitFor(() => expect(width()).toBe('800px'))
})
it('one-click day/night restores scroll and a normal day theme via existing preference path', async () => {
  await setup({ initial: pos(0,0,3) })
  vi.spyOn(api, 'patchSettings').mockImplementation(async patch => patch as Model<'Settings'>)
  const current = () => host!.querySelector('.reader')?.getAttribute('data-theme')
  const quick = () => host!.querySelector<HTMLButtonElement>('.reader-day-night')!
  await vi.waitFor(() => expect(quick().disabled).toBe(false))
  const state = useReaderConfig()
  state.setTheme('scroll'); await vi.waitFor(() => expect(current()).toBe('scroll'))
  quick().click(); await vi.waitFor(() => expect(current()).toBe('night'))
  await vi.waitFor(() => expect(quick().disabled).toBe(false))
  quick().click(); await vi.waitFor(() => expect(current()).toBe('scroll'))
  await vi.waitFor(() => expect(quick().disabled).toBe(false))
  state.setTheme('green'); await vi.waitFor(() => expect(current()).toBe('green'))
  quick().click(); await vi.waitFor(() => expect(current()).toBe('night'))
  await vi.waitFor(() => expect(quick().disabled).toBe(false))
  quick().click(); await vi.waitFor(() => expect(current()).toBe('green'))
  expect(localStorage.getItem('yreader.reader.day_theme:' + owner)).toBe('green')
})


it('applies paragraph gap and indentation, preserves the reading anchor and persists the device preferences', async () => {
  localStorage.setItem('yreader.reader.para_gap', 'invalid')
  localStorage.setItem('yreader.reader.para_indent', 'invalid')
  localStorage.setItem('yreader.reader.tap_zone', 'invalid')
  const { content } = await setup({ initial: pos(0,0,3) })
  const setting = (name: string) => host!.querySelector<HTMLButtonElement>('button[aria-label="' + name + '"]')!
  const css = (name: string) => host!.querySelector<HTMLElement>('.reader')!.style.getPropertyValue(name)
  await vi.waitFor(() => expect(byLabel('设置')?.disabled).toBe(false))
  expect(css('--reader-para-gap')).toBe('0.9em'); expect(css('--reader-text-indent')).toBe('2em')
  const viewport = host!.querySelector<HTMLElement>('.reader-viewport')!
  const paragraph = host!.querySelector<HTMLElement>('.chapter-paragraph')!
  vi.spyOn(viewport, 'getBoundingClientRect').mockReturnValue(new DOMRect(0,0,375,1000))
  vi.spyOn(paragraph, 'getBoundingClientRect').mockReturnValue(new DOMRect(0,0,375,1000))
  // Deterministic synthetic geometry: changing typography moves the same code point,
  // so restoration must change scrollTop rather than losing the point.
  vi.spyOn(Range.prototype, 'getBoundingClientRect').mockImplementation(function (this: Range) {
    const shift = (css('--reader-para-gap') === '1.4em' ? 12 : 0) + (css('--reader-text-indent') === '0' ? 6 : 0)
    return new DOMRect(0, 24 + this.startOffset * 12 + shift - viewport.scrollTop, 1, 1)
  })
  viewport.scrollTop = 36 // code point 3 is at the reading threshold
  const patch = vi.spyOn(api, 'patchSettings')
  byLabel('设置')!.click()
  await vi.waitFor(() => expect(setting('段间距 宽松')).not.toBeNull())
  expect(setting('段间距 适中').getAttribute('aria-pressed')).toBe('true')
  expect(setting('首行缩进').getAttribute('aria-pressed')).toBe('true')
  expect(setting('点击翻屏 关闭').getAttribute('aria-pressed')).toBe('true')
  setting('段间距 宽松').click()
  await vi.waitFor(() => expect(viewport.scrollTop).toBe(48))
  await vi.waitFor(() => expect(setting('首行缩进').disabled).toBe(false))
  expect(css('--reader-para-gap')).toBe('1.4em')
  setting('首行缩进').click()
  await vi.waitFor(() => expect(viewport.scrollTop).toBe(54))
  await vi.waitFor(() => expect(setting('段间距 紧凑').disabled).toBe(false))
  expect(css('--reader-text-indent')).toBe('0')
  setting('段间距 紧凑').click()
  await vi.waitFor(() => expect(viewport.scrollTop).toBe(42))
  await vi.waitFor(() => expect(setting('首行缩进').disabled).toBe(false))
  expect(css('--reader-para-gap')).toBe('0.5em')
  setting('点击翻屏 左右').click()
  expect(localStorage.getItem('yreader.reader.para_gap')).toBe('compact')
  expect(localStorage.getItem('yreader.reader.para_indent')).toBe('false')
  expect(localStorage.getItem('yreader.reader.tap_zone')).toBe('horizontal')
  expect(content.mock.calls[0]?.[1]).toBe(0)
  expect(patch).not.toHaveBeenCalled()
  close(); await setup({ initial: pos(0,0,3) })
  await vi.waitFor(() => expect(byLabel('设置')?.disabled).toBe(false))
  expect(css('--reader-para-gap')).toBe('0.5em'); expect(css('--reader-text-indent')).toBe('0')
  byLabel('设置')!.click()
  await vi.waitFor(() => expect(setting('点击翻屏 左右')?.getAttribute('aria-pressed')).toBe('true'))
})

it('shows the actual chapter title and percentage without a false partial-directory total in immersion', async () => {
  await setup({ initial: pos(10, 0, 3), reportedTotal: 20 })
  await vi.waitFor(() => expect(byLabel('设置')?.disabled).toBe(false))
  const viewport = host!.querySelector<HTMLElement>('.reader-viewport')!
  viewport.click()
  await vi.waitFor(() => expect(host!.querySelector('.reader-chapter-mark-title')?.textContent).toBe('可读目录条目 10'))
  expect(host!.querySelector('.reader-chapter-mark-percent')?.textContent).toBe('· 100%')
  expect(host!.querySelector('.reader-immersive-progress')).toBeNull()
})

const headerLabels = () => Array.from(host!.querySelectorAll('.reader-header-actions button')).map(b => b.textContent?.trim())
const settingsAction = (text: string) => Array.from(host!.querySelectorAll<HTMLButtonElement>('#reader-settings button')).find(b => b.textContent?.trim() === text)
async function openSettingsDrawer() {
  await vi.waitFor(() => expect(byLabel('设置')?.disabled).toBe(false))
  byLabel('设置')!.click()
  await vi.waitFor(() => expect(host!.querySelector('#reader-settings')).not.toBeNull())
}

it('UXR-1 keeps exactly three top-bar actions and opens the source dialog from the drawer after closing it', async () => {
  await setup({ initial: pos(0, 0, 3) })
  const mappings = vi.spyOn(api, 'mappings').mockResolvedValue([])
  vi.spyOn(api, 'source').mockRejectedValue(new Error('synthetic source metadata unavailable'))
  await vi.waitFor(() => expect(visibleTitle()).toContain('0'))
  expect(headerLabels()).toEqual(['目录', '夜间', '设置'])
  await openSettingsDrawer()
  expect(settingsAction('单章换源')?.disabled).toBe(false)
  const trigger = settingsAction('换源')
  expect(trigger?.disabled).toBe(false)
  trigger!.click()
  const dialog = host!.querySelector<HTMLDialogElement>('.switch-dialog')!
  await vi.waitFor(() => expect(dialog.open).toBe(true))
  expect(host!.querySelector('#reader-settings')).toBeNull()
  expect(mappings).toHaveBeenCalledWith(bookId, expect.any(AbortSignal))
  expect(host!.querySelector('.reader-header-actions button[aria-controls="reader-settings"]')?.getAttribute('aria-expanded')).toBe('false')
})

it.each([false, true])('UXR-1 moves override action to the drawer (covered=%s), closes drawer and opens the same override dialog', async overridden => {
  await setup({ initial: pos(0, 0, 3), overridden })
  const sources = vi.spyOn(api, 'sources').mockResolvedValue({ page: 1, page_size: 100, total: 0, items: [] })
  await vi.waitFor(() => expect(visibleTitle()).toContain('0'))
  expect(headerLabels()).toEqual(['目录', '夜间', '设置'])
  const label = overridden ? '单章覆盖中' : '单章换源'
  if (overridden) expect(host!.querySelector('.reader-kicker')?.textContent).toContain('已单章换源')
  await openSettingsDrawer()
  expect(settingsAction(label)?.disabled).toBe(false)
  settingsAction(label)!.click()
  await vi.waitFor(() => expect(host!.querySelector<HTMLDialogElement>('.override-dialog')?.open).toBe(true))
  expect(host!.querySelector('#reader-settings')).toBeNull()
  expect(sources).toHaveBeenCalled()
})

it('UXR-1 local book has no source or override entry even with the drawer open', async () => {
  await setup({ initial: pos(0, 0, 3), bookType: 'local' })
  await vi.waitFor(() => expect(visibleTitle()).toContain('0'))
  expect(headerLabels()).toEqual(['目录', '夜间', '设置'])
  await openSettingsDrawer()
  expect(settingsAction('换源')).toBeUndefined()
  expect(settingsAction('单章换源')).toBeUndefined()
  expect(settingsAction('单章覆盖中')).toBeUndefined()
})

it('UXR-1 keeps the direct error-screen source entry and disables override without content', async () => {
  await setup({ initial: pos(0, 0, 3), failIndex: 0 })
  await vi.waitFor(() => expect(host!.querySelector('.reader-error-actions')).not.toBeNull())
  expect(headerLabels()).toEqual(['目录', '夜间', '设置'])
  const error = host!.querySelector('.reader-error-actions')!
  expect(Array.from(error.querySelectorAll('button')).map(b => b.textContent?.trim())).toEqual(['重新加载', '换源'])
  expect(error.querySelector<HTMLButtonElement>('.reader-error-switch')?.disabled).toBe(false)
  await openSettingsDrawer()
  expect(settingsAction('换源')?.disabled).toBe(false)
  expect(settingsAction('单章换源')?.disabled).toBe(true)
})

it('UXR-1 drawer source switching still refuses unresolved progress conflict', async () => {
  await setup({ initial: pos(10, 0, 3), draft: { index: 0, offset: 2, base: pos(0, 0, 2) } })
  const mappings = vi.spyOn(api, 'mappings').mockResolvedValue([])
  await vi.waitFor(() => expect(host!.querySelector('.reader-conflict')).not.toBeNull())
  await openSettingsDrawer()
  expect(settingsAction('换源')?.disabled).toBe(false)
  settingsAction('换源')!.click()
  await vi.waitFor(() => expect(host!.textContent).toContain('请先同步阅读进度或解决冲突，再切换书源'))
  expect(host!.querySelector<HTMLDialogElement>('.switch-dialog')?.open).toBe(false)
  expect(host!.querySelector('#reader-settings')).toBeNull()
  expect(mappings).not.toHaveBeenCalled()
})
