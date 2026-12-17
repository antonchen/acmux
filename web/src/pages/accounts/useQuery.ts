import { onScopeDispose, ref, shallowRef } from 'vue'
import { ApiError, NetworkError } from '../../api/client'

export function requestError(error: unknown) {
  if (error instanceof NetworkError) return 'errors.network'
  if (error instanceof ApiError) {
    if (error.status === 403) return 'errors.forbidden'
    if (error.status === 404) return 'accounts.notFound'
    if (error.status === 429) return 'errors.rateLimited'
    if (error.code === 'invalid_eab') return 'accounts.ca.invalidEab'
    if (error.code === 'registration_failed') return 'accounts.ca.registrationFailed'
    if (error.status === 400) return 'accounts.invalid'
    if (error.status === 409) return 'accounts.writeConflict'
  }
  return 'errors.request'
}

export function useQuery<T>(load: (signal: AbortSignal) => Promise<T>) {
  const data = shallowRef<T>()
  const error = ref('')
  const pending = ref(false)
  const busy = ref(false)
  let current: AbortController | undefined

  async function loadData(background: boolean) {
    current?.abort()
    const controller = new AbortController()
    current = controller
    busy.value = true
    if (!background) {
      pending.value = true
      error.value = ''
    }
    try {
      const value = await load(controller.signal)
      if (!controller.signal.aborted) {
        data.value = value
        error.value = ''
      }
    } catch (cause) {
      if (!controller.signal.aborted) error.value = requestError(cause)
    } finally {
      if (!controller.signal.aborted) {
        busy.value = false
        pending.value = false
      }
    }
  }

  onScopeDispose(() => current?.abort())
  return {
    data, error, pending,
    reload: () => loadData(false),
    refreshInBackground: () => { if (!busy.value) void loadData(true) },
  }
}
