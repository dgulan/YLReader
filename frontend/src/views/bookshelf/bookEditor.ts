import { computed, onScopeDispose, reactive, ref, watch, type Ref } from 'vue'
import { api } from '@/api/reader'
import { withDeadline } from '@/api/deadline'
import { loadSourceChoices } from '@/api/sourceChoices'
import { ApiError, errorText, getSession, getSessionGeneration, sessionEvents, type Model } from '@/api/client'
import { bookKey, clearBookCache, db } from '@/db/chapters'
import { invalidateBookCover } from './coverCache'
import { createMutationFence, definiteMutationRejection } from '@/views/reader/mutationFence'

const mappingFence=createMutationFence()
const mappingScope='editor:'
const mappingUnresolved='书源绑定操作结果待确认，请先核对服务器状态。'
const mappingRefreshNotice='服务器已确认书源绑定操作，正在核对最新列表'
const mappingRefreshFailed='服务器已确认书源绑定操作，但列表未能刷新；请重新加载书籍'
const mappingRefreshComplete='已核对服务器书源绑定状态'
const mappingCleanup='操作结果已明确，但本机保护记录暂未清理，请核对后重试。'
const mappingStorageUnavailable='无法在本机记录待确认的绑定操作，未发送请求，请重试。'
const addScope=(sourceId:string,url:string)=>mappingScope+JSON.stringify(['add',sourceId,url.trim()])
const deletionScope=(id:string)=>mappingScope+JSON.stringify(['remove',id])

