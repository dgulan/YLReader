import { createApp } from 'vue'
import { createPinia } from 'pinia'

import App from './App.vue'
import router from './router'
import { registerAppShell } from './pwa'
import { startSessionLifecycle } from './api/client'
import './style.css'

const app = createApp(App)
app.use(createPinia())
void startSessionLifecycle()
app.use(router)
app.mount('#app')
void registerAppShell(import.meta.env.PROD, () => {
  const banner = document.createElement('aside')
  banner.setAttribute('role', 'status')
  banner.id = 'ylreader-pwa-update'
  banner.className = 'pwa-update-notice'
  banner.textContent = '新版已准备好。请检查阅读进度已同步或存到本机，再关闭全部 YLReader 页面后重新打开。'
  if (!document.getElementById(banner.id)) document.body.append(banner)
})
