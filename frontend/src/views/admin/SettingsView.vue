<script setup lang="ts">
import 'element-plus/dist/index.css'
import { onMounted } from 'vue'
import { ElAlert, ElButton, ElForm, ElFormItem, ElInputNumber, ElOption, ElSelect, ElMessageBox } from 'element-plus'
import { useReaderDeviceAppearance } from '@/stores/readerDeviceAppearance'
import ReaderFontPicker from '@/views/reader/ReaderFontPicker.vue'
import { scrollPalette, useReaderConfig } from '@/stores/readerConfig'
import { useAccountProfile } from './settingsProfile'
const config = useReaderConfig()
const fontAppearance = useReaderDeviceAppearance()
const account = useAccountProfile({reloadOnSessionChange:true})
// Element Plus emits update:modelValue for both the native input and its
// later change/blur. Remember just this interaction, not the last saved value.
// A fresh native edit (even selecting the same value), or a peer changing the
// model while the draft is open, must remain an explicit user intent.
let fontEdit: { submitted?: number } | undefined
function beginFontInput(event: Event) {
  if (!(event.target instanceof HTMLInputElement)) return
  fontEdit = {}
  const value = event.target.valueAsNumber
  // Element Plus can omit its model event for an unchanged native value.
  // A genuine new selection must still resolve an unresolved same-value intent.
  if (Number.isInteger(value) && value >= 14 && value <= 32 && value === config.fontSize) {
    fontEdit.submitted = value
    config.setFont(value)
  }
}
function beginFontControl(event: MouseEvent | KeyboardEvent) {
  if (event instanceof KeyboardEvent && (event.key === 'ArrowUp' || event.key === 'ArrowDown') ||
      event.target instanceof Element && event.target.closest('[role="button"]')) fontEdit = {}
}
function updateFont(value: number | undefined | null) {
  if (value == null) return
  if (fontEdit?.submitted === value && config.fontSize === value) return
  if (fontEdit) fontEdit.submitted = value
  config.setFont(value)
}
function formatTime(raw?: string | null) {
  if (!raw) return '—'
  const d = new Date(raw)
  return Number.isNaN(d.getTime()) ? raw : d.toLocaleString('zh-CN')
}
onMounted(() => { void account.load() })
async function reset() { try { await ElMessageBox.confirm('恢复默认主题和字号？其他设置保持原样。', '恢复阅读默认设置', { confirmButtonText: '恢复默认', cancelButtonText: '取消', type: 'warning' }); config.restoreDefaults() } catch { /* Canceled. */ } }
</script>
<template>
  <main class="page-width settings-density settings-home">
    <div class="page-heading"><div><h1>设置</h1></div></div>
    <section class="surface account-security" aria-labelledby="account-security-heading">
      <h2 id="account-security-heading">账号与安全</h2>
      <div class="button-row">
        <RouterLink class="security-link" to="/settings/accounts">修改账号与密码</RouterLink>
        <RouterLink class="security-link" to="/settings/sessions">登录设备管理</RouterLink>
        <RouterLink v-if="account.profile.value?.role === 'admin'" class="security-link" to="/settings/accounts#ordinary-accounts">普通账号管理</RouterLink>
      </div>
    </section>
    <section class="surface settings-tools" aria-labelledby="settings-tools-heading"><h2 id="settings-tools-heading">书源与规则</h2><div class="button-row"><RouterLink class="security-link" to="/admin">管理书源</RouterLink><RouterLink class="security-link" to="/settings/replace-rules">替换净化规则</RouterLink></div></section>
    <section class="surface account-summary" aria-label="当前账户信息">
      <div class="section-heading"><h2>当前账户</h2><ElButton :loading="account.loading.value" @click="account.load">刷新账户信息</ElButton></div>
      <ElAlert v-if="account.error.value" :title="account.error.value" type="warning" :closable="false" />
      <dl v-if="account.profile.value" class="account-facts">
        <div><dt>用户名</dt><dd>{{ account.profile.value.username }}</dd></div>
        <div><dt>显示名</dt><dd>{{ account.profile.value.display_name || '—' }}</dd></div>
        <div><dt>角色</dt><dd>{{ account.profile.value.role === 'admin' ? '管理员' : '普通用户' }}</dd></div>
        <div><dt>创建时间</dt><dd>{{ formatTime(account.profile.value.created_at) }}</dd></div>
        <div><dt>最近登录</dt><dd>{{ formatTime(account.profile.value.last_login_at) }}</dd></div>
      </dl>
      <p v-else-if="account.loading.value" class="muted">正在读取账户信息…</p>
    </section>
    <ElAlert v-if="config.error" :title="config.error" type="warning" :closable="false" />
    <section class="surface"><div class="section-heading"><h2>阅读外观</h2><ElButton :disabled="config.loading || config.saving || config.dirty" @click="config.reload">重新读取设置</ElButton></div>
      <p class="muted">主题和字号按账号同步，书卷主题和导入字体仅保存在本机。</p><ElForm class="appearance-controls" label-position="top" :disabled="config.loading"><ElFormItem label="阅读主题"><ElSelect :model-value="config.theme" aria-label="阅读主题" @update:model-value="config.setTheme"><ElOption label="日间" value="day" /><ElOption label="夜间" value="night" /><ElOption label="羊皮纸" value="paper" /><ElOption label="护眼" value="green" /><ElOption label="书卷" value="scroll" /></ElSelect></ElFormItem><ElFormItem label="正文字号"><div @input.capture="beginFontInput" @mousedown.capture="beginFontControl" @keydown.capture="beginFontControl"><ElInputNumber :model-value="config.fontSize" aria-label="正文字号" :min="14" :max="32" :step="1" :precision="0" @update:model-value="updateFont" /></div></ElFormItem></ElForm>
      <ReaderFontPicker :appearance="fontAppearance" />
      <p role="status" class="muted">{{ config.saveStatus }}</p><div class="button-row"><ElButton v-if="config.error || config.dirty" :disabled="config.loading || config.saving" @click="config.retry">重试设置同步</ElButton><ElButton :disabled="config.loading || config.saving" @click="reset">恢复默认阅读设置</ElButton></div>
    </section><section class="surface appearance-preview" :data-theme="config.theme" :style="{ ...(config.theme === 'scroll' ? scrollPalette : {}), fontFamily: fontAppearance.family.value }" aria-label="阅读外观预览"><h2>山间来信</h2><p :style="{ fontSize: `${config.fontSize}px` }">翻开书页，让文字按照你喜欢的方式呈现。风穿过山林，故事在下一页继续。</p></section>
  </main>
