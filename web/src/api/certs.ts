import { session } from '../composables/session'
import type { Page } from './accounts'

export type { Page } from './accounts'

export type KeyType = 'EC256' | 'EC384' | 'RSA2048' | 'RSA4096'
export type TaskStatus = 'idle' | 'queued' | 'running' | 'retry_wait' | 'succeeded' | 'failed'
export type JobKind = 'issue' | 'publish'
export type RemoteStatus = 'idle' | 'pending' | 'succeeded' | 'failed'
export type Attention = 'expiring' | 'issue_failed' | 'publish_error'

export interface JobError {
  code: string
  retry_after_at?: number
}

export interface Job {
  id: number
  issuer_id: number
  kind: JobKind
  status: TaskStatus
  phase: string | null
  attempts: number
  next_run_at: number | null
  last_error: JobError | null
}

export interface JobDetail extends Job {
  cert_id: number
  name: string
  ca: string
}

export interface PublishResult {
  storage_id: number
  storage_name: string
  status: RemoteStatus
  not_before: number | null
  not_after: number | null
  encryption: string | null
  last_error: JobError | null
}

export interface Issuer {
  issuer_id: number
  ca_account_id: number
  ca: string
  not_before: number | null
  not_after: number | null
  renew_on: string | null
  issue: Job
  publish: Job
  publish_results: PublishResult[]
}

export interface Certificate {
  id: number
  name: string
  domains: string[]
  dns_account_id: number
  storage_ids: number[]
  key_type: KeyType
  enabled: boolean
  issuers: Issuer[]
  matched_issuer_ids?: number[]
}

export interface SavedCertificate extends Omit<Certificate, 'issuers'> {
  issuers: (Issuer & { task_ids: number[] })[]
}

export interface CertificateInput {
  name?: string
  domains: string[]
  ca_account_ids: number[]
  dns_account_id: number
  storage_ids: number[]
  key_type: KeyType
  enabled: boolean
}

export interface IssuerChange {
  ca: string
  issuer_id: number | null
  instance: 'add' | 'keep' | 'replace_account' | 'remove'
  issue: 'unchanged' | 'queue' | 'manual'
  publish: 'unchanged' | 'queue' | 'extend' | 'after_issue' | 'manual'
  remove_local_name?: string
  write_local_name?: string
  storage_ids: number[]
  removed_storage_ids?: number[]
  cancelled_tasks?: JobKind[]
  cancelled_storage_ids?: number[]
  continuing_tasks?: JobKind[]
}

export interface CertificatePreview {
  cert: CertificateInput & { name: string }
  added_domains: string[]
  changes: IssuerChange[]
}

type Path = `/v1/${string}`
type Overview = Record<'total' | Attention, number>

export interface IssueTarget { issuer_id: number; name: string; ca: string }
export type IssueResult =
  | { issuer_id: number; status: 'queued' | 'running'; job_id: number }
  | { issuer_id: number; status: 'not_found' }

async function json<T>(path: Path, signal: AbortSignal, method = 'GET', body?: unknown): Promise<T> {
  const result = await session.request<T>(path, {
    signal, method,
    ...(body === undefined ? {} : {
      body: JSON.stringify(body),
      headers: { 'Content-Type': 'application/json' },
    }),
  })
  if (result === undefined) throw new Error('Expected a JSON response')
  return result
}

export const certAPI = {
  overview: (signal: AbortSignal) => json<Overview>('/v1/overview', signal),
  list: (query: URLSearchParams, signal: AbortSignal) => json<Page<Certificate>>(`/v1/certs?${query}`, signal),
  detail: (name: string, signal: AbortSignal) => json<Certificate>(`/v1/certs/${encodeURIComponent(name)}`, signal),
  preview: (cert: CertificateInput, cert_id: number | undefined, signal: AbortSignal) =>
    json<CertificatePreview>('/v1/certs/preview', signal, 'POST', { cert_id, cert }),
  save: (cert: CertificateInput, id: number | undefined, signal: AbortSignal) => id === undefined
    ? json<SavedCertificate>('/v1/certs', signal, 'POST', cert)
    : json<SavedCertificate>(`/v1/certs/${id}`, signal, 'PUT', cert),
  remove: (id: number, signal: AbortSignal) => session.request(`/v1/certs/${id}`, { method: 'DELETE', signal }),
  jobs: (query: URLSearchParams, signal: AbortSignal) => json<Page<JobDetail>>(`/v1/jobs?${query}`, signal),
  job: (id: number, signal: AbortSignal) => json<JobDetail>(`/v1/jobs/${id}`, signal),
  issue: (items: IssueTarget[], signal: AbortSignal) =>
    json<{ items: IssueResult[] }>('/v1/issuers/issue', signal, 'POST', { items }),
}

export function fullInput(cert: Certificate): CertificateInput {
  return {
    name: cert.name, domains: [...cert.domains], ca_account_ids: cert.issuers.map(issuer => issuer.ca_account_id),
    dns_account_id: cert.dns_account_id, key_type: cert.key_type, enabled: cert.enabled, storage_ids: [...cert.storage_ids],
  }
}
