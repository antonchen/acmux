import { ref, shallowRef, watch, type Ref } from 'vue'
import { useAutoRefresh } from '../../composables/useAutoRefresh'

export function useRead<T>(
  key: Readonly<Ref<string | undefined>>,
  revision: Ref<number>,
  fetch: (key: string, signal: AbortSignal) => Promise<T>,
  autoRefresh = false,
) {
  const data = shallowRef<T>()
  const error = shallowRef<unknown>()
  const loading = ref(false)
  let refresh: (() => void) | undefined

  watch([key, revision], ([current], previous, cleanup) => {
    if (current !== previous?.[0]) data.value = undefined
    error.value = undefined
    loading.value = false
    if (current === undefined) return
    let request: AbortController | undefined
    async function load(query: string) {
      if (request) return
      const controller = new AbortController()
      request = controller
      loading.value = data.value === undefined && error.value === undefined
      try {
        const result = await fetch(query, controller.signal)
        if (!controller.signal.aborted) {
          data.value = result
          error.value = undefined
        }
      } catch (cause) {
        if (!controller.signal.aborted) error.value = cause
      } finally {
        request = undefined
        if (!controller.signal.aborted) loading.value = false
      }
    }
    refresh = () => { void load(current) }
    cleanup(() => {
      request?.abort()
      refresh = undefined
    })
    refresh()
  }, { immediate: true })

  function refreshCurrent() {
    refresh?.()
  }

  if (autoRefresh) useAutoRefresh(refreshCurrent)
  return { data, error, loading, refresh: refreshCurrent }
}
