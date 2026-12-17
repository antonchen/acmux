import { readonly, ref, shallowRef } from 'vue'
import { ApiError, createApi } from '../api/client'

const tokenKey = 'acmux.adminToken'
const authenticated = ref(false)
const expired = ref(false)
const restoring = ref(false)
const restoreError = shallowRef<unknown>()
const api = createApi(() => {
  if (authenticated.value) {
    logout()
    expired.value = true
  }
})

function logout() {
  api.close()
  authenticated.value = false
  expired.value = false
  restoreError.value = undefined
  localStorage.removeItem(tokenKey)
}

async function login(token: string) {
  expired.value = false
  await api.verify(token)
  localStorage.setItem(tokenKey, token)
  authenticated.value = true
}

async function restore() {
  const token = localStorage.getItem(tokenKey)
  if (!token || restoring.value || authenticated.value) return
  restoring.value = true
  restoreError.value = undefined
  try {
    await api.verify(token)
    authenticated.value = true
  } catch (error) {
    if (error instanceof ApiError && (error.status === 401 || error.status === 403)) {
      logout()
      expired.value = true
    } else if (!(error instanceof DOMException && error.name === 'AbortError')) {
      restoreError.value = error
    }
  } finally {
    restoring.value = false
  }
}

window.addEventListener('storage', event => {
  if (event.storageArea !== localStorage || (event.key !== tokenKey && event.key !== null)) return
  if (event.newValue !== null || localStorage.getItem(tokenKey) !== null) return
  api.close()
  authenticated.value = false
  restoreError.value = undefined
})

export const session = {
  request: api.request,
  authenticated: readonly(authenticated),
  expired: readonly(expired),
  restoring: readonly(restoring),
  restoreError: readonly(restoreError),
  restore,
  login,
  logout,
}
