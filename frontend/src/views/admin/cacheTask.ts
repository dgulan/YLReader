import { computed, onScopeDispose, ref, shallowRef, watch, type Ref } from 'vue'
import { api } from '@/api/reader'
import { ApiError, errorText, getSession, getSessionGeneration, sessionEvents, type Model } from '@/api/client'
import { db, bookKey, cacheSnapshot, jobClearSnapshot, type CachedJob } from '@/db/chapters'

export const jobLabels: Record<Model<'Job'>['status'], string> = { queued: '排队中', running: '正在缓存', succeeded: '已完成', failed: '失败', canceled: '已取消' }
export const isActiveJob = (job?: Model<'Job'>) => job?.status === 'queued' || job?.status === 'running'
export const isCacheJobId = (value: unknown): value is string => typeof value === 'string' && value.trim().length > 0

export function cacheRequest(first: number, last: number, total: number, source: string): Model<'CacheBookRequest'> {
  if (!source || !Number.isInteger(first) || !Number.isInteger(last) || first < 1 || last < first || last > total) throw new Error('请选择有效书源和章节范围，起始章不能晚于结束章')
  return { source_id: source, from_chapter: first - 1, to_chapter: last - 1 }
}

export function rememberCacheJob(owner: string, bookId: string, job: Model<'Job'>, clearSnapshot?: string) {
  const row = cacheSnapshot({ key: bookKey(owner, bookId), owner, bookId, job })
  if (clearSnapshot === undefined) return db.jobs.put(row)
  return db.transaction('rw', db.jobs, db.jobClears, async () => {
    if (await jobClearSnapshot(owner,bookId) !== clearSnapshot) throw new Error('本机任务登记已清理')
    return db.jobs.put(row)
  })
}

type JobRegistration = { id: string; kind: 'persisted' | 'accepted-unpersisted' }
const unpersistedWarning = '任务已提交，但本机记录保存未确认；请记下任务编号。离开页面或重启后可能无法找回此任务。请在记下编号后重新打开任务页，再提交新任务。'

