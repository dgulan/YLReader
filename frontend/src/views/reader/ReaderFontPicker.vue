<script setup lang="ts">
import type { useReaderDeviceAppearance } from '@/stores/readerDeviceAppearance'
const props = defineProps<{ appearance: ReturnType<typeof useReaderDeviceAppearance>; disabled?: boolean }>()
function pick(event: Event) {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  void props.appearance.importFont(file)
}
</script>
<template>
  <div class="reader-font-options">
    <label>正文字体
      <select aria-label="正文字体" :value="appearance.choice.value" :disabled="disabled || appearance.busy.value" @change="appearance.select(($event.target as HTMLSelectElement).value)">
        <option value="system">设备系统字体</option>
        <option value="serif">宋体风格</option>
        <option v-if="appearance.custom.value" value="custom">本机自定义字体</option>
      </select>
    </label>
    <label>导入自定义字体（仅本机，≤ 2 MiB）
      <input type="file" accept=".ttf,.otf,.woff,.woff2" aria-label="导入自定义字体" :disabled="disabled || appearance.busy.value" @change="pick" />
    </label>
    <button v-if="appearance.custom.value" type="button" :disabled="disabled || appearance.busy.value" @click="appearance.remove">移除自定义字体</button>
    <p aria-label="字体预览" :style="{ fontFamily: appearance.family.value }">山间来信：翻开书页，让文字按照你喜欢的方式呈现。</p>
    <p v-if="appearance.error.value" role="status">{{ appearance.error.value }}</p>
  </div>
</template>
<style scoped>
.reader-font-options { display: grid; align-items: start; gap: 8px; min-width: 0; }
.reader-font-options input { display: block; max-width: 100%; }
.reader-font-options p { margin: 0; }
</style>
