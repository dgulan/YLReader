<script setup lang="ts">
import { computed, onMounted, onScopeDispose, ref } from 'vue'
import { errorText, getSessionGeneration, listDevices, revokeDevice, sessionEvents, sessionSnapshot } from '@/api/client'
type Device = Awaited<ReturnType<typeof listDevices>>[number]
const devices=ref<Device[]>([]), busy=ref(false), error=ref(''), more=ref(false)
const device=ref(sessionSnapshot().device), askAll=ref(false)
let disposed=false
const onChange=()=>{devices.value=[];device.value=sessionSnapshot().device;more.value=false;askAll.value=false}
sessionEvents.addEventListener('change',onChange)
onScopeDispose(()=>{disposed=true; sessionEvents.removeEventListener('change',onChange)})
const active=computed(()=>device.value)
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
  <main>
    <h1>登录设备</h1>
    <p>这里只列出你的有效会话。撤销后，该设备的新请求会被拒绝。</p>
    <p v-if="error" role="alert">{{ error }}</p>
    <button type="button" :disabled="busy" @click="load()">刷新</button>
    <ul>
      <li v-for="d in devices" :key="d.id">
        {{ d.id===active ? '当前设备' : '其他设备' }} · {{ d.persistent?'保持登录':'临时会话' }} · 到期 {{ new Date(d.expires_at).toLocaleString() }}
        <button type="button" :disabled="busy" @click="revoke(d.id)">撤销</button>
      </li>
    </ul>
    <button v-if="more" type="button" :disabled="busy" @click="load(true)">加载下一页</button>
    <button v-if="!askAll" type="button" :disabled="busy" @click="askAll=true">退出所有设备</button>
    <button v-else type="button" :disabled="busy" @click="revoke()">确认退出所有设备</button>
  </main>
</template>
