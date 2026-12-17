import type { Issuer, Job, KeyType, RemoteStatus } from '../../api/certs'

export const keys: KeyType[] = ['EC256', 'EC384', 'RSA2048', 'RSA4096']
export const day = 86_400

// Match the whole days shown in the expiry cell.
export function expiryTone(secondsRemaining: number) {
  const remainingDays = Math.floor(secondsRemaining / day)
  if (remainingDays <= 7) return 'urgent'
  if (remainingDays <= 30) return 'warning'
  return 'normal'
}
export const activeStatuses = ['queued', 'running', 'retry_wait'] as const
export const jobStatuses = [...activeStatuses, 'failed'] as const

export function isActive(job: Job) {
  return activeStatuses.some(status => status === job.status)
}

export function isRemoteError(status: RemoteStatus) {
  return status === 'failed'
}

export function validity(issuer: Issuer, now: number) {
  if (issuer.not_before === null || issuer.not_after === null) return 'no_certificate'
  if (now < issuer.not_before) return 'not_yet_valid'
  return now < issuer.not_after ? 'valid' : 'expired'
}

