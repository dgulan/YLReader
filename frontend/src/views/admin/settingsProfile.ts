import { onScopeDispose, ref } from 'vue'
import { api } from '@/api/reader'
import { errorText, getSession, sessionEvents, type Model } from '@/api/client'

export function useAccountProfile({reloadOnSessionChange = false}: {reloadOnSessionChange?:boolean} = {}) {
  const profile = ref<Model<'User'>>()
  const loading = ref(false)
  const error = ref('')

  let activeOwner = getSession()?.user.id
  let generation = 0
  let controller = new AbortController()

  function stop() {
    generation++
    controller.abort()
    controller = new AbortController()
    loading.value = false
  }

  function sessionChanged() {
    const owner = getSession()?.user.id
    if (owner === activeOwner) return
    activeOwner = owner
    stop()
    profile.value = undefined
    error.value = ''
    if (owner && reloadOnSessionChange) void load()
  }
  sessionEvents.addEventListener('change', sessionChanged)
  onScopeDispose(() => { sessionEvents.removeEventListener('change',sessionChanged); stop() })

  async function load() {
    const owner = getSession()?.user.id
    activeOwner = owner
    if (!owner) {
      stop()
      profile.value = undefined
      error.value = ''
      return
    }
    if (profile.value?.id !== owner) profile.value = undefined
    stop()
    const token = generation
    const signal = controller.signal
    loading.value = true
    error.value = ''
    try {
      const me = await api.me(signal)
      if (!signal.aborted && token === generation && getSession()?.user.id === owner) {
        if (me.id === owner) profile.value = me
        else {
          profile.value = undefined
          error.value = '账户信息已变化，请重新读取。'
        }
      }
    } catch (e) {
      if (!signal.aborted && token === generation && getSession()?.user.id === owner) {
        error.value = errorText(e)
      }
    } finally {
      if (token === generation) {
        loading.value = false
      }
    }
  }

  return { profile, loading, error, load }
}