export interface BookDraft { name: string; author: string; status: Model<'Book'>['status']; intro: string }
const empty = (): BookDraft => ({ name: '', author: '', status: 'unknown', intro: '' })
export function bookPatch(draft: BookDraft, version: number): Model<'BookUpdate'> {
  if (!draft.name.trim()) throw new Error('书名不能为空')
  if (!['unknown', 'serializing', 'completed', 'paused'].includes(draft.status)) throw new Error('请选择有效连载状态')
  return { version, name: draft.name.trim(), author: draft.author.trim(), status: draft.status, intro: draft.intro }
}
export function useBookEditor(bookId: Ref<string>) {
  let owner = getSession()?.user.id ?? '', sessionGen = getSessionGeneration(), recoveryOwner = owner
  const book = ref<Model<'Book'>>(), draft = reactive(empty()), busy = ref(false), error = ref(''), notice = ref(''), deleted = ref(false)
  const mappings = ref<Model<'BookSourceMapping'>[]>([]), sources = ref<Model<'Source'>[]>([])
  const activeSourceName = ref('')
  const mappingBusy = ref(false), mappingError = ref(''), mappingNotice = ref('')
  const pendingMappings = ref<ReturnType<typeof mappingFence.entries>>([])
  const mappingUncertain = computed(() => pendingMappings.value.some(row=>!row.cleanupOnly))
  const mappingCleanupPending = computed(() => pendingMappings.value.some(row=>row.cleanupOnly))
  function refreshPending() {
    pendingMappings.value = owner ? mappingFence.entries(owner,bookId.value,mappingScope) : []
  }
  const isAddBlocked = (sourceId:string,url:string) =>
    pendingMappings.value.some(row=>row.key===mappingFence.key(owner,bookId.value,addScope(sourceId,url)))
  const isRemoveBlocked = (id:string) =>
    pendingMappings.value.some(row=>row.key===mappingFence.key(owner,bookId.value,deletionScope(id)))
  function applyMappingRead(list:Model<'BookSourceMapping'>[], atStart:ReturnType<typeof mappingFence.entries>) {
    mappings.value=list
    let confirmed=false
    // Reconcile only intents that existed when this authoritative GET began.
    // An opposite state may mean a write is still in flight, not that it failed.
    for (const {key,intent,cleanupOnly} of atStart) {
      if(cleanupOnly)continue
      if (intent.kind==='mapping' && list.some(m=>m.source_id===intent.source && m.book_url.trim()===intent.url) ||
          intent.kind==='mapping-delete' && intent.mappingId && !list.some(m=>m.id===intent.mappingId)) {
        mappingFence.completeDurable(key,intent);confirmed=true
      }
    }
    refreshPending()
    if (mappingUncertain.value) mappingError.value=mappingUnresolved
    else if(mappingCleanupPending.value) mappingError.value=mappingCleanup
    else if (confirmed) { mappingError.value='';mappingNotice.value='已核对服务器书源绑定状态' }
    else if(mappingError.value===mappingUnresolved||mappingError.value===mappingCleanup)mappingError.value=''
  }

  const baseline = ref(JSON.stringify(draft)), dirty = computed(() => JSON.stringify(draft) !== baseline.value)
  const writing=ref(false)
  let readController:AbortController|undefined
  function ownsRefreshNotice(){return mappingNotice.value===mappingRefreshNotice||mappingNotice.value===mappingRefreshFailed}
  function finishRefreshNotice(success:boolean){
    if(ownsRefreshNotice())mappingNotice.value=success?mappingRefreshComplete:mappingRefreshFailed
  }
  function cancelRead(){
    if(writing.value)return
    // A cancelled view must never retain a loading notice without an owner.
    finishRefreshNotice(false)
    readController?.abort();readController=undefined;generation++;mappingSequence++;mappingRefreshNeeded=false;busy.value=false;mappingBusy.value=false
  }
  let generation = 0, mappingSequence = 0
  let mappingRefreshNeeded=false
  const mappingValid = (token:number, sequence:number) => valid(token) && sequence===mappingSequence
  const valid = (token: number) => Boolean(owner) && token === generation && sessionGen === getSessionGeneration() && getSession()?.user.id === owner
  // Shared eligibility: ordinary mapping reads do not bar book writes/reload.
  const canReload=()=>valid(generation)&&!busy.value&&!writing.value&&!deleted.value
  const canWriteBook=()=>canReload()&&Boolean(book.value)
  const canWriteMapping=()=>canWriteBook()&&!mappingBusy.value&&book.value?.book_type==='online'
  const canAddMapping=(sourceId:string,url:string)=>canWriteMapping()&&!isAddBlocked(sourceId,url)
  const canRemoveMapping=(mapping:Model<'BookSourceMapping'>)=>canWriteMapping()&&mapping.source_id!==book.value?.active_source_id&&!isRemoveBlocked(mapping.id)
  function reset() {
    readController?.abort();readController=undefined;writing.value=false;generation++;mappingSequence++;mappingRefreshNeeded=false; book.value = undefined; Object.assign(draft, empty()); baseline.value = JSON.stringify(draft)
    busy.value = false; error.value = ''; notice.value = ''; deleted.value = false
    mappings.value = []; sources.value = []; activeSourceName.value = ''; mappingBusy.value = false; mappingError.value = ''; mappingNotice.value = '';pendingMappings.value=[]
  }
  function sessionChanged() {
    const next = getSession()?.user.id ?? '', gen = getSessionGeneration()
    if (next === owner && gen === sessionGen) return
    const recovering = Boolean(next) && next === recoveryOwner
    reset(); owner = next; sessionGen = gen
    if (next && !recovering) recoveryOwner = ''
    if (recovering && bookId.value) void load()
  }
  sessionEvents.addEventListener('change', sessionChanged)
  watch(bookId, reset, { flush: 'sync' })
  onScopeDispose(() => { sessionEvents.removeEventListener('change', sessionChanged); reset(); owner = ''; recoveryOwner = '' })
  function apply(value: Model<'Book'>) { book.value = value; Object.assign(draft, { name: value.name, author: value.author || '', status: value.status, intro: value.intro || '' }); baseline.value = JSON.stringify(draft) }
  async function loadMappings(token: number, sequence:number, id: string, controller:AbortController, activeSource?: string | null) {
    const bounded=<T>(op:(signal:AbortSignal)=>Promise<T>)=>withDeadline(signal=>op(AbortSignal.any([controller.signal,signal])))
    mappingBusy.value = true; mappingError.value = ''; sources.value = [];refreshPending()
    const atStart=[...pendingMappings.value]
    let listLoaded=false
    const results = await Promise.allSettled([
      bounded(signal=>api.mappings(id,signal)).then(async list => {
        if (!mappingValid(token,sequence)) return
        applyMappingRead(list,atStart);listLoaded=true
        const active = list.find(mapping => mapping.source_id === activeSource)
        const source = activeSource && !active?.source_name ? await bounded(signal=>api.source(activeSource,signal)).catch(() => undefined) : undefined
        if (mappingValid(token,sequence)) activeSourceName.value = active?.source_name || source?.book_source_name || ''
      }),
      bounded(signal=>loadSourceChoices(()=>mappingValid(token,sequence)&&!signal.aborted,signal)).then(choices => {
        if (mappingValid(token,sequence)) sources.value = choices
      }),
    ])
    const failure = results.find(result => result.status === 'rejected')
    if (mappingValid(token,sequence) && failure) mappingError.value = errorText(failure.reason)
    return listLoaded
  }
  async function load(refreshIntro = false) {
    if (!canReload()) return
    // A newer reload adopts the confirmed write's refresh notice; only this
    // reload's authoritative list outcome may finish it.
    const adoptsRefresh=ownsRefreshNotice()
    let mappingLoaded=false
    recoveryOwner = owner
    // Reload owns the mapping projection before the book GET, not after it.
    const sequence=++mappingSequence;mappingBusy.value=true
    const token = generation, id = bookId.value; readController?.abort(); const controller=new AbortController();readController=controller;busy.value = true; error.value = ''; notice.value = ''
    try {
      const value = await withDeadline(signal=>api.book(id,AbortSignal.any([controller.signal,signal])))
      if (!mappingValid(token,sequence)) return
      apply(value)
      if (value.book_type === 'online') {
        const loadBindings = loadMappings(token, sequence, id, controller,value.active_source_id)
        try {
          if (refreshIntro && !value.intro?.trim()) {
            writing.value=true
            try{const refreshed = await api.updateBook(id, { version: value.version, refresh_intro: true });if(mappingValid(token,sequence))apply(refreshed)}finally{if(mappingValid(token,sequence))writing.value=false}
          }
        } finally {
          mappingLoaded=await loadBindings
        }
      }
    }
    catch (e) { if (mappingValid(token,sequence)) error.value = errorText(e) }
    finally {
      if(valid(token))busy.value=false
      if(mappingValid(token,sequence)){
        if(adoptsRefresh)finishRefreshNotice(mappingLoaded)
        mappingBusy.value=false;drainMappingRefresh()
      }
    }
  }
  // A late success may commit after a newer GET captured its state. Coalesce
  // one fresh read after the current operation releases ownership. Never
  // directly apply a late write response or steal a newer writer's busy state.
  function drainMappingRefresh(){
    if(!mappingRefreshNeeded||!valid(generation)||mappingBusy.value||busy.value||writing.value||!book.value||deleted.value)return
    mappingRefreshNeeded=false
    void readMappings(true)
  }
  async function readMappings(automatic=false) {
    if (!canWriteMapping()) return
    const adoptsRefresh=ownsRefreshNotice()
    const token=generation,id=bookId.value,sequence=++mappingSequence
    refreshPending()
    const atStart=[...pendingMappings.value]
    mappingBusy.value=true
    if(!automatic){mappingError.value='';if(!adoptsRefresh)mappingNotice.value=''}
    try {
      const list=await withDeadline(signal=>api.mappings(id,signal))
      if(mappingValid(token,sequence)){
        applyMappingRead(list,atStart)
        if(adoptsRefresh)finishRefreshNotice(true)
      }
    } catch(e) {
      if(mappingValid(token,sequence)){
        mappingError.value=errorText(e)
        if(adoptsRefresh)finishRefreshNotice(false)
      }
    }
    finally { if(mappingValid(token,sequence)){mappingBusy.value=false;drainMappingRefresh()} }
  }
  const recheckMappings=()=>readMappings()
  // Deadline bounds only the caller's wait. Observe the one original request
  // independently, even after the race rejects or the component is disposed.
  function observeMappingWrite<T>(key:string,intent:NonNullable<ReturnType<typeof mappingFence.get>>,token:number,sequence:number,send:()=>Promise<T>){
    return withDeadline(signal=>{
      function settle(error?:unknown){
        if(error!==undefined&&!definiteMutationRejection(error))return
        // Even a definite result has no authority over a replacement token.
        if(mappingFence.get(key)?.token!==intent.token)return
        mappingFence.completeDurable(key,intent)
        if(!signal.aborted||!valid(token))return
        refreshPending()
        // A successful late write requires a new authority read even if
        // a newer GET captured pre-commit state. Queue rather than preempt.
        if(error===undefined)mappingRefreshNeeded=true
        if(mappingValid(token,sequence)){
          if(mappingCleanupPending.value)mappingError.value=mappingCleanup
          else if(mappingUncertain.value)mappingError.value=mappingUnresolved
          else mappingError.value=error===undefined?'':errorText(error)
          if(error===undefined)mappingNotice.value=mappingRefreshNotice
        }
        else if(mappingError.value===mappingUnresolved&&!mappingUncertain.value)mappingError.value=mappingCleanupPending.value?mappingCleanup:''
        drainMappingRefresh()
      }
      // The rejection is still delivered to the original race; it already
      // has a rejection handler even if the UI deadline won.
      return Promise.resolve().then(send).then(value=>{settle();return value},error=>{
        // undefined is also a possible rejection, not a successful outcome.
        if(definiteMutationRejection(error))settle(error)
        throw error
      })
    })
  }
  async function addBackupMapping(sourceId: string, bookUrl: string) {
    if (!canWriteMapping()) return false
    const token = generation, id = bookId.value, trimmedUrl = bookUrl.trim()
    mappingError.value = ''; mappingNotice.value = ''
    if (!sourceId) { mappingError.value = '请选择书源'; return false }
    if (!/^https?:\/\//i.test(trimmedUrl)) { mappingError.value = '书籍详情地址必须以 http:// 或 https:// 开头'; return false }
    refreshPending()
    const key=mappingFence.key(owner,id,addScope(sourceId,trimmedUrl))
    if (mappingFence.get(key)) { mappingError.value=pendingMappings.value.some(row=>row.key===key&&row.cleanupOnly)?mappingCleanup:mappingUnresolved;return false }
    const intent=mappingFence.beginDurable(key,{kind:'mapping',source:sourceId,url:trimmedUrl})
    if(!intent){refreshPending();mappingError.value=mappingStorageUnavailable;return false}
    refreshPending()
    const sequence=++mappingSequence
    writing.value=true;mappingBusy.value = true
    try {
      // Bound the editor's waiting time. A request may still commit afterwards;
      // the durable fence remains until a definite response or matching GET.
      const saved = await observeMappingWrite(key,intent,token,sequence,()=>{
        if(!mappingValid(token,sequence))throw new DOMException('Binding context changed','AbortError')
        return api.addMapping(id,{source_id:sourceId,book_url:trimmedUrl})
      })
      if (!mappingValid(token,sequence)) return false
      refreshPending()
      // An acknowledged write stays acknowledged even if a follow-up read fails.
      const atStart=[...pendingMappings.value]
      try {
        const list = await withDeadline(signal=>api.mappings(id,signal))
        if (!mappingValid(token,sequence)) return false
        applyMappingRead(list,atStart)
        mappingNotice.value = '已添加备用书源绑定'
      } catch {
        if (!mappingValid(token,sequence)) return false
        mappings.value = [...mappings.value.filter(mapping => mapping.id !== saved.id), saved]
        mappingNotice.value = '已添加备用书源绑定，但列表未能刷新；可重新加载书籍查看最新列表'
      }
      return true
    } catch (e) {
      if(mappingValid(token,sequence)){refreshPending();mappingError.value=pendingMappings.value.some(row=>row.key===key&&row.cleanupOnly)?errorText(e)+'；'+mappingCleanup:mappingFence.get(key)?mappingUnresolved:errorText(e)}
      return false
    }
    finally { if (mappingValid(token,sequence)) {mappingBusy.value=false;writing.value=false;drainMappingRefresh()} }
  }
  async function removeBackupMapping(mapping: Model<'BookSourceMapping'>) {
    if (!canWriteMapping() || !book.value) return false
    if (mapping.source_id === book.value.active_source_id) {
      mappingError.value = '当前激活书源不可移除，请先在阅读器中换源'
      return false
    }
    const token = generation, id = bookId.value
    refreshPending()
    const key=mappingFence.key(owner,id,deletionScope(mapping.id))
    if(mappingFence.get(key)){mappingError.value=pendingMappings.value.some(row=>row.key===key&&row.cleanupOnly)?mappingCleanup:mappingUnresolved;return false}
    const intent=mappingFence.beginDurable(key,{kind:'mapping-delete',mappingId:mapping.id})
    if(!intent){refreshPending();mappingError.value=mappingStorageUnavailable;return false}
    refreshPending()
    const sequence=++mappingSequence
    writing.value=true;mappingBusy.value = true; mappingError.value = ''; mappingNotice.value = ''
    try {
      await observeMappingWrite(key,intent,token,sequence,()=>{
        if(!mappingValid(token,sequence))throw new DOMException('Binding context changed','AbortError')
        return api.deleteMapping(id,mapping.id)
      })
      if (!mappingValid(token,sequence)) return false
      refreshPending()
      mappings.value = mappings.value.filter(m => m.id !== mapping.id)
      mappingNotice.value = '已移除备用书源绑定'
      return true
    } catch (e) {
      if(mappingValid(token,sequence)){refreshPending();mappingError.value=pendingMappings.value.some(row=>row.key===key&&row.cleanupOnly)?errorText(e)+'；'+mappingCleanup:mappingFence.get(key)?mappingUnresolved:errorText(e)}
      return false
    }
    finally { if (mappingValid(token,sequence)) {mappingBusy.value=false;writing.value=false;drainMappingRefresh()} }
  }
  async function save() {
    if (!canWriteBook() || !book.value) return false
    const token = generation, id = bookId.value, operationOwner = owner; error.value = ''; notice.value = ''
    try {
      const patch = bookPatch(draft, book.value.version); writing.value=true;busy.value = true
      const value = await api.updateBook(id, patch); if (!valid(token)) return false
      invalidateBookCover(operationOwner, id, value.custom_cover_url || value.cover_url || undefined, undefined, value.version)
      apply({ ...value, progress: value.progress ?? book.value?.progress })
      try { await db.transaction('rw', db.books, db.chapters, async () => { await db.books.delete(bookKey(operationOwner, id)); await db.chapters.where('[owner+bookId]').equals([operationOwner, id]).delete() }); if (valid(token)) notice.value = '书籍信息已保存，重新打开章节即可更新本机缓存' }
      catch { if (valid(token)) notice.value = '书籍信息已保存，但本机缓存更新失败，请联网重新打开章节' }
      if (!valid(token)) return false
      return true
    } catch (e) { if (valid(token)) error.value = e instanceof ApiError && e.status === 409 ? '书籍版本已变化，或书名作者与已有书重复。草稿已保留，请核对后重新加载。' : errorText(e); return false }
    finally { if (valid(token)) {busy.value=false;writing.value=false;drainMappingRefresh()} }
  }
  async function remove() {
    if (!canWriteBook() || !book.value) return false
    const token = generation, id = bookId.value, operationOwner = owner; writing.value=true;busy.value = true; error.value = ''; notice.value = ''
    try {
      try { await api.deleteBook(id) } catch (e) { if (!(e instanceof ApiError && e.status === 404)) throw e }
      if (!valid(token)) return false
      invalidateBookCover(operationOwner, id)
      deleted.value = true
      try { await clearBookCache(operationOwner, id, { deletedBook: true }); if (valid(token)) notice.value = '书籍已删除' }
      catch { if (valid(token)) notice.value = '书籍已从服务端删除，但本机缓存清理失败，请保持联网' }
      if (!valid(token)) return false
      return true
    } catch (e) { if (valid(token)) error.value = errorText(e); return false }
    finally { if (valid(token)) {busy.value=false;writing.value=false;drainMappingRefresh()} }
  }
  return { book, draft, dirty, busy, writing,cancelRead, error, notice, deleted, mappings, sources, activeSourceName, mappingBusy, mappingError, mappingNotice,mappingUncertain,mappingCleanupPending,isAddBlocked,isRemoveBlocked,canReload,canWriteBook,canWriteMapping,canAddMapping,canRemoveMapping,recheckMappings, load, save, remove, addBackupMapping, removeBackupMapping }
}
