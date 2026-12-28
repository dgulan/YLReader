import { defineStore } from 'pinia'
import { liveQuery } from 'dexie'
import { computed, onScopeDispose, ref } from 'vue'
import { api } from '@/api/reader'
import { errorText, getSession, getSessionGeneration, sessionEvents, type Model } from '@/api/client'
import { RequestDeadlineError, withDeadline } from '@/api/deadline'
import { db, readPreferences, writePreferences, type CachedPreferences } from '@/db/chapters'
import { defaultPreferences, parsePreferences, type PreferencePatch, type ReaderTheme, type ReaderPreferences } from './readerPreferences'
export const scrollPalette = { '--reader-bg': '#EAE4DA', '--reader-ink': '#313131', '--reader-muted': '#60594F' }
const themeKey = (owner: string) => 'ylreader-device-theme:' + owner
export const useReaderConfig = defineStore('readerConfig', () => {
  const values = ref(defaultPreferences()), pending = ref<PreferencePatch>({}), loading = ref(false), saving = ref(false)
  const syncError = ref(''), cacheError = ref(''), outstanding = ref(false)
  // Only the exact recovered pending writer is quarantined. This is not
  // ordinary offline pending or an expiring in-flight/overlap marker.
  const unresolved=ref<Writers>({}),invalidProtection=ref<Writers>({})
  let volatileUnresolved:Writers={},volatileLegacy:PreferencePatch={},volatileBaseline:PreferencePatch={}
  const blocked=(k:Key,writer:string|undefined,markers:Writers=unresolved.value)=>Boolean(writer&&markers[k]===writer)
  const conflicted=computed(()=>keys.filter(k=>Boolean(invalidProtection.value[k])||Object.hasOwn(pending.value,k)&&blocked(k,writers[k])))
  const actionable=computed(()=>Object.keys(pending.value).some(k=>!blocked(k as Key,writers[k as Key])))
  const conflictMessage=computed(()=>conflicted.value.length?
    (conflicted.value.map(k=>k==='reader.theme'?'主题':'字号').join('、')+'设置冲突未确认，请重新选择该设置或恢复默认'): '')
  const error = computed(() => [syncError.value, conflictMessage.value, cacheError.value, outstanding.value ? '有设置请求尚未确认，请稍后重新读取设置' : ''].filter(Boolean).join('。'))
  const saveStatus = computed(() => loading.value ? '正在读取设置…' : saving.value ? '正在同步设置…' : conflicted.value.length ? (cacheError.value?'设置冲突未确认，本机保护未确认保存，请保持页面打开并重新选择':'设置冲突未确认，请重新选择冲突字段') : dirty.value
    ? (cacheError.value ? '设置尚未同步，本机也未确认保存，请保持页面打开并重试' : '设置已保存在本机，等待同步')
    : syncError.value || outstanding.value ? '暂未确认云端设置' : cacheError.value ? '云端已同步，本机缓存不可用' : '阅读设置已同步')
  const useScroll = ref(false)
  const theme = computed(() => useScroll.value ? 'scroll' : values.value.theme), fontSize = computed(() => values.value.fontSize), dirty = computed(() => Object.keys(pending.value).length > 0)
  let ownerSession = -1
  let owner: string | undefined, generation = 0, initial: Promise<void> | undefined, task: Promise<void> | undefined
  type Key=keyof PreferencePatch
  type Writers=Partial<Record<Key,string>>
  const keys:Key[]=['reader.theme','reader.font_size']
  // Entries are request metadata, not a second queue. An abandoned tab must
  // not pin cached settings forever: a subsequent explicit authoritative read
  // can discard expired entries. During the bounded request window a full GET
  // cannot replace a field whose previous write may have committed unacknowledged.
  const activeFlights=(row?:CachedPreferences)=>Object.fromEntries(Object.entries(row?.inFlight??{}).filter(([,f])=>f.expiresAt>Date.now()))
  const flightFields=(row?:CachedPreferences)=>new Set<Key>(Object.values(activeFlights(row)).flatMap(f=>Object.keys(f.fields) as Key[]))
  // Old cache records can have pending values without a writer. If assigning
  // their first identity and marker failed together, carry that same identity
  // into the recovery transaction only for the identical still-ownerless value.
  const effectiveWriters=(row?:CachedPreferences):Writers=>{
    const result={...row?.pendingWriters}
    for(const k of keys)if(!result[k]&&volatileUnresolved[k]&&Object.hasOwn(volatileLegacy,k)&&
      Object.hasOwn(row?.pending??{},k)&&row?.pending[k]===volatileLegacy[k])result[k]=volatileUnresolved[k]
    return result
  }
  const unresolvedFor=(row?:CachedPreferences):Writers=>{
    const result={...row?.unresolved},effective=effectiveWriters(row)
    for(const k of keys){
      const writer=effective[k]
      if(writer&&volatileUnresolved[k]===writer)result[k]=writer
      if(!writer||result[k]!==writer||!Object.hasOwn(row?.pending??{},k))delete result[k]
    }
    return result
  }
  let writers:Writers={}, cacheTail=Promise.resolve(),localWriteFailed=false
  // Field identity observed before an edit. A full GET is not itself a user
  // writer. Only an actual different registered writer proves a competing
  // shared edit when an online-only request could not register locally.
  type Basis={known?:true;pendingWriter?:string;confirmedWriter?:string;pendingValue?:PreferencePatch[Key]}
  const basisFor=(row:CachedPreferences|undefined,k:Key):Basis=>({known:true,pendingWriter:row?.pendingWriters?.[k],confirmedWriter:row?.confirmedWriters?.[k],pendingValue:row?.pending?.[k]})
  const changedWriter=(row:CachedPreferences|undefined,k:Key,basis:Basis,writer:string|undefined)=>{
    const now=basisFor(row,k)
    if(!basis.known)return now.pendingValue!==undefined&&now.pendingWriter!==writer
    return (now.pendingWriter!==undefined&&now.pendingWriter!==writer&&now.pendingWriter!==basis.pendingWriter) ||
      (now.confirmedWriter!==undefined&&now.confirmedWriter!==writer&&now.confirmedWriter!==basis.confirmedWriter&&now.confirmedWriter!==basis.pendingWriter) ||
      (now.pendingWriter===undefined&&now.pendingValue!==undefined&&now.pendingValue!==basis.pendingValue)
  }
  let observed:Partial<Record<Key,Basis>>={}
  const remember=(row?:CachedPreferences)=>{observed=Object.fromEntries(keys.map(k=>[k,basisFor(row,k)]))}
  const staged=new Map<Key,{value:PreferencePatch[Key],writer:string,basis:Basis,failed?:boolean,resolves?:string}>()
  type Ack = {sent:PreferencePatch,writers:Writers; localOnly?:Partial<Record<Key,Basis>>;seenRisk?:Writers;earlierInFlight?:Writers;resolves?:Writers}
  type Receipt={ack:Ack;id?:string;registeredIds:string[]}
  const uncached=new Map<Key,Receipt>()
  const requests = new Set<AbortController>()
  const lockRequests = new Set<AbortController>()
  let observation: {unsubscribe:()=>void} | undefined
  function stopObservation() { observation?.unsubscribe(); observation=undefined }
  function observe(token: number) {
    stopObservation()
    const id=owner
    if(!id||!same(token))return
    observation=liveQuery(()=>readPreferences(id)).subscribe({
      next(row) {
        // A peer's failed reconciliation leaves shared intent pending; an idle
        // tab must not keep displaying confirmed cloud status. Never trigger
        // a write, and never replace an in-progress local edit from observation.
        if(!row||!same(token)||loading.value||saving.value||staged.size||uncached.size)return
        const patch={...row.pending}
        values.value=parsePreferences({'reader.theme':row.values.theme,'reader.font_size':row.values.fontSize,...patch})
        pending.value=patch;writers=effectiveWriters(row);unresolved.value=unresolvedFor(row);invalidProtection.value=row.invalidProtection??{};confirmed=row.confirmed;outstanding.value=flightFields(row).size>0;remember(row)
      },
      error() { if(same(token))cacheError.value='无法观察其他标签页的本机设置，请手动核对' },
    })
  }
  function reset() {
    generation++; stopObservation(); outstanding.value=false; localWriteFailed=false; ownerSession=-1; confirmed = undefined; staged.clear();uncached.clear();unresolved.value={};invalidProtection.value={};volatileUnresolved={};volatileLegacy={};volatileBaseline={};observed={};writers={};cacheTail=Promise.resolve()
    for (const controller of requests) controller.abort()
    requests.clear()
    for (const controller of lockRequests) controller.abort()
    lockRequests.clear()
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
  function same(token: number) { return token === generation && ownerSession === getSessionGeneration() && owner === getSession()?.user.id }
  // The lock covers the request and its acknowledgement. Local edits can
  // still reach IndexedDB immediately while another tab owns the lock.
  async function coordinated(token: number, work: () => Promise<void>) {
    const run = async () => { if (same(token)) await work() }
    if (!navigator.locks) { await run(); return }
    const controller = new AbortController()
    lockRequests.add(controller)
    let timer: ReturnType<typeof setTimeout> | undefined
    try {
      const timeout = new Promise<never>((_, reject) => {
        controller.signal.addEventListener('abort', () => reject(controller.signal.reason), { once: true })
        timer = setTimeout(() => controller.abort(new RequestDeadlineError()), 15_000)
      })
      await Promise.race([navigator.locks.request('ylreader-reader-settings:' + owner, {signal: controller.signal}, async () => {
        clearTimeout(timer)
        if (!controller.signal.aborted) await run()
      }), timeout])
    } finally { clearTimeout(timer); lockRequests.delete(controller) }
  }
  let confirmed: string | undefined
  function refresh(token: number) {
    return coordinated(token, async () => {
      const row = await readPreferences(owner!).catch(() => undefined)
      if (!same(token)) return
      const protectedAtStart=flightFields(row)
      const remote = await ownedRequest(signal => api.settings(signal))
      if (same(token)) await cache(token, remote, row?.confirmed,undefined,undefined,protectedAtStart)
    })
  }
  type FlightChange = {id:string; rejected?:Ack}
  function cache(token:number,remote?:Model<'Settings'>,expected?:string,ack?:Ack,flight?:FlightChange,readProtected?:Set<Key>) {
    const operation=async()=>{
      const id=owner;if(!id||!same(token))return
      const matches=(a:Ack|undefined,k:Key,p:PreferencePatch,w:Writers)=>Boolean(a&&p[k]===a.sent[k]&&w[k]===a.writers[k]&&Object.hasOwn(a.sent,k))
      const matching=(k:Key,p:PreferencePatch,w:Writers)=>matches(ack,k,p,w)
      const recovering=[...uncached]
      let attempted:{p:PreferencePatch;w:Writers;v:ReaderPreferences;stale:boolean;unverified:boolean;markers:Writers;quarantined:Set<Key>;legacy:PreferencePatch;baseline:PreferencePatch}|undefined
      const project=(base:ReaderPreferences,p:PreferencePatch)=>parsePreferences({'reader.theme':base.theme,'reader.font_size':base.fontSize,...p})
      try{
        const result=await db.transaction('rw',[db.preferences,db.preferenceProtections],async()=>{
          const row=await readPreferences(id);if(!same(token))return
          const inFlight=activeFlights(row)
          const completionMetadata={...inFlight}
          const quarantineBaseline:PreferencePatch={},explicit=new Set<Key>()
          const p:PreferencePatch={...row?.pending},w=effectiveWriters(row),risk={...row?.overlapRisk},markers=unresolvedFor(row),quarantined=new Set<Key>(),legacy:PreferencePatch={}
          const raw:PreferencePatch={...row?.confirmedIntent},confirmedWriters:Writers={...row?.confirmedWriters},confirmedUserIntent:PreferencePatch={...row?.confirmedUserIntent}
          let base=row?.values??values.value, accepted=false, stale=false,unverified=false
          // A failed split/projection transaction leaves the acknowledged
          // cloud snapshot in memory alongside exactly the quarantined writer.
          // Use it only while that same writer is still identified; a later
          // authoritative GET may replace the snapshot, not the guarded intent.
          for(const k of keys)if(markers[k]&&markers[k]===volatileUnresolved[k]&&Object.hasOwn(volatileBaseline,k)){
            Object.assign(raw,{[k]:volatileBaseline[k]});base=project(base,{[k]:volatileBaseline[k]});Object.assign(quarantineBaseline,{[k]:volatileBaseline[k]});accepted=true
          }
          const settle=(sent:Ack,success:boolean,requestId?:string)=>{
            const completing=requestId?(inFlight[requestId]??completionMetadata[requestId]):undefined
            if(requestId)delete inFlight[requestId]
            // A full PATCH response is not a fresh read of unrelated fields.
            // Acknowledge ONLY the original submitted intent whose writer still
            // owns that field. Preserve raw null rather than its display default.
            for(const k of Object.keys(sent.sent) as Key[]){
              const fallback=sent.localOnly?.[k]
              const newer=fallback&&changedWriter(row,k,fallback,sent.writers[k])
              const owns=matches(success?sent:undefined,k,p,w)
              // A known unresolved pending writer is never acknowledged,
              // replaced or activated by any ordinary/late receipt.
              // A real explicit edit carries the exact marker it superseded
              // even if its own registration failed and only HTTP was sent.
              const resolves=blocked(k,w[k],markers)&&sent.resolves?.[k]===markers[k]&&sent.writers[k]!==markers[k]
              if(blocked(k,w[k],markers)&&!resolves)continue
              // If even the edit's baseline read was unavailable, a different
              // recovered pending writer is real but its relative order is
              // unknowable. Do not automatically undo the accepted cloud edit.
              if(success&&fallback&&!fallback.known&&newer&&!owns&&!resolves){
                if(!w[k])Object.assign(legacy,{[k]:p[k]})
                const writer=w[k]??=crypto.randomUUID();markers[k]=writer;quarantined.add(k);Object.assign(quarantineBaseline,{[k]:sent.sent[k]})
                // This response confirms the value at actual commit time,
                // not relative user writer order. Do not mark the unknown
                // shared writer as confirmed or expose its old pending value.
                Object.assign(raw,{[k]:sent.sent[k]});base=project(base,{[k]:sent.sent[k]});accepted=true;stale=true;continue
              }
              // A successful local-only request was not registered in IndexedDB.
              // An unchanged historical confirmation is not a newer user edit.
              if(success&&(owns||fallback&&!newer||resolves)){
                explicit.add(k)
                Object.assign(raw,{[k]:sent.sent[k]});Object.assign(confirmedUserIntent,{[k]:sent.sent[k]});confirmedWriters[k]=sent.writers[k]
                base=project(base,{[k]:sent.sent[k]});accepted=true
                // A field risk is produced when a differing older intent
                // acknowledges while a newer intent remains pending. Only a
                // request actually dispatched AFTER seeing that exact risk
                // token can settle it. This also covers unregistered sends.
                const currentRisk=risk[k],writer=sent.writers[k]
                const seen=sent.seenRisk?.[k]??completing?.seenRisk?.[k]
                const olderSettled=Boolean(fallback&&sent.earlierInFlight?.[k]&&
                  row?.confirmedWriters?.[k]===sent.earlierInFlight[k]&&row?.confirmedUserIntent?.[k]!==sent.sent[k])
                if(writer&&(olderSettled||currentRisk&&currentRisk.writer===writer&&seen!==currentRisk.token)){
                  if(olderSettled)risk[k]={writer,token:crypto.randomUUID()}
                  Object.assign(p,{[k]:sent.sent[k]});w[k]=writer;stale=true
                }else{delete p[k];delete w[k];delete risk[k]}
              }else if(fallback&&(!newer||resolves)){
                // Transport failure after a local-only write leaves its exact
                // intent pending; never synthesize a reversal from an old raw.
                if(!Object.hasOwn(p,k)||p[k]!==sent.sent[k]){
                  Object.assign(p,{[k]:sent.sent[k]});w[k]=sent.writers[k]
                }
              }else if(!Object.hasOwn(p,k)){
                // A GET of an unregistered old commit can change display/raw
                // snapshot while its local-only ACK is held. Keep the last
                // explicit shared writer/value pair separate from that read.
                const hasUserIntent=Boolean(fallback&&newer&&confirmedWriters[k]&&Object.hasOwn(confirmedUserIntent,k))
                const wanted=hasUserIntent?confirmedUserIntent:raw
                if(Object.hasOwn(wanted,k)){
                  if(wanted[k]!==sent.sent[k]){
                    Object.assign(p,{[k]:wanted[k]})
                    w[k]=confirmedWriters[k]??crypto.randomUUID();stale=true
                  }
                }else{unverified=true;stale=true}
              }else if(p[k]!==sent.sent[k]){
                // Mark the pending writer even if registration of its own
                // network request failed. A not-yet-dispatched writer sees this
                // token when eventually registering, avoiding a redundant repair.
                const writer=w[k]??=crypto.randomUUID()
                risk[k]={writer,token:crypto.randomUUID()};stale=true
              }
            }
          }
          // Only the most recent receipt per field is retained. Settle it
          // once local storage recovers; a newer success from this same tab
          // supersedes the older receipt, but its registered marker can be
          // safely retired. Neither observation nor a failed cache writes HTTP.
          for(const [k,r] of recovering){
            for(const registeredId of r.registeredIds)delete inFlight[registeredId]
            if(!ack||!Object.hasOwn(ack.sent,k))settle(r.ack,true,r.id)
          }
          const sent=ack??flight?.rejected
          if(sent)settle(sent,Boolean(ack),flight?.id)
          else if(remote&&row?.confirmed===expected){
            // A GET begun or completed while a field has a live write cannot
            // establish its intended value (commit and ACK may be separated).
            const protectedNow=flightFields(row)
            const parsed=parsePreferences(remote)
            const snapshot:PreferencePatch={'reader.theme':Object.hasOwn(remote,'reader.theme')&&remote['reader.theme']!==null?parsed.theme:null,
              'reader.font_size':Object.hasOwn(remote,'reader.font_size')&&remote['reader.font_size']!==null?parsed.fontSize:null}
            for(const k of keys)if(!readProtected?.has(k)&&!protectedNow.has(k)){
              // A server read updates the display snapshot, not the identity
              // of the most recent explicitly submitted local user intent.
              Object.assign(raw,{[k]:snapshot[k]});base=project(base,{[k]:snapshot[k]});accepted=true
            }
          }
          const processed=[...staged]
          for(const [k,x] of processed){
            if(!matching(k,{[k]:x.value},{[k]:x.writer})&&!recovering.some(([,r])=>matches(r.ack,k,{[k]:x.value},{[k]:x.writer}))&&
                !(x.failed&&changedWriter(row,k,x.basis,x.writer))){
              Object.assign(p,{[k]:x.value});w[k]=x.writer;explicit.add(k)
            }
          }
          for(const k of Object.keys(p) as Key[])w[k]??=crypto.randomUUID()
          for(const k of keys){
            if(risk[k]&&(!Object.hasOwn(p,k)||risk[k]?.writer!==w[k]))delete risk[k]
            if(markers[k]&&(!Object.hasOwn(p,k)||markers[k]!==w[k]))delete markers[k]
          }
          const v=project(base,p),version=accepted?crypto.randomUUID():row?.confirmed
          attempted={p,w,v,stale,unverified,markers,quarantined,legacy,baseline:quarantineBaseline}
          const persisted=await writePreferences({owner:id,values:v,pending:p,pendingWriters:w,confirmed:version,confirmedIntent:raw,confirmedWriters,confirmedUserIntent,overlapRisk:risk,inFlight,unresolved:markers},row,quarantineBaseline,explicit)
          return {p,w,v,processed,version,stale,unverified,markers,invalid:persisted.invalidProtection??{},outstanding:Object.keys(inFlight).length>0,row:persisted}
        })
        if(!result||!same(token))return
        confirmed=result.version;outstanding.value=result.outstanding;localWriteFailed=false;unresolved.value=result.markers;invalidProtection.value=result.invalid;volatileUnresolved={};volatileLegacy={};volatileBaseline={};remember(result.row)
        for(const [k,r] of recovering)if(uncached.get(k)===r)uncached.delete(k)
        for(const [k,x] of result.processed)if(staged.get(k)?.writer===x.writer)staged.delete(k)
        for(const [k,x] of staged){Object.assign(result.p,{[k]:x.value});result.w[k]=x.writer}
        pending.value=result.p;writers=result.w;values.value=project(result.v,result.p);cacheError.value=''
        if(result.unverified)syncError.value='另一个标签页的云端结果未确认，请重新读取设置'
        return result.stale
      }catch{
        if(!same(token))return
        localWriteFailed=true
        if(attempted){
          for(const k of attempted.quarantined){
            // Already classified this ACK as ambiguous. Retain only its exact
            // writer guard for persistence retry, never replay the ACK later
            // against a different writer that may have resolved the conflict.
            if(attempted.markers[k]){
              volatileUnresolved[k]=attempted.markers[k]
              if(Object.hasOwn(attempted.legacy,k))Object.assign(volatileLegacy,{[k]:attempted.legacy[k]})
              if(Object.hasOwn(attempted.baseline,k))Object.assign(volatileBaseline,{[k]:attempted.baseline[k]})
            }
            uncached.delete(k)
          }
          unresolved.value={...attempted.markers,...volatileUnresolved}
        }
        for(const x of staged.values())x.failed=true
        const next={...pending.value}
        for(const k of Object.keys(next) as Key[])if(matching(k,next,writers)){delete next[k];delete writers[k];staged.delete(k)}
        // If the read/transaction already exposed contradictory writer
        // evidence but its final put failed, retain that known uncertain
        // latest intent in memory. A successful HTTP response is not proof
        // that it is the final server state.
        if(ack&&attempted?.stale){
          for(const k of Object.keys(next) as Key[])delete next[k]
          Object.assign(next,attempted.p);writers={...attempted.w}
          for(const [k,x] of staged){Object.assign(next,{[k]:x.value});writers[k]=x.writer}
          if(attempted.unverified)syncError.value='云端设置仍待核对，请重新读取设置'
        }
        pending.value=next
        if(ack){
          for(const k of Object.keys(ack.sent) as Key[]){
            if(attempted?.quarantined.has(k))continue
            const previous=uncached.get(k),registeredIds=[...previous?.registeredIds??[]]
            if(!ack.localOnly&&flight?.id&&!registeredIds.includes(flight.id))registeredIds.push(flight.id)
            uncached.set(k,{ack:{sent:{[k]:ack.sent[k]},writers:{[k]:ack.writers[k]},localOnly:ack.localOnly&&{[k]:ack.localOnly[k]},seenRisk:ack.seenRisk&&{[k]:ack.seenRisk[k]},earlierInFlight:ack.earlierInFlight&&{[k]:ack.earlierInFlight[k]},resolves:ack.resolves&&{[k]:ack.resolves[k]}},id:flight?.id,registeredIds})
          }
          values.value=project(project(values.value,ack.sent),next)
        }
        else if(remote){
          const safe={...remote}
          for(const k of readProtected??[]){safe[k]=k==='reader.theme'?values.value.theme:values.value.fontSize}
          values.value=parsePreferences({...safe,...next})
        }
        cacheError.value='本机设置缓存不可用，请保持联网并重试同步'
        return attempted?.stale
      }
    }
    const queued=cacheTail.then(operation,operation);cacheTail=queued.then(()=>undefined);return queued
  }
  async function localOnlyPatch(token:number):Promise<Ack|undefined>{
    const sent={...pending.value},sentWriters={...writers},localOnly:Partial<Record<Key,Basis>>={},seenRisk:Writers={},earlierInFlight:Writers={},resolves:Writers={}
    for(const k of Object.keys(sent) as Key[]){
      const x=staged.get(k)
      localOnly[k]=x&&x.writer===sentWriters[k]?x.basis:observed[k]??{}
      if(x?.writer===sentWriters[k]&&x?.resolves)resolves[k]=x.resolves
    }
    // A put can fail while reads remain available. Capture only the actual
    // risk and known older in-flight writers seen immediately before dispatch.
    // This is not a replacement for the original edit's comparison basis.
    let current:CachedPreferences|undefined,readable=true
    try{current=await readPreferences(owner!)}catch{readable=false}
    if(!same(token))return
    const active=activeFlights(current),markers=unresolvedFor(current)
    for(const k of Object.keys(sent) as Key[]){
      const marker=markers[k]??volatileUnresolved[k]??unresolved.value[k]
      if(marker&&!(resolves[k]===marker&&sentWriters[k]!==marker)){
        delete sent[k];delete sentWriters[k];delete localOnly[k];delete resolves[k]
      }
    }
    if(!Object.keys(sent).length)return
    for(const k of Object.keys(sent) as Key[]){
      const marker=current?.overlapRisk?.[k],old=localOnly[k]?.pendingWriter
      if(marker&&marker.writer===sentWriters[k])seenRisk[k]=marker.token
      if(old&&old!==sentWriters[k]&&(!readable||Object.values(active).some(f=>f.writers[k]===old)))earlierInFlight[k]=old
    }
    return {sent,writers:sentWriters,localOnly,seenRisk,earlierInFlight,resolves}
  }
  async function claimPatch(token:number,requestId:string):Promise<Ack|undefined>{
    const id=owner
    if(!id||!same(token))return
    if(localWriteFailed&&dirty.value)return localOnlyPatch(token)
    try{
      return await db.transaction('rw',[db.preferences,db.preferenceProtections],async()=>{
        const row=await readPreferences(id);if(!row||!same(token))return
        const inFlight=activeFlights(row),sent:PreferencePatch={},claimed:Writers={},seenRisk:Writers={},markers=unresolvedFor(row),effective=effectiveWriters(row)
        for(const k of Object.keys(row.pending) as Key[]){
          const writer=effective[k]
          // A new user edit gets a new writer; the same pending edit must not
          // be sent again just because another tab initialized or reread.
          if(blocked(k,writer,markers)||writer&&Object.values(inFlight).some(f=>f.writers?.[k]===writer))continue
          Object.assign(sent,{[k]:row.pending[k]});claimed[k]=writer
          const marker=row.overlapRisk?.[k];if(marker&&marker.writer===writer)seenRisk[k]=marker.token
        }
        if(!Object.keys(sent).length)return
        inFlight[requestId]={fields:sent,writers:claimed,seenRisk,expiresAt:Date.now()+30_000}
        const {protection,invalidProtection:invalid,...logical}=row
        await writePreferences({...logical,inFlight},row)
        return {sent,writers:claimed,seenRisk}
      })
    }catch{
      if(!same(token))return
      cacheError.value='本机设置缓存不可用，请保持联网并重试同步'
      // Retain the existing online-only fallback when local persistence fails.
      return dirty.value?localOnlyPatch(token):undefined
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
        await coordinated(token, async () => {
          await cache(token)
          let staleReplies = 0, sends = 0
          while (same(token) && actionable.value) {
            if (++sends > 4) { syncError.value='设置仍在变化，本机设置已保留，请重试同步'; return }
            const requestId=crypto.randomUUID(),expected=confirmed
            const submitted=await claimPatch(token,requestId)
            if(!same(token))return
            if(!submitted){await cache(token);return}
            let result:Model<'Settings'>
            try{result=await ownedRequest(signal=>api.patchSettings(submitted.sent,signal))}
            catch(e){if(same(token))await cache(token,undefined,undefined,undefined,{id:requestId,rejected:submitted});throw e}
            if(!same(token))return
            const stale=await cache(token,result,expected,submitted,{id:requestId})
            if(syncError.value)return
            if (stale && ++staleReplies >= 2 && dirty.value) {
              syncError.value = '另一标签页的设置仍在变化，本机设置已保留，请重试同步'
              return
            }
          }
        })
      } catch (e) { if (same(token)) report(e) }
      finally { if (same(token)) { saving.value = false; task = undefined; if(!observation)observe(token) } }
    })()
    return task
  }
  function initialize(userId: string): Promise<void> {
    if (owner === userId && initial) return initial
    const carry=owner===userId?volatileUnresolved:{},carryLegacy=owner===userId?volatileLegacy:{},carryBaseline=owner===userId?volatileBaseline:{}
    reset(); volatileUnresolved=carry;volatileLegacy=carryLegacy;volatileBaseline=carryBaseline;unresolved.value={...carry};owner = userId; ownerSession=getSessionGeneration(); const token = generation; loading.value = true
    if (same(token)) {
      try { useScroll.value = localStorage.getItem(themeKey(userId)) === 'scroll' } catch { /* Existing theme still works. */ }
    }
    initial = (async () => {
      try {
        const local = await readPreferences(userId).catch(() => undefined)
        if (!same(token)) return
        if (local) {
          const cached = parsePreferences({ 'reader.theme': local.values?.theme, 'reader.font_size': local.values?.fontSize })
          values.value = cached;outstanding.value=flightFields(local).size>0;remember(local)
          const patch: PreferencePatch = {}
          if (local.pending?.['reader.theme'] === null || local.pending?.['reader.theme'] === cached.theme) patch['reader.theme'] = local.pending['reader.theme']
          if (local.pending?.['reader.font_size'] === null || local.pending?.['reader.font_size'] === cached.fontSize) patch['reader.font_size'] = local.pending['reader.font_size']
          pending.value = patch;writers=effectiveWriters(local);unresolved.value=unresolvedFor(local);invalidProtection.value=local.invalidProtection??{}
        }
        await refresh(token)
      } catch (e) { if (same(token)) report(e) }
      finally { if (same(token)) { loading.value = false; if(!observation)observe(token) } }
      if (same(token) && actionable.value && !syncError.value) await sync()
    })()
    return initial
  }
  function update(patch: PreferencePatch) {
    if (loading.value || !owner || !same(generation)) return
    for(const k of Object.keys(patch) as Key[]){const writer=crypto.randomUUID();staged.set(k,{value:patch[k],writer,basis:observed[k]??{},resolves:unresolved.value[k]??volatileUnresolved[k]});writers[k]=writer}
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
    if (!owner || !same(token) || loading.value || saving.value || actionable.value) return
    loading.value = true
    try {
      await refresh(token)
      if (same(token)) syncError.value = ''
    } catch (e) { if (same(token)) report(e) }
    finally { if (same(token)) { loading.value = false; if(!observation)observe(token) } }
  }
  async function retry() { if (actionable.value) await sync(); else await reload() }
  function sessionChanged() {
    if (!owner) return
    if (getSession()?.user.id !== owner) reset()
    else if (ownerSession !== getSessionGeneration()) {
      // Retain local intent but cancel old session work. No unsolicited network
      // or cache write is started during the session-change notification.
      generation++; stopObservation(); ownerSession=getSessionGeneration(); confirmed=undefined
      for(const controller of requests)controller.abort()
      for(const controller of lockRequests)controller.abort()
      requests.clear();lockRequests.clear()
      initial=undefined;task=undefined;cacheTail=Promise.resolve();localWriteFailed=false;uncached.clear()
      loading.value=false;saving.value=false;syncError.value='会话已更新，阅读设置待重新核对'
    }
  }
  function online() { if (dirty.value || syncError.value) void retry() }
  sessionEvents.addEventListener('change', sessionChanged); window.addEventListener('online', online)
  onScopeDispose(() => { reset(); sessionEvents.removeEventListener('change', sessionChanged); window.removeEventListener('online', online) })
  return { theme, fontSize, loading, saving, dirty, error, saveStatus, initialize, sync, retry, reload, setTheme, setFont, changeFont, restoreDefaults }
})
