import { createApp, effectScope, h, nextTick, ref } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { api } from '@/api/reader'
import { ApiError, setSession, type Model } from '@/api/client'
import BookmarksPanel from './BookmarksPanel.vue'
import { bookmarkExcerpt, useBookmarks } from './bookmarks'
const scopes: ReturnType<typeof effectScope>[] = []
function setup() { const scope = effectScope(); scopes.push(scope); const book = ref('book-a'); return { book, state: scope.run(() => useBookmarks(book))! } }
beforeEach(() => setSession({
  access_token: 'fixture-access', refresh_token: 'fixture-refresh', token_type: 'Bearer', expires_in: 900,
  user: { id: 'fixture-owner', username: 'fixture', role: 'user', token_version: 1, created_at: '' },
}))
afterEach(() => { scopes.splice(0).forEach(s => s.stop()); setSession(null); vi.restoreAllMocks() })
const mark = (id: string, index = 0, offset = 0): Model<'Bookmark'> => ({ id, book_id: 'book-a', chapter_index: index, char_offset: offset, created_at: '2026-11-12T00:00:00Z' })
describe('reader bookmarks', () => {
  it('takes an excerpt at Unicode character offsets without splitting emoji', () => {
    expect(bookmarkExcerpt('甲😀乙丙', 2)).toBe('乙丙')
    expect(Array.from(bookmarkExcerpt('😀'.repeat(200), 10))).toHaveLength(120)
  })
  it('creates at the captured position and keeps chapter/offset order', async () => {
    const { state } = setup(); vi.spyOn(api, 'bookmarks').mockResolvedValue([mark('later', 2)])
    await state.load(); const create = vi.spyOn(api, 'createBookmark').mockResolvedValue(mark('new', 1, 13))
    expect(await state.create({ chapter_index: 1, char_offset: 13, chapter_title: '第二章', note: '备注😀' })).toBe(true)
    expect(create).toHaveBeenCalledWith('book-a', { chapter_index: 1, char_offset: 13, chapter_title: '第二章', note: '备注😀' })
    expect(state.items.value.map(b => b.id)).toEqual(['new', 'later'])
  })
  it('preserves saved notes and reports duplicate positions without treating them as updates', async () => {
    const { state } = setup(); const original = { ...mark('old'), note: '原始备注' }
    vi.spyOn(api, 'bookmarks').mockResolvedValue([original]); await state.load()
    vi.spyOn(api, 'createBookmark').mockRejectedValue(new ApiError(409, 'conflict', null))
    expect(await state.create({ chapter_index: 0, char_offset: 0, chapter_title: '', note: '新草稿' })).toBe(false)
    expect(state.items.value).toEqual([original]); expect(state.error.value).toContain('备注未覆盖')
  })
  it('keeps a bookmark after a failed deletion and reconciles deletion on another device', async () => {
    const { state } = setup(); vi.spyOn(api, 'bookmarks').mockResolvedValue([mark('old')]); await state.load()
    const remove = vi.spyOn(api, 'deleteBookmark').mockRejectedValueOnce(new TypeError('offline')).mockRejectedValueOnce(new ApiError(404, 'not_found', null))
    expect(await state.remove('old')).toBe(false); expect(state.items.value).toHaveLength(1)
    expect(await state.remove('old')).toBe(true); expect(state.items.value).toEqual([]); expect(remove).toHaveBeenCalledTimes(2)
  })
  it('does not leak a late list or mutation into another book and ignores disposed responses', async () => {
    const { state, book } = setup(); let finish!: (v: Model<'Bookmark'>[]) => void
    vi.spyOn(api, 'bookmarks').mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    const request = state.load(); book.value = 'book-b'; finish([mark('old')]); await request
    expect(state.items.value).toEqual([]); expect(state.busy.value).toBe(false)
    let saved!: (v: Model<'Bookmark'>) => void
    vi.spyOn(api, 'createBookmark').mockImplementationOnce(() => new Promise(resolve => { saved = resolve }))
    const mutation = state.create({ chapter_index: 0, char_offset: 0, chapter_title: '' }); scopes[0]!.stop(); saved(mark('late'))
    expect(await mutation).toBe(false); expect(state.items.value).toEqual([])
  })
  it('reports unavailable lists and permits retry without inventing offline bookmark records', async () => {
    const { state } = setup(); vi.spyOn(api, 'bookmarks').mockRejectedValueOnce(new TypeError('offline')).mockResolvedValueOnce([mark('synced')])
    await state.load(); expect(state.error.value).toContain('请联网后重试'); expect(state.items.value).toEqual([])
    await state.load(); expect(state.error.value).toBe(''); expect(state.items.value[0]?.id).toBe('synced')
  })
  it('restores focus to the trigger button when closed while loading', async () => {
    let finish!: (value: Model<'Bookmark'>[]) => void
    if (!HTMLDialogElement.prototype.showModal) Object.defineProperty(HTMLDialogElement.prototype, 'showModal', { configurable: true, writable: true, value() {} })
    if (!HTMLDialogElement.prototype.close) Object.defineProperty(HTMLDialogElement.prototype, 'close', { configurable: true, writable: true, value() {} })
    vi.spyOn(api, 'bookmarks').mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    vi.spyOn(HTMLDialogElement.prototype, 'showModal').mockImplementation(function (this: HTMLDialogElement) {
      this.open = true
      this.querySelector<HTMLElement>('[autofocus]')?.focus()
    })
    vi.spyOn(HTMLDialogElement.prototype, 'close').mockImplementation(function (this: HTMLDialogElement) {
      this.open = false
      this.dispatchEvent(new Event('close'))
    })
    const host = document.createElement('div')
    document.body.append(host)
    const trigger = document.createElement('button')
    trigger.textContent = '书签'
    document.body.append(trigger)
    trigger.focus()
    const panel = ref<InstanceType<typeof BookmarksPanel>>()
    const app = createApp({ render: () => h(BookmarksPanel, { bookId: 'book-a', total: 3, ref: panel }) })
    app.mount(host)
    try {
      const opening = panel.value!.open(undefined, trigger)
      await nextTick()
      const dialog = host.querySelector('dialog')!
      const closeBtn = dialog.querySelector('button')!
      expect(closeBtn.disabled).toBe(false)
      expect(document.activeElement).toBe(closeBtn)
      dialog.close()
      expect(document.activeElement).toBe(trigger)
      finish([mark('late')])
      await opening
      expect(host.textContent).not.toContain('late')
    } finally {
      app.unmount()
      host.remove()
      trigger.remove()
    }
  })
})

