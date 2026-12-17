import { onBeforeUnmount, onMounted, watch, type ComputedRef } from 'vue'
import { ApiError } from '../../api/client'
import { certAPI, type Job } from '../../api/certs'
import { isActive } from './presentation'

const runningInterval = 3000
const maxTimeout = 2_147_483_647
const pollConcurrency = 6

async function pollGroups<T>(items: T[], signal: AbortSignal, poll: (item: T) => Promise<void>) {
  for (let i = 0; i < items.length && !signal.aborted; i += pollConcurrency) {
    await Promise.all(items.slice(i, i + pollConcurrency).map(poll))
  }
}

function changed(before: Job, after: Job) {
  return before.status !== after.status || before.phase !== after.phase || before.attempts !== after.attempts
    || before.next_run_at !== after.next_run_at || before.last_error?.code !== after.last_error?.code
    || before.last_error?.retry_after_at !== after.last_error?.retry_after_at
}

export function useJobPolling(
  visibleJobs: ComputedRef<Job[]>,
  activityView: ComputedRef<boolean>,
  refresh: () => void,
  error: (cause: unknown) => void,
) {
  const explicit = new Map<number, { job?: Job }>()
  const checked = new Map<number, number>()
  const waitingForPublish = new Map<number, string>()
  let timer: ReturnType<typeof setTimeout> | undefined
  let request: AbortController | undefined
  let stopped = false

  function candidates() {
    const visible = new Map<number, Job | undefined>(visibleJobs.value.filter(isActive).map(job => [job.id, job]))
    for (const [id, tracked] of explicit) visible.set(id, tracked.job)
    return visible
  }

  function delay(id: number, job: Job | undefined) {
    const nextCheck = (checked.get(id) ?? 0) + runningInterval
    const scheduled = job && job.status !== 'running' && job.next_run_at !== null
      ? job.next_run_at * 1000 - 1000 : 0
    return Math.max(0, Math.max(nextCheck, scheduled) - Date.now())
  }

  function schedule() {
    clearTimeout(timer)
    if (stopped || request || document.hidden) return
    const jobs = candidates()
    for (const id of checked.keys()) {
      if (!jobs.has(id) && !waitingForPublish.has(id)) checked.delete(id)
    }
    let wait = Infinity
    for (const [id, job] of jobs) {
      // The first poll sets the cadence for unobserved running jobs.
      if (job && !checked.has(id)) checked.set(id, Date.now())
      wait = Math.min(wait, delay(id, job))
    }
    for (const id of waitingForPublish.keys()) {
      wait = Math.min(wait, Math.max(0, (checked.get(id) ?? 0) + runningInterval - Date.now()))
    }
    if (Number.isFinite(wait)) timer = setTimeout(poll, Math.min(wait, maxTimeout))
  }

  async function poll() {
    if (stopped || document.hidden) return
    const controller = new AbortController()
    request = controller
    const signal = controller.signal
    const current = candidates()
    let update = false

    const followups = [...waitingForPublish].filter(([id]) => (checked.get(id) ?? 0) + runningInterval <= Date.now())
    const ready = [...current].filter(([id, job]) => delay(id, job) === 0)
    const completedIssues = new Map(followups)
    await pollGroups(ready, signal, async ([id, before]) => {
      const tracked = explicit.get(id)
      checked.set(id, Date.now())
      try {
        const job = await certAPI.job(id, signal)
        if (signal.aborted || tracked !== explicit.get(id)) return
        if (!before || changed(before, job)) update = true
        if (tracked) {
          if (isActive(job)) tracked.job = job
          else explicit.delete(id)
        }
        if (job.kind === 'issue' && job.status === 'succeeded' && (tracked || (before && isActive(before)))) {
          completedIssues.set(id, job.name)
          waitingForPublish.set(id, job.name)
        }
      } catch (cause) {
        if (signal.aborted || tracked !== explicit.get(id)) return
        if (cause instanceof ApiError && cause.status === 404) {
          explicit.delete(id)
          update = true
        } else error(cause)
      }
    })
    if (signal.aborted) return
    // A certificate may have several issuers finishing in the same poll.
    const byName = new Map<string, number[]>()
    for (const [id, name] of completedIssues) {
      if (waitingForPublish.get(id) === name) byName.set(name, [...(byName.get(name) ?? []), id])
    }
    await pollGroups([...byName], signal, async ([name, ids]) => {
      try {
        for (const id of ids) checked.set(id, Date.now())
        const cert = await certAPI.detail(name, signal)
        if (signal.aborted) return
        for (const id of ids) {
          if (waitingForPublish.get(id) !== name) continue
          const publish = cert.issuers.find(item => item.issue.id === id)?.publish
          if (publish && isActive(publish) && !explicit.has(publish.id)) explicit.set(publish.id, { job: publish })
          waitingForPublish.delete(id)
        }
      } catch (cause) {
        if (signal.aborted) return
        if (cause instanceof ApiError && cause.status === 404) {
          for (const id of ids) waitingForPublish.delete(id)
        } else error(cause)
      }
    })
    if (request !== controller) return
    request = undefined
    if (update) refresh()
    schedule()
  }

  function track(ids: number[]) {
    for (const id of ids) {
      explicit.set(id, {})
      checked.delete(id)
      waitingForPublish.delete(id)
    }
    schedule()
  }
  function visibility() {
    if (document.hidden) {
      clearTimeout(timer)
      request?.abort()
      request = undefined
      return
    }
    refresh()
    schedule()
  }
  watch([visibleJobs, activityView], schedule)
  onMounted(() => {
    document.addEventListener('visibilitychange', visibility)
    schedule()
  })
  onBeforeUnmount(() => {
    stopped = true
    clearTimeout(timer)
    request?.abort()
    document.removeEventListener('visibilitychange', visibility)
  })
  return { track }
}
