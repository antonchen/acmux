import { session } from '../composables/session'

export interface Page<T> {
  items: T[]
  total: number
  page: number
  page_size: number
}

export interface AccountSummary {
  id: number
  name: string
  cert_count: number
}

export interface CAAccountDetails {
  id: number
  name: string
  directory: string
  email: string
  account_url: string
}

export interface DNSAccountDetails {
  id: number
  name: string
  provider: string
}

export interface DNSAccountEditDetails extends DNSAccountDetails {
  credentials: Record<string, string>
}

export type CAAccount = CAAccountDetails & AccountSummary
export type DNSAccount = DNSAccountDetails & AccountSummary

export interface Directory {
  name: string
  url: string
  eab_mode: 'required' | 'auto' | 'optional'
}

export interface DNSProvider {
  name: string
  fields: { key: string; secret: boolean }[]
}

export interface SystemInfo {
  version: string
  uptime_seconds: number
  scheduler: {
    daily_interval_seconds: number
    retry_jitter_seconds: number
    max_attempts: number
    per_ca_concurrency: number
  }
  renewal: { before_days: number; force_days: number }
}

type CAContact = { name: string; email: string }
type CARegistration = CAContact & { directory: string; eab?: { kid: string; hmac_key: string } }
type DNSUpdate = { name: string; provider: string; credentials?: Record<string, string> }
type DNSCreation = DNSUpdate & { credentials: Record<string, string> }

async function read<T>(path: `/v1/${string}`, signal?: AbortSignal): Promise<T> {
  const result = await session.request<T>(path, { signal })
  if (result === undefined) throw new Error('Missing response body')
  return result
}

export function listCAAccounts(page = 1, pageSize = 20, signal?: AbortSignal) {
  return read<Page<CAAccount>>(`/v1/ca-accounts?page=${page}&page_size=${pageSize}`, signal)
}

export function listDNSAccounts(page = 1, pageSize = 20, signal?: AbortSignal) {
  return read<Page<DNSAccount>>(`/v1/dns-accounts?page=${page}&page_size=${pageSize}`, signal)
}

export function getCAAccount(id: number, signal?: AbortSignal) {
  return read<CAAccountDetails>(`/v1/ca-accounts/${id}`, signal)
}

export function getDNSAccount(id: number, signal?: AbortSignal) {
  return read<DNSAccountEditDetails>(`/v1/dns-accounts/${id}`, signal)
}

async function write(path: `/v1/${string}`, method: 'POST' | 'PUT', payload: object, signal: AbortSignal) {
  await session.request(path, {
    method, signal, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(payload),
  })
}

export function createCAAccount(input: CARegistration, signal: AbortSignal) {
  return write('/v1/ca-accounts', 'POST', input, signal)
}

export function updateCAAccount(id: number, input: CAContact, signal: AbortSignal) {
  return write(`/v1/ca-accounts/${id}`, 'PUT', input, signal)
}

export function createDNSAccount(input: DNSCreation, signal: AbortSignal) {
  return write('/v1/dns-accounts', 'POST', input, signal)
}

export function updateDNSAccount(id: number, input: DNSUpdate, signal: AbortSignal) {
  return write(`/v1/dns-accounts/${id}`, 'PUT', input, signal)
}

export async function deleteCAAccount(id: number, signal: AbortSignal) {
  await session.request(`/v1/ca-accounts/${id}`, { method: 'DELETE', signal })
}

export async function deleteDNSAccount(id: number, signal: AbortSignal) {
  await session.request(`/v1/dns-accounts/${id}`, { method: 'DELETE', signal })
}

export async function listDirectories(signal: AbortSignal) {
  return (await read<{ items: Directory[] }>('/v1/directories', signal)).items
}

export async function listDNSProviders(signal: AbortSignal) {
  return (await read<{ items: DNSProvider[] }>('/v1/dns-providers', signal)).items
}

export function getSystemInfo(signal: AbortSignal) {
  return read<SystemInfo>('/v1/system', signal)
}
