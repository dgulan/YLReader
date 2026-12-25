import { createRouter, createWebHistory } from 'vue-router'
import { getSession, restoreSession, sessionSnapshot } from '@/api/client'
// Only canonical same-origin product paths are valid login return targets.
export function safeLoginRedirect(value: unknown): string {
  if (typeof value !== 'string' || !value.startsWith('/') || value.startsWith('//') ||
      value.includes('\\') || /[\x00-\x1f\x7f]/.test(value)) return '/bookshelf'
  try {
    const target = new URL(value, window.location.origin)
    const path = decodeURIComponent(target.pathname)
    if (target.origin !== window.location.origin || path.startsWith('//') || path.includes('\\') || path.toLowerCase().startsWith('/login')) return '/bookshelf'
    return value
  } catch { return '/bookshelf' }
}
const router = createRouter({ history: createWebHistory(import.meta.env.BASE_URL), routes: [
  { path: '/', redirect: '/bookshelf' },
  { path: '/login', name: 'login', component: () => import('@/views/admin/LoginView.vue') },
  { path: '/bookshelf', name: 'bookshelf', component: () => import('@/views/bookshelf/BookshelfView.vue') },
  { path: '/admin', name: 'admin', component: () => import('@/views/admin/AdminView.vue') },
  { path: '/settings/accounts', name: 'accounts', component: () => import('@/views/admin/AccountsView.vue') },
  { path: '/settings/sessions', name: 'sessions', component: () => import('@/views/admin/SessionsView.vue') },
  { path: '/settings', name: 'settings', component: () => import('@/views/admin/SettingsView.vue') },
  { path: '/settings/replace-rules', name: 'replace-rules', component: () => import('@/views/admin/ReplaceRulesView.vue') },
  { path: '/books/:bookId/cache', name: 'cache-task', component: () => import('@/views/admin/CacheTaskView.vue') },
  { path: '/books/:bookId/edit', name: 'book-editor', component: () => import('@/views/bookshelf/BookEditorView.vue') },
  { path: '/admin/sources/:sourceId', name: 'source-editor', component: () => import('@/views/admin/SourceEditorView.vue') },
  { path: '/reader/:bookId', name: 'reader', component: () => import('@/views/reader/ReaderView.vue') },
  { path: '/:pathMatch(.*)*', redirect: '/bookshelf' },
] })
router.beforeEach(async to => {
  if(sessionSnapshot().state==='unknown') await restoreSession().catch(()=>{})
  if (sessionSnapshot().state === 'unknown') return
  if (to.name !== 'login' && !getSession()) return { name: 'login', query: { redirect: to.fullPath } }
  if (to.name === 'login' && getSession()) return safeLoginRedirect(to.query.redirect)
})
export default router
