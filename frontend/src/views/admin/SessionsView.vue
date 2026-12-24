<script setup lang="ts">
import { computed, onMounted, onScopeDispose, ref, inject } from 'vue'
import { routerKey } from 'vue-router'
import { errorText, getSessionGeneration, listDevices, revokeDevice, sessionEvents, sessionSnapshot } from '@/api/client'
const router = inject(routerKey, null)
function goSettings(event: MouseEvent) {
  if (!router || event.defaultPrevented || event.button !== 0 || event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return
  event.preventDefault()
  void router.push('/settings')
}
type Device = Awaited<ReturnType<typeof listDevices>>[number]
const devices=ref<Device[]>([]), busy=ref(false), error=ref(''), more=ref(false)
const device=ref(sessionSnapshot().device), askAll=ref(false)
let disposed=false
const onChange=()=>{devices.value=[];device.value=sessionSnapshot().device;more.value=false;askAll.value=false}
sessionEvents.addEventListener('change',onChange)
onScopeDispose(()=>{disposed=true; sessionEvents.removeEventListener('change',onChange)})
const active=computed(()=>device.value)
const dateTime=new Intl.DateTimeFormat('zh-CN', {
  year:'numeric', month:'2-digit', day:'2-digit', hour:'2-digit', minute:'2-digit', second:'2-digit', hourCycle:'h23',
})
function expiry(value:string) {
  const timestamp=Date.parse(value)
  return Number.isFinite(timestamp) ? dateTime.format(timestamp) : '时间不可用'
}
async function load(next=false){
  if(busy.value || disposed) return
  const g=getSessionGeneration()
  busy.value=true;error.value=''
  try {
    const rows=await listDevices(next?devices.value.at(-1)?.id:undefined)
    if(disposed||g!==getSessionGeneration())return
    devices.value=next?[...devices.value,...rows]:rows
    more.value=rows.length===100
  }catch(e){ if(!disposed && g===getSessionGeneration())error.value=errorText(e) }
  finally{busy.value=false}
}
async function revoke(id?:string) {
  if(busy.value||disposed)return
  const generation=getSessionGeneration()
  busy.value=true;error.value=''
  try { await revokeDevice(id); if(!disposed && generation===getSessionGeneration() && id) devices.value=devices.value.filter(s=>s.id!==id) }
  catch(e){ if(!disposed && generation===getSessionGeneration())error.value=errorText(e) }
  finally{ busy.value=false; askAll.value=false }
}
onMounted(()=>void load())
</script>
<template>
  <main class="page-width settings-density sessions-page">
    <a href="/settings" class="muted back-link" @click="goSettings">← 阅读设置</a>
    <h1>登录设备</h1>
    <section class="surface" aria-label="登录设备列表">
      <p class="device-help muted">撤销设备后，该设备需要重新登录。</p>
      <p v-if="error" role="alert">{{ error }}</p>
      <ul v-if="devices.length" class="device-list">
        <li v-for="d in devices" :key="d.id">
          <div class="device-row-info">
            <div class="device-kind"><strong>{{ d.id===active ? '当前设备' : '其他设备' }}</strong><span>{{ d.persistent?'保持登录':'临时会话' }}</span></div>
            <time :datetime="d.expires_at" class="device-expiry">到期 {{ expiry(d.expires_at) }}</time>
          </div>
          <button class="danger-action" type="button" :disabled="busy" :aria-label="d.id===active ? '撤销当前设备' : '撤销此设备'" @click="revoke(d.id)">撤销</button>
        </li>
      </ul>
      <p v-else-if="busy" role="status">正在读取登录设备…</p>
      <p v-else-if="!error" role="status">暂无可显示的登录设备</p>
      <div class="device-actions">
        <button type="button" :disabled="busy" @click="load()">刷新</button>
        <button v-if="more" type="button" :disabled="busy" @click="load(true)">加载下一页</button>
        <button v-if="!askAll" class="danger-action" type="button" :disabled="busy" @click="askAll=true">退出所有设备</button>
        <template v-else>
          <button class="danger-action" type="button" :disabled="busy" @click="revoke()">确认退出所有设备</button>
          <button type="button" :disabled="busy" @click="askAll=false">取消</button>
        </template>
      </div>
    </section>
  </main>
</template>

<style scoped>
.sessions-page .device-help { margin-block: 0 4px; }
.sessions-page .device-list { list-style: none; padding: 0; margin-block: 0 8px; }
.device-list li { display: grid; grid-template-columns: minmax(0,1fr) auto; align-items: center; gap: 8px; border-block-end: 1px solid #e0e3d9; padding-block: 1px; }
.device-list li:last-child { border-block-end: 0; }
.device-row-info, .device-kind { display: flex; flex-wrap: wrap; align-items: baseline; }
.device-row-info { gap: 0 12px; line-height: 1.25; }
.device-kind { gap: 0 8px; }
.device-kind span, .device-expiry { font-size: .875rem; color: #576459; }
.device-expiry { font-variant-numeric: tabular-nums; }
.device-actions { display: flex; flex-wrap: wrap; gap: 8px; }
.sessions-page button { min-height: var(--settings-control); max-width: 100%; padding: 6px 12px; border: 1px solid #d6dcd3; border-radius: 6px; background: #edf1ec; color: #24382f; cursor: pointer; }
.sessions-page .danger-action { color: #a44233; }
.sessions-page button:disabled { opacity: .45; cursor: default; }
.sessions-page :is(button,a):focus-visible { outline: 2px solid #315d4d; outline-offset: 2px; }
@media (max-width: 550px) { .device-row-info { display: grid; gap: 2px; } }
</style>
