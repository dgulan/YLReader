<script setup lang="ts">
import 'element-plus/dist/index.css'
import { computed, onMounted } from 'vue'
import { ElAlert, ElButton, ElForm, ElFormItem, ElInputNumber, ElMessageBox } from 'element-plus'
import { getSession, getSessionGeneration } from '@/api/client'
import { useReaderDeviceAppearance } from '@/stores/readerDeviceAppearance'
import ReaderFontPicker from '@/views/reader/ReaderFontPicker.vue'
import { scrollPalette, useReaderConfig } from '@/stores/readerConfig'
import { useAccountProfile } from './settingsProfile'

const config = useReaderConfig()
const fontAppearance = useReaderDeviceAppearance()
const account = useAccountProfile({ reloadOnSessionChange: true })

const themeChoices = [
  { value: 'day', label: '日间', bg: '#fbfbf7', ink: '#303930', border: '#d9dfd6' },
  { value: 'paper', label: '羊皮纸', bg: '#f6f1e7', ink: '#423c30', border: '#dcd1be' },
  { value: 'green', label: '护眼', bg: '#dce8d8', ink: '#334831', border: '#bfd2b9' },
  { value: 'scroll', label: '书卷', bg: '#eae4da', ink: '#313131', border: '#d2c7b6' },
  { value: 'night', label: '夜间', bg: '#1d2422', ink: '#c6cfc7', border: '#384642' },
] as const

const avatarInitial = computed(() => {
  const name = account.profile.value?.display_name || account.profile.value?.username || ''
  return Array.from(name.trim())[0]?.toUpperCase() || 'U'
})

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
async function reset() {
  const startOwner = getSession()?.user.id
  const startGen = getSessionGeneration()
  if (!startOwner) return
  try {
    await ElMessageBox.confirm('恢复默认主题和字号？其他设置保持原样。', '恢复阅读默认设置', {
      confirmButtonText: '恢复默认',
      cancelButtonText: '取消',
      type: 'warning',
    })
    if (getSession()?.user.id !== startOwner || getSessionGeneration() !== startGen) return
    config.restoreDefaults()
  } catch { /* Canceled. */ }
}
</script>

