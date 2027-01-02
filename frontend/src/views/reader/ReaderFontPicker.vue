<script setup lang="ts">
import { ref } from 'vue'
import type { useReaderDeviceAppearance } from '@/stores/readerDeviceAppearance'
import { DEVICE_FONT_LIMIT } from '@/stores/readerDeviceAppearance'
const props = defineProps<{ appearance: ReturnType<typeof useReaderDeviceAppearance>; disabled?: boolean }>()
const picker = ref<HTMLInputElement>()
function pick(event: Event) {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  void props.appearance.importFont(file)
}
</script>
<template>
  <div class="reader-font-options">
    <label class="reader-font-choice"><span>正文字体</span>
      <select aria-label="正文字体" :value="appearance.choice.value" :disabled="disabled || appearance.busy.value" @change="appearance.select(($event.target as HTMLSelectElement).value)">
        <option value="system">设备系统字体</option>
        <option value="serif">宋体风格</option>
        <option v-if="appearance.custom.value" value="custom">本机自定义字体</option>
      </select>
    </label>
    <div class="reader-font-actions">
      <input ref="picker" type="file" accept=".ttf,.otf,.woff,.woff2" aria-label="导入自定义字体" :disabled="disabled || appearance.busy.value" hidden @change="pick" />
      <button type="button" :disabled="disabled || appearance.busy.value" @click="picker?.click()">{{ appearance.custom.value ? '替换本机字体' : '导入本机字体' }}</button>
      <button v-if="appearance.custom.value" type="button" :disabled="disabled || appearance.busy.value" @click="appearance.remove">移除自定义字体</button>
    </div>
    <p class="reader-font-help">仅存本机，可保留一款。支持 TTF、OTF、WOFF、WOFF2，最多 {{ DEVICE_FONT_LIMIT / (1024 * 1024) }} MiB。</p>
    <p class="reader-font-preview" aria-label="字体预览" :style="{ fontFamily: appearance.family.value }">山间来信：翻开书页，让文字按照你喜欢的方式呈现。</p>
    <p v-if="appearance.error.value" role="status">{{ appearance.error.value }}</p>
    <p v-else-if="appearance.busy.value" role="status">正在处理本机字体…</p>
  </div>
</template>
<style scoped>
.reader-font-options { display: grid; align-items: start; gap: 6px; min-width: 0; }
.reader-font-choice { display: flex; flex-wrap: wrap; gap: 6px; justify-content: space-between; align-items: center; }
.reader-font-actions { display: flex; flex-wrap: wrap; gap: 6px; }
.reader-font-options button, .reader-font-options select { box-sizing: border-box; min-height: 34px; min-width: 0; max-width: 100%; font-size: 13px; }
.reader-font-options select { min-height: 36px; font-size: 16px; }
.reader-font-options p { margin: 0; overflow-wrap: anywhere; }
.reader-font-help { font-size: 12px; opacity: 1; }
.reader-font-preview { padding: 6px 8px; border-radius: 8px; background: #8881; font-size: 13px; }
@media (max-width: 650px), (pointer: coarse) {
  .reader-font-options button, .reader-font-options select { min-width: 44px; min-height: 44px; }
}
</style>