export function useCacheTask(bookId: Ref<string>, selection?: Ref<string | undefined>) {
  const job = ref<Model<'Job'>>(), busy = ref(false), error = ref(''), operationNotice = ref('')
  const missing = ref(false), confirmed = ref(false), unavailable = ref(false)
  const registration = shallowRef<JobRegistration>()
  const unpersisted = computed(() => registration.value?.kind === 'accepted-unpersisted')
  const notice = computed(() => [unpersisted.value ? unpersistedWarning : '', operationNotice.value].filter(Boolean).join(' '))
  const active = computed(() => confirmed.value && !missing.value && isActiveJob(job.value))
  const blocksSubmit = computed(() => unpersisted.value || unavailable.value || (!missing.value && isActiveJob(job.value)))
  let session = getSessionGeneration()
  let disposed=false
  let generation = 0, timer: ReturnType<typeof setTimeout> | undefined
  let queuedPoll: Promise<void> | undefined

  function context() {
    const owner = getSession()?.user.id ?? '', book = bookId.value
    return { owner, book, key: bookKey(owner, book), session: getSessionGeneration(), generation, selected: selection?.value }
  }
  type Context = ReturnType<typeof context>
  const valid = (at: Context) => Boolean(at.owner && at.book) &&
    at.generation === generation && at.session === getSessionGeneration() &&
    at.owner === getSession()?.user.id && at.book === bookId.value && at.selected === selection?.value
  function matches(row: CachedJob | undefined, at: Context, expected?: string): row is CachedJob {
    return Boolean(row && row.key === at.key && row.owner === at.owner && row.bookId === at.book &&
      isCacheJobId(row.job?.id) && (expected === undefined || row.job.id === expected))
  }
  function stop() { clearTimeout(timer) }
  function reset() {
    stop(); generation++; queuedPoll = undefined; job.value = undefined; registration.value = undefined
    busy.value = false; error.value = ''; operationNotice.value = ''
    missing.value = false; confirmed.value = false; unavailable.value = false
  }
  function sessionChanged() {
    const next = getSessionGeneration()
    if (session === next) return
    session = next
    reset()
  }
  watch([bookId, () => selection?.value], reset, { flush: 'sync' })
  sessionEvents.addEventListener('change', sessionChanged)
  onScopeDispose(() => { disposed=true;sessionEvents.removeEventListener('change', sessionChanged); reset() })

  function changed() {
    stop()
    job.value = undefined
    registration.value = undefined
    confirmed.value = false
    unavailable.value = true
    error.value = '任务登记已更新，请返回书架刷新本机缓存任务后重新选择。'
  }

  function schedule() {
    stop()
    if (active.value && !error.value) timer = setTimeout(() => { void refresh() }, 2000)
  }
  function currentTask(at: Context, tracked: JobRegistration) {
    return valid(at) && registration.value === tracked && job.value?.id === tracked.id
  }

  function refresh() {
    const at = context(), tracked = registration.value
    if (!tracked || !currentTask(at, tracked) || busy.value) return queuedPoll ?? Promise.resolve()
    const task = poll(at, tracked)
    queuedPoll = task
    void task.finally(() => { if (queuedPoll === task) queuedPoll = undefined })
    return task
  }

  async function poll(at: Context, tracked: JobRegistration) {
    const { id, kind } = tracked
    stop(); busy.value = true; error.value = ''
    try {
      if (kind === 'persisted') {
        const row = await db.jobs.get(at.key)
        if (!currentTask(at, tracked)) return
        if (!matches(row, at, id)) { changed(); return }
      }
      if (!currentTask(at, tracked)) return
      const result = await api.job(id)
      if (!currentTask(at, tracked)) return
      if (result?.id !== id) throw new Error(kind === 'persisted' ? '服务端返回的任务编号与当前登记不一致' : '服务端返回的任务编号与当前任务不一致')
      if (kind === 'persisted') {
        const saved = await db.transaction('rw', db.jobs, async () => {
          const current = await db.jobs.get(at.key)
          if (!currentTask(at, tracked) || !matches(current, at, id)) return false
          await db.jobs.put(cacheSnapshot({ ...current, job: result }))
          if (!currentTask(at, tracked)) throw new DOMException('任务上下文已失效', 'AbortError')
          return true
        })
        if (!currentTask(at, tracked)) return
        if (!saved) { changed(); return }
      }
      // An accepted task with an unconfirmed local write keeps its in-memory identity.
      job.value = result
      missing.value = false
      confirmed.value = true
    } catch (e) {
      if (!currentTask(at, tracked)) return
      confirmed.value = false
      missing.value = e instanceof ApiError && e.status === 404
      error.value = missing.value ?
        (kind === 'persisted' ? '任务记录不可用，已保留本机登记和任务编号' : '任务记录不可用，任务编号仍在当前页面显示') :
        e instanceof TypeError ? '暂时无法连接，已暂停刷新；联网后请手动刷新任务' : errorText(e)
    } finally {
      if (valid(at)) { busy.value = false; schedule() }
    }
  }

  async function load() {
    reset()
    const at = context()
    if (!valid(at)) return
    busy.value = true
    try {
      const row = await db.jobs.get(at.key)
      if (!valid(at)) return
      if (matches(row, at, at.selected)) {
        job.value = row.job
        registration.value = { id: row.job.id, kind: 'persisted' }
      } else if (row || at.selected !== undefined) changed()
    } catch {
      if (valid(at)) {
        unavailable.value = true
        error.value = '无法读取本机任务登记，请稍后重新打开任务页。'
      }
    } finally {
      if (valid(at)) busy.value = false
    }
    if (valid(at) && job.value) await refresh()
  }

  async function submit(data: Model<'CacheBookRequest'>) {
    const at = context()
    if (!valid(at) || at.selected !== undefined || busy.value || blocksSubmit.value) return
    const expected = registration.value?.id
    stop(); busy.value = true; error.value = ''; operationNotice.value = ''
    try {
      const clearSnapshot = await jobClearSnapshot(at.owner,at.book)
      if (!valid(at)) return
      const result = await api.cacheBook(at.book, data)
      const sameOwner=()=>at.session===getSessionGeneration()&&at.owner===getSession()?.user.id&&(disposed||(at.book===bookId.value&&at.selected===selection?.value))
      if(!sameOwner())return
      if (!isCacheJobId(result?.id)) throw new Error('服务端未返回有效任务编号')
      const id = result.id
      if(valid(at)){job.value = result; missing.value = false; confirmed.value = true}
      try {
        await db.transaction('rw', db.jobs, db.jobClears, async () => {
          if (!sameOwner()) return
          if (await jobClearSnapshot(at.owner,at.book) !== clearSnapshot) throw new Error('本机任务登记已清理')
          const prior = await db.jobs.get(at.key)
          if (prior ? !expected || !matches(prior, at, expected) : expected !== undefined)
            throw new Error('本机任务登记已更新')
          await rememberCacheJob(at.owner, at.book, result)
          if (!sameOwner()) throw new DOMException('任务上下文已失效', 'AbortError')
        })
        if (valid(at) && job.value?.id === id) registration.value = { id, kind: 'persisted' }
      } catch {
        if (valid(at) && job.value?.id === id) registration.value = { id, kind: 'accepted-unpersisted' }
      }
    } catch (e) {
      if (valid(at)) error.value = e instanceof ApiError && e.status === 409 ?
        '该书源已有进行中的任务，请稍后重试；已有本机记录可刷新查看' :
        e instanceof TypeError ? '请求结果尚未确认，重新提交可能提示任务已存在' : errorText(e)
    } finally {
      if (valid(at)) { busy.value = false; schedule() }
    }
  }

  function prepareCancel() {
    const at = context(), tracked = registration.value
    if (!tracked || !currentTask(at, tracked) || !active.value) return
    let consumed = false
    return async () => {
      if (consumed || !currentTask(at, tracked)) return
      consumed = true
      const pending = queuedPoll
      if (pending) await pending
      if (!currentTask(at, tracked) || !active.value || busy.value || (pending && error.value)) return
      await cancelJob(at, tracked)
    }
  }

  async function cancelJob(at: Context, tracked: JobRegistration) {
    const { id, kind } = tracked
    stop(); busy.value = true; error.value = ''; operationNotice.value = ''
    try {
      if (kind === 'persisted') {
        const row = await db.jobs.get(at.key)
        if (!currentTask(at, tracked)) return
        if (!matches(row, at, id)) { changed(); return }
      }
      if (!currentTask(at, tracked) || !active.value) return
      await api.cancelJob(id)
      if (currentTask(at, tracked)) operationNotice.value = '取消请求已发送，正在核对任务状态'
    } catch (e) {
      if (!currentTask(at, tracked)) return
      if (e instanceof ApiError && e.status === 409) operationNotice.value = '任务状态已变化，正在读取最新状态'
      else {
        if (kind === 'accepted-unpersisted') confirmed.value = false
        error.value = errorText(e)
        return
      }
    } finally {
      if (valid(at)) busy.value = false
    }
    if (currentTask(at, tracked)) await refresh()
  }

  async function cancel() { await prepareCancel()?.() }
  return { job, busy, error, notice, missing, active, confirmed, unavailable, blocksSubmit, load, refresh, submit, prepareCancel, cancel, stop }
}