<template>
  <main class="page-width settings-density settings-home">
    <div class="page-heading settings-header">
      <div><h1>设置</h1></div>
    </div>

    <section class="surface account-summary" aria-label="当前账户信息">
      <div class="profile-head">
        <div class="profile-identity">
          <span class="profile-avatar" aria-hidden="true">{{ avatarInitial }}</span>
          <div class="profile-copy">
            <div class="profile-title-row">
              <strong class="profile-name">{{ account.profile.value?.username || '当前账户' }}</strong>
              <span v-if="account.profile.value" class="role-pill" :class="{ admin: account.profile.value.role === 'admin' }">
                {{ account.profile.value.role === 'admin' ? '管理员' : '普通用户' }}
              </span>
            </div>
            <p v-if="account.profile.value" class="profile-sub">
              最近登录 {{ formatTime(account.profile.value.last_login_at) }}
            </p>
            <p v-else-if="account.loading.value" class="profile-sub">正在读取账户信息…</p>
          </div>
        </div>
        <ElButton class="settings-compact-btn" :loading="account.loading.value" @click="account.load">刷新账户信息</ElButton>
      </div>
      <ElAlert v-if="account.error.value" :title="account.error.value" type="warning" :closable="false" class="profile-alert" />
      <dl v-if="account.profile.value" class="account-facts">
        <div><dt>显示名</dt><dd>{{ account.profile.value.display_name || '—' }}</dd></div>
        <div><dt>创建时间</dt><dd>{{ formatTime(account.profile.value.created_at) }}</dd></div>
      </dl>
    </section>

    <section class="settings-group account-security" aria-labelledby="account-security-heading">
      <h2 id="account-security-heading" class="group-title">账号与安全</h2>
      <div class="settings-list">
        <RouterLink class="settings-row" to="/settings/accounts">
          <span class="row-copy">
            <span class="row-label">修改账号与密码</span>
            <span class="row-desc">更新登录用户名或密码</span>
          </span>
          <span class="row-chevron" aria-hidden="true">›</span>
        </RouterLink>
        <RouterLink class="settings-row" to="/settings/sessions">
          <span class="row-copy">
            <span class="row-label">登录设备管理</span>
            <span class="row-desc">查看与注销当前活跃会话</span>
          </span>
          <span class="row-chevron" aria-hidden="true">›</span>
        </RouterLink>
        <RouterLink v-if="account.profile.value?.role === 'admin'" class="settings-row" to="/settings/accounts#ordinary-accounts">
          <span class="row-copy">
            <span class="row-label">普通账号管理</span>
            <span class="row-desc">创建、禁用或重置成员账号</span>
          </span>
          <span class="row-chevron" aria-hidden="true">›</span>
        </RouterLink>
      </div>
    </section>

    <section class="settings-group settings-tools" aria-labelledby="settings-tools-heading">
      <h2 id="settings-tools-heading" class="group-title">书源与规则</h2>
      <div class="settings-list">
        <RouterLink class="settings-row" to="/admin">
          <span class="row-copy">
            <span class="row-label">管理书源</span>
            <span class="row-desc">导入、编辑、体检与启停书源</span>
          </span>
          <span class="row-chevron" aria-hidden="true">›</span>
        </RouterLink>
        <RouterLink class="settings-row" to="/settings/replace-rules">
          <span class="row-copy">
            <span class="row-label">替换净化规则</span>
            <span class="row-desc">配置正文过滤与文本替换</span>
          </span>
          <span class="row-chevron" aria-hidden="true">›</span>
        </RouterLink>
      </div>
    </section>

    <ElAlert v-if="config.error" :title="config.error" type="warning" :closable="false" />

    <section class="surface appearance-card">
      <div class="section-heading">
        <div>
          <h2>阅读外观</h2>
          <p class="muted appearance-hint">主题和字号按账号同步，书卷主题和导入字体仅保存在本机。</p>
        </div>
        <ElButton class="settings-compact-btn" :disabled="config.loading || config.saving || config.dirty" @click="config.reload">重新读取设置</ElButton>
      </div>

      <ElForm class="appearance-controls" label-position="top" :disabled="config.loading">
        <ElFormItem label="阅读主题" class="theme-form-item">
          <div class="theme-swatch-row" role="radiogroup" aria-label="阅读主题">
            <button
              v-for="item in themeChoices"
              :key="item.value"
              type="button"
              role="radio"
              class="theme-swatch"
              :class="{ active: config.theme === item.value }"
              :aria-checked="config.theme === item.value"
              :disabled="config.loading"
              :style="{ '--swatch-bg': item.bg, '--swatch-ink': item.ink, '--swatch-border': item.border }"
              @click="config.setTheme(item.value)"
            >
              <span class="swatch-dot" aria-hidden="true">文</span>
              <span class="swatch-label">{{ item.label }}</span>
            </button>
          </div>
        </ElFormItem>

        <ElFormItem label="正文字号" class="font-size-item">
          <div @input.capture="beginFontInput" @mousedown.capture="beginFontControl" @keydown.capture="beginFontControl">
            <ElInputNumber :model-value="config.fontSize" aria-label="正文字号" :min="14" :max="32" :step="1" :precision="0" size="small" @update:model-value="updateFont" />
          </div>
        </ElFormItem>
      </ElForm>

      <ReaderFontPicker :appearance="fontAppearance" />

      <div class="appearance-footer">
        <p role="status" class="muted status-note">{{ config.saveStatus }}</p>
        <div class="button-row">
          <ElButton v-if="config.error || config.dirty" class="settings-compact-btn" :disabled="config.loading || config.saving" @click="config.retry">重试设置同步</ElButton>
          <ElButton class="settings-compact-btn" :disabled="config.loading || config.saving" @click="reset">恢复默认阅读设置</ElButton>
        </div>
      </div>
    </section>

    <section
      class="surface appearance-preview"
      :data-theme="config.theme"
      :style="{ ...(config.theme === 'scroll' ? scrollPalette : {}), fontFamily: fontAppearance.family.value }"
      aria-label="阅读外观预览"
    >
      <span class="preview-kicker">排版预览</span>
      <h2>山间来信</h2>
      <p :style="{ fontSize: `${config.fontSize}px` }">翻开书页，让文字按照你喜欢的方式呈现。风穿过山林，故事在下一页继续。</p>
    </section>
  </main>