</template>
<style scoped>
.el-select { width: min(100%,320px); }.appearance-preview { border: 1px solid #8884; border-radius: 8px; background: rgb(246, 241, 231); color: #423c30; line-height: 2; font-family: 'Noto Serif SC',SimSun,serif; }.appearance-preview[data-theme=day] { background: #fbfbf7; color: #303930; }.appearance-preview[data-theme=night] { background: #1d2422; color: #c6cfc7; }.appearance-preview[data-theme=green] { background: #dce8d8; color: #334831; }.appearance-preview[data-theme=scroll] { background: var(--reader-bg); color: var(--reader-ink); }.appearance-preview h2 { font-size: 26px; font-weight: 500; }
 .appearance-controls { display: flex; gap: 8px 12px; flex-wrap: wrap; align-items: start; }
.security-link { display: inline-flex; align-items: center; justify-content: center; min-width: var(--settings-control); min-height: var(--settings-control); padding: 4px 10px; background: var(--btn-bg); color: var(--btn-ink); border: 1px solid var(--btn-border); border-radius: var(--radius-control); box-shadow: var(--btn-shadow); overflow-wrap: anywhere; }
.security-link:hover { background: #e8eee6; }
.security-link:focus-visible { outline: 2px solid currentColor; outline-offset: 3px; }
.account-security .button-row { margin-block-start: 8px; }
.appearance-preview p { margin: 0; }
.account-facts { margin: 8px 0 0; display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 250px), 1fr)); gap: 6px 16px; }
.account-facts > div { display: grid; grid-template-columns: max-content minmax(0,1fr); align-items: start; gap: 10px; }
.account-facts dt { color: #576459; min-width: 4.5em; }
.account-facts dd { margin: 0; overflow-wrap: anywhere; }
@media (max-width: 450px) {
  :is(.account-security, .settings-tools) .button-row { display: grid; grid-template-columns: repeat(2,minmax(0,1fr)); }
  .appearance-controls { display: grid; grid-template-columns: minmax(0,1fr); }
}
@media (min-width: 900px) {
  .settings-home { grid-template-columns: repeat(2,minmax(0,1fr)); align-items: start; }
  .settings-home > :is(.page-heading,.account-summary,.el-alert) { grid-column: 1 / -1; }
}
</style>
