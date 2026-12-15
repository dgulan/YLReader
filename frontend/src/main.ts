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
void registerAppShell()