</template>

<style scoped>
.settings-home {
  display: grid;
  gap: 12px;
  padding-top: 10px;
}
.settings-header { margin: 0; }
.settings-header h1 { font-size: clamp(21px, 4vw, 28px); margin: 0; }

.settings-compact-btn {
  min-height: 28px;
  height: auto;
  padding: 4px 10px;
  font-size: 12px;
  line-height: 1.25;
  border-radius: var(--radius-control);
}

.account-summary {
  padding: 14px 16px;
}
.profile-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  flex-wrap: wrap;
}
.profile-identity {
  display: flex;
  align-items: center;
  gap: 11px;
  min-width: 0;
  flex: 1 1 auto;
}
.profile-avatar {
  width: 38px;
  height: 38px;
  flex: 0 0 38px;
  border-radius: 12px;
  background: #315d4d;
  color: #fcfbf8;
  display: grid;
  place-items: center;
  font-size: 16px;
  font-weight: 600;
}
.profile-copy { min-width: 0; }
.profile-title-row {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}
.profile-name {
  font-size: 16px;
  line-height: 1.3;
  color: var(--ink-primary);
  overflow-wrap: anywhere;
}
.role-pill {
  display: inline-flex;
  align-items: center;
  padding: 1px 7px;
  border-radius: 999px;
  font-size: 11px;
  line-height: 1.45;
  background: #eaece7;
  color: #4f5f54;
}
.role-pill.admin {
  background: #e1efe7;
  color: #265941;
}
.profile-sub {
  margin: 2px 0 0;
  font-size: 12px;
  color: var(--ink-muted);
}
.profile-alert { margin-top: 10px; }
.account-facts {
  margin: 10px 0 0;
  padding-top: 10px;
  border-top: 1px solid #e6e8df;
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 160px), 1fr));
  gap: 6px 16px;
  font-size: 12.5px;
}
.account-facts > div {
  display: flex;
  align-items: baseline;
  gap: 8px;
  min-width: 0;
}
.account-facts dt { color: #647367; flex: 0 0 auto; }
.account-facts dd { margin: 0; color: var(--ink-primary); overflow-wrap: anywhere; }

.settings-group {
  display: grid;
  gap: 6px;
}
.group-title {
  margin: 0;
  padding: 0 4px;
  font-size: 12px;
  font-weight: 600;
  letter-spacing: 0.04em;
  color: #627266;
}
.settings-list {
  display: grid;
  background: #fcfbf8;
  border: 1px solid #e2e5dc;
  border-radius: 12px;
  overflow: hidden;
  box-shadow: 0 1px 4px #24382f0a;
}
.settings-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  min-height: 48px;
  padding: 9px 14px;
  color: var(--ink-primary);
  text-decoration: none;
  transition: background-color 140ms ease;
}
.settings-row + .settings-row {
  border-top: 1px solid #eceee7;
}
.settings-row:hover { background: #f3f6f1; }
.settings-row:active { background: #e9efe7; }
.settings-row:focus-visible { outline: 2px solid #315d4d; outline-offset: -2px; }
.row-copy {
  display: flex;
  flex-direction: column;
  gap: 1px;
  min-width: 0;
}
.row-label {
  font-size: 14px;
  font-weight: 500;
  line-height: 1.35;
}
.row-desc {
  font-size: 11.5px;
  color: #68786d;
  line-height: 1.35;
}
.row-chevron {
  flex: 0 0 auto;
  font-size: 18px;
  line-height: 1;
  color: #8c9a8f;
}

.appearance-card {
  padding: 14px 16px;
  display: grid;
  gap: 10px;
}
.appearance-card .section-heading {
  align-items: flex-start;
  gap: 8px;
}
.appearance-card .section-heading h2 {
  margin: 0;
  font-size: 16px;
}
.appearance-hint {
  margin: 3px 0 0;
  font-size: 12px;
  line-height: 1.45;
}
.appearance-controls {
  display: grid;
  gap: 10px;
}
.appearance-controls :deep(.el-form-item) {
  margin-bottom: 0;
}
.appearance-controls :deep(.el-form-item__label) {
  font-size: 12.5px;
  font-weight: 600;
  color: #4f5f54;
  padding-bottom: 5px;
  line-height: 1.3;
}
.theme-swatch-row {
  display: grid;
  grid-template-columns: repeat(5, minmax(0, 1fr));
  gap: 6px;
  width: 100%;
}
.theme-swatch {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 4px;
  padding: 7px 4px;
  border-radius: 10px;
  border: 1px solid #dfe3da;
  background: #f8f7f3;
  color: #4b5a50;
  cursor: pointer;
  transition: border-color 140ms ease, background-color 140ms ease, box-shadow 140ms ease;
}
.theme-swatch:hover:not(:disabled) { border-color: #9cb2a5; }
.theme-swatch.active {
  border-color: #315d4d;
  background: #eef5f0;
  color: #244b3c;
  box-shadow: 0 0 0 1px #315d4d;
}
.theme-swatch:focus-visible { outline: 2px solid #315d4d; outline-offset: 2px; }
.swatch-dot {
  width: 26px;
  height: 26px;
  border-radius: 999px;
  background: var(--swatch-bg);
  color: var(--swatch-ink);
  border: 1px solid var(--swatch-border);
  display: grid;
  place-items: center;
  font-size: 12px;
  font-family: 'Noto Serif SC', SimSun, serif;
}
.swatch-label {
  font-size: 11.5px;
  font-weight: 500;
  line-height: 1.2;
  white-space: nowrap;
}

.appearance-footer {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding-top: 8px;
  border-top: 1px solid #eceee7;
}
.status-note {
  margin: 0;
  font-size: 12px;
}

.appearance-preview {
  padding: 16px 18px;
  border: 1px solid #8884;
  border-radius: 12px;
  background: rgb(246, 241, 231);
  color: #423c30;
  line-height: 1.9;
  font-family: 'Noto Serif SC', SimSun, serif;
}
.appearance-preview[data-theme=day] { background: #fbfbf7; color: #303930; }
.appearance-preview[data-theme=night] { background: #1d2422; color: #c6cfc7; }
.appearance-preview[data-theme=green] { background: #dce8d8; color: #334831; }
.appearance-preview[data-theme=scroll] { background: var(--reader-bg); color: var(--reader-ink); }
.preview-kicker {
  display: inline-block;
  font-size: 11px;
  letter-spacing: 0.08em;
  opacity: 0.62;
  font-family: system-ui, sans-serif;
  margin-bottom: 4px;
}
.appearance-preview h2 {
  margin: 0 0 8px;
  font-size: 22px;
  font-weight: 500;
}
.appearance-preview p { margin: 0; }

@media (min-width: 900px) {
  .settings-home {
    grid-template-columns: repeat(2, minmax(0, 1fr));
    align-items: start;
  }
  .settings-home > :is(.page-heading, .account-summary, .el-alert) {
    grid-column: 1 / -1;
  }
}
</style>
