import { onMounted, onScopeDispose } from 'vue'

export function useAutoRefresh(refresh: () => void) {
  let timer: number | undefined
  onMounted(() => {
    timer = window.setInterval(() => {
      if (!document.hidden) refresh()
    }, 5000)
  })
  onScopeDispose(() => window.clearInterval(timer))
}