describe('bookmark local search', () => {
  function fixture(list: Model<'Bookmark'>[], position?: Model<'BookmarkCreate'>) {
    if (!HTMLDialogElement.prototype.showModal) Object.defineProperty(HTMLDialogElement.prototype,'showModal',{configurable:true,writable:true,value(){}})
    if (!HTMLDialogElement.prototype.close) Object.defineProperty(HTMLDialogElement.prototype,'close',{configurable:true,writable:true,value(){}})
    vi.spyOn(HTMLDialogElement.prototype,'showModal').mockImplementation(function(this:HTMLDialogElement){this.open=true})
    vi.spyOn(HTMLDialogElement.prototype,'close').mockImplementation(function(this:HTMLDialogElement){this.open=false;this.dispatchEvent(new Event('close'))})
    const read=vi.spyOn(api,'bookmarks').mockResolvedValue(list)
    const book=ref('book-a'), panel=ref<InstanceType<typeof BookmarksPanel>>(), navigate=vi.fn()
    const host=document.createElement('div');document.body.append(host)
    const app=createApp({render:()=>h(BookmarksPanel,{bookId:book.value,total:20,directoryComplete:true,readableIndices:new Set([0,2,11]),ref:panel,onNavigate:navigate})})
    app.mount(host)
    async function open(){await panel.value!.open(position);await nextTick()}
    const close=()=>host.querySelector('dialog')!.close()
    async function search(value:string){
      const input=host.querySelector<HTMLInputElement>('#bookmark-search')!
      expect(input).not.toBeNull();input.value=value;input.dispatchEvent(new Event('input',{bubbles:true}));await nextTick()
    }
    function rows(){return [...host.querySelectorAll<HTMLButtonElement>('.virtual-list button[data-row]')]}
    const click=async (label:string)=>{
      const b=[...host.querySelectorAll('button')].find(x=>x.textContent?.trim()===label)
      expect(b).toBeDefined();b!.click();await nextTick()
    }
    return {host,book,read,navigate,open,close,search,rows,click,dispose:()=>{app.unmount();host.remove()}}
  }
  const sample=[
    {...mark('first',0),chapter_title:'开篇 Alpha',note:'独有备注'},
    {...mark('third',2),chapter_title:'星河',excerpt:'Starlight'},
    {...mark('twelfth',11),chapter_title:'远方',note:'Omega'}
  ]
  it('filters locally by number, title, note and excerpt; filtered row double-click is exact',async()=>{
    const x=fixture(sample)
    try{
      await x.open();expect(x.rows()).toHaveLength(3)
      for(const q of ['12','第 12 章','远方','omega','独有备注','STARLIGHT']){
        await x.search(q);expect(x.rows()).toHaveLength(1)
      }
      expect(x.host.textContent).toContain('1 / 3')
      expect(x.read).toHaveBeenCalledTimes(1)
      x.rows()[0]!.click();await nextTick();expect(x.host.querySelector('.bookmark-detail')?.textContent).toContain('星河')
      await x.search('not-a-match')
      expect(x.rows()).toHaveLength(0);expect(x.host.textContent).toContain('没有匹配的书签');expect(x.host.textContent).not.toContain('还没有书签');expect(x.host.querySelector('.bookmark-detail')).toBeNull()
      await x.click('清除搜索');expect(x.rows()).toHaveLength(3)
      await x.search('starlight')
      x.rows()[0]!.dispatchEvent(new MouseEvent('dblclick',{bubbles:true}));await nextTick()
      expect(x.navigate).toHaveBeenCalledOnce();expect(x.navigate).toHaveBeenCalledWith(sample[1])
      expect(x.read).toHaveBeenCalledTimes(1)
    }finally{x.dispose()}
  })
  it('clears search state on close, book change and session change, and ignores a late list',async()=>{
    const x=fixture(sample)
    try{
      await x.open();await x.search('omega');x.close();await x.open();expect(x.rows()).toHaveLength(3)
      await x.search('omega');x.book.value='book-b';await nextTick();await x.open();expect(x.rows()).toHaveLength(3)
      await x.search('omega')
      setSession({user:{id:'other-owner',username:'other',role:'user',created_at:''},access_token:'another-fixture'})
      await nextTick();expect(x.host.querySelector('dialog')?.open).toBe(false)
      let finish!:(v:Model<'Bookmark'>[])=>void
      x.read.mockImplementationOnce(()=>new Promise(resolve=>{finish=resolve}))
      const pending=x.open();await nextTick();x.close();finish(sample);await pending
      expect(x.rows()).toHaveLength(0)
      await x.open();expect(x.host.querySelector<HTMLInputElement>('#bookmark-search')?.value).toBe('')
    }finally{x.dispose()}
  })
  it('shows and selects a newly saved bookmark even when an old filter would hide it',async()=>{
    const saved={...mark('saved',2,15),chapter_title:'新书签',note:'新备注'}
    const x=fixture(sample,{chapter_index:2,char_offset:15,chapter_title:'新书签'})
    vi.spyOn(api,'createBookmark').mockResolvedValue(saved)
    try{
      await x.open();await x.search('omega')
      const form=x.host.querySelector<HTMLFormElement>('form')!,note=x.host.querySelector<HTMLTextAreaElement>('#bookmark-note')!
      note.value='新备注';note.dispatchEvent(new Event('input',{bubbles:true}));await nextTick()
      form.dispatchEvent(new Event('submit',{bubbles:true,cancelable:true}))
      await vi.waitFor(()=>expect(x.host.querySelector('.bookmark-detail')?.textContent).toContain('新书签'))
      expect(x.host.querySelector<HTMLInputElement>('#bookmark-search')?.value).toBe('')
      expect(x.rows()).toHaveLength(4);expect(x.read).toHaveBeenCalledTimes(1)
    }finally{x.dispose()}
  })
})
