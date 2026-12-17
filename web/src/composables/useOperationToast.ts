import { useToast } from '@nuxt/ui/composables'
import { h } from 'vue'
import { useI18n } from 'vue-i18n'
import { ApiError, NetworkError } from '../api/client'
import { batchStatuses, type BatchResult } from '../api/publish'

export function useRequestMessage() {
  const { t, d } = useI18n()
  return (error: unknown) => {
    if (error instanceof NetworkError) return t('cert.networkRefresh')
    if (error instanceof ApiError) {
      switch (error.status) {
        case 400: return t('cert.invalidRequest')
        case 403: return t('errors.forbidden')
        case 404: return t('cert.resourceMissing')
        case 409: return t('errors.conflict')
        case 429: return error.retryAt ? t('errors.retryAt', { time: d(error.retryAt, 'dateTime') }) : t('errors.rateLimited')
      }
    }
    return t('errors.request')
  }
}

export function useOperationToast() {
  const { t } = useI18n()
  const toast = useToast()
  const message = useRequestMessage()

  function failed(error: unknown) {
    toast.add({ title: message(error), description: error instanceof ApiError ? error.code : undefined, color: 'error' })
  }

  function report(title: string, summary: string, lines: string[], color: 'info' | 'success' | 'warning' | 'error') {
    toast.add({
      title, color, duration: 10000,
      description: lines.length ? () => h('details', [
        h('summary', { class: 'cursor-pointer' }, summary),
        h('ul', { class: 'mt-2 grid max-h-48 gap-1 overflow-y-auto wrap-anywhere' }, lines.map(line => h('li', line))),
      ]) : summary,
    })
  }

  function publication(title: string, items: BatchResult[], label: (item: BatchResult) => string) {
    if (!items.length) {
      toast.add({ title, description: t('publish.noBatchItems'), color: 'info' })
      return
    }
    const counts: string[] = []
    const lines: string[] = []
    const localFailures = items.filter(item => item.local_status === 'local_failed').length
    for (const status of batchStatuses) {
      const group = items.filter(item => item.status === status)
      const count = group.length + (status === 'local_failed' ? localFailures : 0)
      if (!count) continue
      const text = t(`publish.batch.${status}`)
      counts.push(`${text} ${count}`)
      for (const item of group) {
        const job = item.job_id == null ? '' : ` #${item.job_id}`
        const local = item.local_status ? ` · ${t(`publish.batch.${item.local_status}`)}` : ''
        lines.push(`${label(item)} · ${text}${job}${local}`)
      }
    }
    const queued = items.some(item => item.status === 'queued')
    const skipped = items.some(item => item.status !== 'queued' && item.status !== 'local_written')
    let color: 'success' | 'info' | 'warning' | 'error' = queued ? 'info' : 'success'
    if (localFailures || skipped) color = 'warning'
    if (items.every(item => item.status === 'local_failed')) color = 'error'
    report(title, counts.join(' · '), lines, color)
  }

  return { toast, failed, report, publication }
}
