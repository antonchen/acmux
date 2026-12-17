import { session } from '../composables/session'

export interface Provider {
  type: string
  name: string
  region_mode: 'required' | 'optional' | 'fixed'
  region_hint: string
  endpoint_required: boolean
  path_style_default: boolean
  path_style_locked: boolean
}

export interface StorageConnection {
  type: string
  endpoint: string
  region: string
  bucket: string
  prefix: string
  force_path_style: boolean | null
  access_key_id: string
}

export interface Storage extends StorageConnection {
  id: number
  name: string
  effective: { endpoint: string; region: string; force_path_style: boolean }
  cert_count: number
  required: false
  read_only: false
}

interface LocalStorage {
  id: 0
  type: 'local'
  name: 'local'
  path: string
  cert_count: number
  required: true
  read_only: true
}

export type StorageTarget = Storage | LocalStorage

export type StorageInput = StorageConnection & { name: string; secret_access_key?: string }
type StorageTestInput = StorageConnection & { secret_access_key?: string }

interface StorageList {
  providers: Provider[]
  items: StorageTarget[]
  archive_ready: boolean
  encryption: string
}

async function json<T>(path: `/v1/storages${string}`, signal: AbortSignal, method = 'GET', input?: object) {
  const response = await session.request<T>(path, {
    method, signal,
    ...(input === undefined ? {} : {
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(input),
    }),
  })
  if (response === undefined) throw new Error('Expected a storage response')
  return response
}

export const storageAPI = {
  list: (signal: AbortSignal) => json<StorageList>('/v1/storages', signal),
  detail: (id: number, signal: AbortSignal) => json<Storage>(`/v1/storages/${id}`, signal),
  save: (input: StorageInput, id: number | undefined, signal: AbortSignal) => id === undefined
    ? json<Storage>('/v1/storages', signal, 'POST', input)
    : json<Storage>(`/v1/storages/${id}`, signal, 'PUT', input),
  test: (input: StorageTestInput | Record<string, never>, id: number | undefined, signal: AbortSignal) =>
    json<{ ok: true; object_key: string }>(id === undefined ? '/v1/storages/test' : `/v1/storages/${id}/test`, signal, 'POST', input),
  remove: (id: number, signal: AbortSignal) => session.request(`/v1/storages/${id}`, { method: 'DELETE', signal }),
}
