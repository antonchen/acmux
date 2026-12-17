import { session } from '../composables/session'
import type { Page, PublishResult, RemoteStatus } from './certs'

export const publishStatuses = ['idle', 'pending', 'succeeded', 'failed'] as const satisfies readonly RemoteStatus[]

interface Instance {
  issuer_id: number
  cert_id: number
  name: string
  ca: string
}

export type PublishRow = Instance & (PublishResult | {
  storage_id: 0
  storage_name: 'local'
  status: ''
  not_before: number
  not_after: number
})

type PublishFilter = { storage_id?: number; status?: RemoteStatus }
export interface PublishTarget { issuer_id: number; storage_id: number }
type RecordBatch = { items: PublishTarget[] } | { all: true; storage_id: number }
type InstanceBatch = { items: { issuer_id: number; storage_id?: never }[] } | { all: true; storage_id?: never }
type LocalStatus = 'local_written' | 'local_failed'

export const batchStatuses = ['queued', 'local_written', 'local_failed', 'busy', 'not_found', 'no_certificate', 'storage_not_configured'] as const
interface Result {
  issuer_id: number
  status: typeof batchStatuses[number]
  job_id?: number | null
}
export type RecordResult = Result & PublishTarget & { local_status?: never }
type InstanceResult = Result & { storage_id?: never; local_status?: LocalStatus }
export type BatchResult = RecordResult | InstanceResult

export async function listPublishRecords(page: number, filter: PublishFilter, signal: AbortSignal) {
  const query = new URLSearchParams({ page: String(page) })
  if (filter.storage_id !== undefined) query.set('storage_id', String(filter.storage_id))
  if (filter.status) query.set('status', filter.status)
  const result = await session.request<Page<PublishRow>>(`/v1/publish?${query}`, { signal })
  if (!result) throw new Error('Expected publication list')
  return result
}

function post<T>(path: `/v1/${string}`, payload: object, signal: AbortSignal) {
  return session.request<T>(path, {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload), signal,
  })
}

export function publish(id: number, storageID: number | undefined, signal: AbortSignal) {
  return post<{ job_id: number; local_status?: LocalStatus }>(`/v1/issuers/${id}/publish`, { storage_id: storageID }, signal)
}

export function publishBatch(batch: RecordBatch, signal: AbortSignal): Promise<RecordResult[]>
export function publishBatch(batch: InstanceBatch, signal: AbortSignal): Promise<InstanceResult[]>
export async function publishBatch(batch: RecordBatch | InstanceBatch, signal: AbortSignal) {
  const result = await post<{ items: BatchResult[] }>('/v1/issuers/publish', batch, signal)
  if (!result) throw new Error('Expected publication batch')
  return result.items
}
