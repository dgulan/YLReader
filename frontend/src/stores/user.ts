import { computed, ref, onScopeDispose } from 'vue'
import { defineStore } from 'pinia'
import { api } from '@/api/reader'
import { getSession, sessionEvents, logoutSession, sessionSnapshot } from '@/api/client'
export const useUser = defineStore('user', () => {
  const user = ref(getSession()?.user ?? null)
  const state = ref(sessionSnapshot().state)
  const generation=ref(sessionSnapshot().generation)
  function syncSession() { user.value = getSession()?.user ?? null; state.value=sessionSnapshot().state;generation.value=sessionSnapshot().generation }
  sessionEvents.addEventListener('change', syncSession)
  onScopeDispose(() => sessionEvents.removeEventListener('change', syncSession))
  const signedIn = computed(() => state.value === 'signed-in' && user.value !== null)
  async function login(username: string, password: string, remember=false) { try { await api.login(username,password,remember); return signedIn.value } catch(e) { if(e instanceof Error && e.message==='stale_session_projection')return false; throw e } }
  async function logout() { await logoutSession() }
  return { user, state, generation, signedIn, login, logout }
})
