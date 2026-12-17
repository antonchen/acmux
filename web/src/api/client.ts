export class ApiError extends Error {
  constructor(
    readonly status: number,
    readonly code?: string,
    readonly retryAt?: Date,
  ) {
    super(code ?? `HTTP ${status}`)
  }
}

export class NetworkError extends Error {}

interface Session {
  token: string
  controller: AbortController
}

export function createApi(onUnauthorized: () => void) {
  let session: Session | undefined

  async function request<T>(path: `/v1/${string}`, init: RequestInit = {}): Promise<T | undefined> {
    const current = session
    if (!current) throw new ApiError(401)
    const signal = init.signal
      ? AbortSignal.any([current.controller.signal, init.signal])
      : current.controller.signal
    const headers = new Headers(init.headers)
    headers.set('Authorization', `Bearer ${current.token}`)
    headers.set('Accept', 'application/json')

    let response: Response
    let body: string
    try {
      response = await fetch(path, { ...init, headers, signal, redirect: 'error' })
      body = response.status === 204 ? '' : await response.text()
    } catch {
      signal.throwIfAborted()
      throw new NetworkError()
    }
    signal.throwIfAborted()

    const mediaType = response.headers.get('Content-Type')?.split(';')[0]?.trim().toLowerCase()
    let data
    if (body.trim() && (mediaType === 'application/json' || mediaType?.endsWith('+json'))) {
      try {
        data = JSON.parse(body)
      } catch (error) {
        if (response.ok) throw error
      }
    }
    if (response.ok) return data as T | undefined

    const code = typeof data?.code === 'string' ? data.code : undefined
    if (response.status === 401) onUnauthorized()
    throw new ApiError(
      response.status,
      code,
      response.status === 429 ? retryTime(response.headers.get('Retry-After')) : undefined,
    )
  }

  function close() {
    session?.controller.abort()
    session = undefined
  }

  async function verify(token: string) {
    close()
    session = { token, controller: new AbortController() }
    const candidate = session
    try {
      const directories = await request<{ items: unknown[] }>('/v1/directories', { cache: 'no-store' })
      candidate.controller.signal.throwIfAborted()
      if (!Array.isArray(directories?.items)) throw new Error('Invalid directory response')
    } catch (error) {
      if (session === candidate) close()
      throw error
    }
  }

  return { request, verify, close }
}

function retryTime(value: string | null) {
  if (!value) return
  const time = /^\d+$/.test(value) ? Date.now() + Number(value) * 1000 : Date.parse(value)
  if (Number.isFinite(time) && Math.abs(time) <= 8.64e15) return new Date(time)
}
