<script setup lang="ts">
import UButton from '@nuxt/ui/components/Button.vue'
import UCheckbox from '@nuxt/ui/components/Checkbox.vue'
import UInput from '@nuxt/ui/components/Input.vue'
import UPagination from '@nuxt/ui/components/Pagination.vue'
import USelect from '@nuxt/ui/components/Select.vue'
import UTable from '@nuxt/ui/components/Table.vue'
import { useOperationToast } from '../composables/useOperationToast'
import type { TableColumn } from '@nuxt/ui'
import { computed, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter, type LocationQueryRaw } from 'vue-router'
import { listDirectories } from '../api/accounts'
import { NetworkError } from '../api/client'
import { certAPI, fullInput, type Attention, type Certificate, type CertificateInput, type CertificatePreview, type Issuer, type IssueTarget, type JobDetail, type SavedCertificate } from '../api/certs'
import { publish, publishBatch } from '../api/publish'
import { storageAPI } from '../api/storages'
import ConfirmDialog from '../components/ConfirmDialog.vue'
import PageActionHeader from '../components/PageActionHeader.vue'
import certificateIcon from '../assets/certificate.svg'
import ActivityTable from './certificates/ActivityTable.vue'
import CertificateActions from './certificates/CertificateActions.vue'
import CertificateEditor from './certificates/CertificateEditor.vue'
import CertificateExpiry from './certificates/CertificateExpiry.vue'
import CertificateIssuance from './certificates/CertificateIssuance.vue'
import CertificatePublish from './certificates/CertificatePublish.vue'
import IssuerDrawer from './certificates/IssuerDrawer.vue'
import RequestError from './certificates/RequestError.vue'
import { activeStatuses, day, jobStatuses } from './certificates/presentation'
import { issueSelection, useIssuerSelection } from './certificates/useIssuerSelection'
import { useJobPolling } from './certificates/useJobPolling'
import { useRead } from './certificates/useRead'
import { caDisplayName } from '../locales/caNames'
import { outcomes } from '../locales/status'

const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const { toast, failed, report, publication } = useOperationToast()
const now = ref(Math.floor(Date.now() / 1000))
const revision = ref(0)
const optionsRevision = ref(0)
const pollingError = shallowRef<unknown>()
let clock: ReturnType<typeof setInterval> | undefined
function updateClock() {
  if (!document.hidden) now.value = Math.floor(Date.now() / 1000)
}
onMounted(() => { clock = setInterval(updateClock, 30_000) })
onBeforeUnmount(() => clearInterval(clock))

const statistics = [
  'all', 'expiring', 'issue_failed', 'publish_error',
] as const
const expiryOptions = ['all', '30', '15', '7', 'expired'] as const

function queryText(key: string) {
  const value = route.query[key]
  return typeof value === 'string' ? value : ''
}
function replaceQuery(changes: LocationQueryRaw) {
  void router.replace({ query: { ...route.query, ...changes } })
}
function resetQuery(attention: Attention | 'all' = 'all') {
  replaceQuery({ q: undefined, attention: attention === 'all' ? undefined : attention, ca: undefined,
    schedule: undefined, status: undefined, expires: undefined, page: undefined, cert: undefined, issuer: undefined })
}
function filter(key: string, defaultValue: string, pageKey = 'page') {
  return computed({
    get: () => queryText(key) || defaultValue,
    set: value => replaceQuery({ [key]: value && value !== defaultValue ? value : undefined, [pageKey]: undefined }),
  })
}
function queryPage(key: string) {
  return computed({
    get() {
      const value = Number(queryText(key))
      return Number.isSafeInteger(value) && value > 0 ? value : 1
    },
    set(value) { replaceQuery({ [key]: value === 1 ? undefined : value }) },
  })
}
const search = filter('q', '')
const ca = filter('ca', '*')
const schedule = filter('schedule', 'all')
const issueStatus = filter('status', 'all')
const expiry = computed({
  get: () => expiryOptions.find(option => option === queryText('expires')) ?? 'all',
  set: option => replaceQuery({ expires: option === 'all' ? undefined : option, page: undefined }),
})
const expiryItems = computed(() => expiryOptions.map(value => ({
  value,
  label: value === 'all' ? t('cert.anyExpiry')
    : value === 'expired' ? t('cert.expired') : t('cert.withinDays', Number(value)),
})))
const page = queryPage('page')
const jobPage = queryPage('jobsPage')
const jobKind = filter('kind', 'all', 'jobsPage')
const jobStatus = filter('jobStatus', 'all', 'jobsPage')
const attention = computed(() => statistics.find(key => key === queryText('attention')) ?? 'all')
const activity = computed(() => queryText('view') === 'jobs')
const issueStatuses = ['idle', ...activeStatuses, 'succeeded', 'failed'] as const

const listKey = computed(() => {
  if (activity.value) return
  const query = new URLSearchParams({ page: String(page.value) })
  if (search.value.trim()) query.set('name', search.value.trim())
  if (ca.value !== '*') query.set('ca', ca.value)
  if (schedule.value === 'enabled' || schedule.value === 'disabled') query.set('enabled', String(schedule.value === 'enabled'))
  if (issueStatuses.some(status => status === issueStatus.value)) query.set('status', issueStatus.value)
  if (attention.value !== 'all') query.set('attention', attention.value)
  if (expiry.value !== 'all') query.set('expires', expiry.value)
  return query.toString()
})
const jobsKey = computed(() => {
  if (!activity.value) return
  const query = new URLSearchParams({ page: String(jobPage.value) })
  if (jobKind.value === 'issue' || jobKind.value === 'publish') query.set('kind', jobKind.value)
  for (const status of jobStatuses) if (jobStatus.value === 'all' || jobStatus.value === status) query.append('status', status)
  if (!query.has('status')) for (const status of jobStatuses) query.append('status', status)
  return query.toString()
})
const {
  data: list, loading: listLoading, error: listError,
} = useRead(listKey, revision, (key, signal) => {
  const query = new URLSearchParams(key)
  const expires = query.get('expires')
  if (expires) {
    const start = Math.floor(Date.now() / 1000)
    query.delete('expires')
    if (expires === 'expired') {
      query.set('expires_to', String(start + 1))
    } else {
      query.set('expires_from', String(start + 1))
      query.set('expires_to', String(start + Number(expires) * day))
    }
  }
  return certAPI.list(query, signal)
}, true)
const {
  data: jobs, loading: jobsLoading, error: jobsError,
} = useRead(jobsKey, revision, (key, signal) => certAPI.jobs(new URLSearchParams(key), signal), true)
const {
  data: overview, error: overviewError,
} = useRead(computed(() => !activity.value ? 'overview' : undefined), revision, (_, signal) => certAPI.overview(signal), true)
const {
  data: directories, error: directoriesError,
} = useRead(computed(() => !activity.value ? 'directories' : undefined), optionsRevision, (_, signal) => listDirectories(signal))
const {
  data: storages, error: storagesError,
} = useRead(computed(() => !activity.value ? 'storages' : undefined), optionsRevision, (_, signal) => storageAPI.list(signal))
const storageNames = computed(() => new Map(storages.value?.items.map(item => [item.id, item.type === 'local' ? t('cert.localTarget') : item.name])))
const localRoot = computed(() => storages.value?.items.find(item => item.required)?.path.replace(/\/+$/, '') ?? '<local_storage>')
const caItems = computed(() => [{ label: t('common.all'), value: '*' }, ...(directories.value ?? []).map(({ name }) => ({ label: caDisplayName(name), value: name }))])
const scheduleItems = computed(() => [
  { label: t('common.all'), value: 'all' },
  { label: t('cert.filterEnabled'), value: 'enabled' },
  { label: t('cert.filterDisabled'), value: 'disabled' },
])
const issueItems = computed(() => [
  { label: t('common.all'), value: 'all' },
  ...issueStatuses.map(value => {
    const key = value === 'succeeded' || value === 'failed' ? outcomes.issue[value] : value
    return { label: t(`status.${key}`), value }
  }),
])
const stats = computed(() => statistics.map(key => {
  const count = overview.value?.[key === 'all' ? 'total' : key]
  const tone = key === 'expiring' ? 'app-tone-warning' : 'app-tone-error'
  return { key, count, tone: key === 'all' ? undefined : tone, attention: key !== 'all' && (count ?? 0) > 0 }
}))
const activeFilters = computed(() => search.value || ca.value !== '*' || schedule.value !== 'all' || issueStatus.value !== 'all' || expiry.value !== 'all' || attention.value !== 'all')
watch(list, value => {
  if (value && value.page > 1 && !value.items.length) page.value = Math.max(1, Math.ceil(value.total / value.page_size))
})
watch(jobs, value => {
  if (value && value.page > 1 && !value.items.length) jobPage.value = Math.max(1, Math.ceil(value.total / value.page_size))
})

const drawerFocus = shallowRef<HTMLElement>()
const openIssuerID = computed(() => queryText('issuer'))
const drawerName = computed(() => openIssuerID.value ? queryText('cert') || undefined : undefined)
const { data: latest, loading: detailLoading, error: detailError } = useRead(drawerName, revision, certAPI.detail, true)
const details = computed(() => latest.value?.name === drawerName.value ? latest.value : undefined)
const currentPage = computed(() => list.value?.items ?? [])
const inspection = computed(() => {
  const cert = details.value
  const issuer = cert?.issuers.find(issuer => String(issuer.issuer_id) === openIssuerID.value)
  return cert && issuer ? { cert, issuer } : undefined
})
const drawerOpen = computed({
  get: () => !!drawerName.value,
  set(value) { if (!value) replaceQuery({ cert: undefined, issuer: undefined }) },
})
function inspect(event: MouseEvent, cert: Certificate, issuer: Issuer) {
  drawerFocus.value = event.currentTarget as HTMLElement
  replaceQuery({ cert: cert.name, issuer: String(issuer.issuer_id) })
}

interface CertRow {
  id: string
  cert: Certificate
  issuer?: Issuer
  children?: CertRow[]
}
const rows = computed<CertRow[]>(() => currentPage.value.map(cert =>
  cert.issuers.length === 1
    ? { id: `cert-${cert.id}`, cert, issuer: cert.issuers[0] }
    : { id: `cert-${cert.id}`, cert, children: cert.issuers.map(issuer => ({ id: `issuer-${issuer.issuer_id}`, cert, issuer })) },
))
const columns = computed<TableColumn<CertRow>[]>(() => [
  { id: 'select' },
  { id: 'name', header: t('cert.name') },
  { id: 'validity', header: t('cert.validity') },
  { id: 'issue', header: t('cert.issue') },
  { id: 'publish', header: t('cert.publish') },
  { id: 'actions', header: t('cert.actions') },
])
const expanded = ref<Record<string, boolean>>({})
watch([rows, listKey], ([rows, key], [previousRows, oldKey]) => {
  if (key !== oldKey) expanded.value = {}
  if (attention.value === 'all' && ca.value === '*' && issueStatus.value === 'all' && expiry.value === 'all') return
  const existing = new Set(key === oldKey ? previousRows.map(row => row.id) : [])
  for (const row of rows) if (!existing.has(row.id) && row.children && row.cert.matched_issuer_ids?.length && expanded.value[row.id] === undefined) expanded.value[row.id] = true
})
function matchedIssuer(cert: Certificate, issuer: Issuer) {
  return !!cert.matched_issuer_ids?.includes(issuer.issuer_id)
}
function rowIssuers(row: CertRow) {
  return row.issuer ? [row.issuer] : row.cert.issuers
}

function certificateMetadata(cert: Certificate) {
  return [cert.domains.join(', '), cert.key_type, t(cert.enabled ? 'cert.enabled' : 'cert.disabled')].join(' · ')
}

const { selected, visibleIssuers, selectedOnPage, offPage, selection, select, keepPage } = useIssuerSelection(
  currentPage, () => toast.add({ title: t('cert.selectionChanged'), color: 'warning' }),
)
const batchTarget = ref<number | 'all'>('all')
const batchTargets = computed(() => [
  { label: t('cert.localAndAll'), value: 'all' as const },
  ...Array.from(storageNames.value, ([value, label]) => ({ label, value })),
])
watch(activity, () => selected.clear())
watch(listKey, () => { batchTarget.value = 'all' })

function refresh() {
  pollingError.value = undefined
  revision.value++
  updateClock()
}
function refreshOptions() {
  optionsRevision.value++
}
const visibleJobs = computed(() => activity.value ? jobs.value?.items ?? [] : [
  ...currentPage.value.flatMap(cert => cert.issuers.flatMap(issuer => [issuer.issue, issuer.publish])),
  ...(inspection.value ? [inspection.value.issuer.issue, inspection.value.issuer.publish] : []),
])
const { track } = useJobPolling(visibleJobs, activity, refresh, error => { pollingError.value = error })

const editing = ref(false)
const editCert = shallowRef<Certificate>()
const editFocus = shallowRef<HTMLElement>()
const operationError = shallowRef<unknown>()
const busy = ref(false)
const operationLocked = computed(() => busy.value || operationError.value instanceof NetworkError)
let actionRequest: AbortController | undefined
onBeforeUnmount(() => actionRequest?.abort())

async function runOperation(operation: (signal: AbortSignal) => Promise<void>) {
  if (operationLocked.value) return
  const controller = new AbortController()
  actionRequest = controller
  busy.value = true
  operationError.value = undefined
  try {
    await operation(controller.signal)
  } catch (error) {
    if (controller.signal.aborted) return
    if (error instanceof NetworkError) operationError.value = error
    else failed(error)
  } finally {
    if (actionRequest === controller) {
      actionRequest = undefined
      busy.value = false
    }
  }
}
watch([name, activity], () => {
  actionRequest?.abort()
  actionRequest = undefined
  busy.value = false
  operationError.value = undefined
  editing.value = false
  confirming.value = false
})
function refreshAfterError() {
  operationError.value = undefined
  refresh()
}

function focusTarget(event: Event) {
  return event.currentTarget instanceof HTMLElement ? event.currentTarget : undefined
}
function edit(event: MouseEvent, cert?: Certificate) {
  editFocus.value = focusTarget(event)
  if (!cert) {
    editCert.value = undefined
    editing.value = true
    return
  }
  void runOperation(async signal => {
    editCert.value = await certAPI.detail(cert.name, signal)
    editing.value = true
  })
}

function accepted() {
  toast.add({ title: t('cert.accepted'), description: t('cert.acceptedBody'), icon: 'i-lucide-info', color: 'info' })
}
function saved(cert: SavedCertificate) {
  const ids = cert.issuers.flatMap(issuer => issuer.task_ids)
  track(ids)
  toast.add({
    title: t('cert.saved'),
    description: ids.length ? t('cert.savedTasks', { count: ids.length }) : undefined,
    icon: 'i-lucide-circle-check', color: 'success',
  })
  refresh()
}
function editorSaved(cert: SavedCertificate) {
  if (editCert.value && editCert.value.name === drawerName.value) {
    if (cert.issuers.some(issuer => String(issuer.issuer_id) === openIssuerID.value)) {
      if (cert.name !== drawerName.value) replaceQuery({ cert: cert.name })
    } else {
      drawerOpen.value = false
    }
  }
  saved(cert)
}

interface IssuerScope { cert: Certificate; issuer: Issuer }
interface Focused { focus?: HTMLElement }
type Action =
  | (Focused & { kind: 'issue'; items: ReturnType<typeof issueSelection>[]; scope: 'row' | 'selection' })
  | (Focused & { kind: 'publish'; item: IssuerScope; storageID?: number })
  | (Focused & { kind: 'batchPublish'; items: IssuerScope[]; storageID?: number })
  | (Focused & { kind: 'remove'; cert: Certificate })
  | (Focused & { kind: 'toggle'; cert: Certificate; input: CertificateInput; preview: CertificatePreview })

const dialog = shallowRef<Action>()
const confirming = ref(false)
function show(action: Action) {
  dialog.value = action
  confirming.value = true
}
function confirmPublish(event: Event, cert: Certificate, issuer: Issuer, storageID?: number) {
  show({ kind: 'publish', item: { cert, issuer }, focus: focusTarget(event), storageID })
}
function confirmIssue(event: Event, cert: Certificate, issuers = cert.issuers) {
  const items = issuers.map(issuer => issueSelection(cert, issuer))
  show({ kind: 'issue', items, scope: 'row', focus: focusTarget(event) })
}
function confirmBatchIssue(event: Event) {
  if (!selected.size) return
  show({ kind: 'issue', items: [...selected.values()], scope: 'selection', focus: focusTarget(event) })
}
function confirmBatchPublish(event: Event) {
  if (offPage.value || !selectedOnPage.value.length) return
  const target = batchTarget.value
  show({ kind: 'batchPublish', focus: focusTarget(event), items: selectedOnPage.value, storageID: target === 'all' ? undefined : target })
}
function confirmConfig(event: Event, kind: 'remove' | 'toggle', cert: Certificate) {
  const focus = focusTarget(event)
  void runOperation(async signal => {
    const current = await certAPI.detail(cert.name, signal)
    if (kind === 'remove') {
      show({ kind, cert: current, focus })
      return
    }
    const input = { ...fullInput(current), enabled: !current.enabled }
    const preview = await certAPI.preview(input, current.id, signal)
    show({ kind, cert: current, input, preview, focus })
  })
}
async function executeConfirmed() {
  const action = dialog.value
  if (!action) return
  await runOperation(async signal => {
    switch (action.kind) {
      case 'remove':
        await certAPI.remove(action.cert.id, signal)
        toast.add({ title: t('cert.deleted'), icon: 'i-lucide-circle-check', color: 'success' })
        if (drawerName.value === action.cert.name) drawerOpen.value = false
        break
      case 'toggle':
        saved(await certAPI.save(action.input, action.cert.id, signal))
        return
      case 'batchPublish': {
        const targets = action.items.map(({ issuer }) => ({ issuer_id: issuer.issuer_id }))
        const { storageID } = action
        const items = storageID === undefined
          ? await publishBatch({ items: targets }, signal)
          : await publishBatch({ items: targets.map(target => ({ ...target, storage_id: storageID })) }, signal)
        track(items.flatMap(item => item.job_id == null ? [] : [item.job_id]))
        const labels = new Map(action.items.map(item => [item.issuer.issuer_id, issuerLabel(item)]))
        publication(t('cert.batchReport'), items, item => labels.get(item.issuer_id) ?? `#${item.issuer_id}`)
        for (const item of action.items) selected.delete(item.issuer.issuer_id)
        break
      }
      case 'issue': {
        const { items } = await certAPI.issue(action.items.map(item => item.target), signal)
        const jobs = items.flatMap(item => item.status === 'not_found' ? [] : [item.job_id])
        track([...new Set(jobs)])
        if (action.scope === 'selection' || items.length > 1) {
          const labels = new Map(action.items.map(({ target }) => [target.issuer_id, issueLabel(target)]))
          const missing = items.filter(item => item.status === 'not_found').map(item => labels.get(item.issuer_id)!)
          const title = t('cert.issueReport', {
            queued: items.filter(item => item.status === 'queued').length,
            running: items.filter(item => item.status === 'running').length,
          })
          if (missing.length) report(title, t('cert.issueMissing'), missing, 'warning')
          else toast.add({ title, color: 'info' })
          if (action.scope === 'selection') {
            for (const item of items) selected.delete(item.issuer_id)
          }
        } else if (jobs.length) accepted()
        else toast.add({ title: t('cert.issueMissing'), color: 'warning' })
        break
      }
      case 'publish': {
        const result = await publish(action.item.issuer.issuer_id, action.storageID, signal)
        if (result) track([result.job_id])
        const localStatus = result ? result.local_status : 'local_written'
        toast.add({
          title: result ? t('publish.accepted', { id: result.job_id }) : t('publish.batch.local_written'),
          description: result && localStatus ? t(`publish.batch.${localStatus}`) : undefined,
          color: localStatus === 'local_failed' ? 'warning' : result ? 'info' : 'success',
        })
        break
      }
    }
    refresh()
  })
}
const actionTitle = computed(() => {
  const action = dialog.value
  if (action?.kind === 'toggle') return t(action.input.enabled ? 'cert.enableSchedule' : 'cert.disableSchedule')
  if (action?.kind === 'remove') return t('cert.remove')
  if (action?.kind === 'issue') return t(action.scope === 'selection' ? 'cert.bulkIssue' : 'cert.issueAction')
  if (action?.kind === 'batchPublish') return t('cert.bulkPublish')
  return t('cert.publishAction')
})
const actionDescription = computed(() => {
  const action = dialog.value
  if (!action) return ''
  if (action.kind === 'remove') return t('cert.removeEffect')
  if (action.kind === 'toggle') return t(action.input.enabled ? 'editor.restoreSchedule' : 'editor.cancelSchedule')
  if (action.kind === 'issue') {
    const base = t('cert.issueEffect', action.items.length)
    return action.items.some(item => !item.enabled) ? `${base} ${t('cert.manualDisabled')}` : base
  }
  const base = t('cert.publishEffect')
  const items = action.kind === 'batchPublish' ? action.items : [action.item]
  return items.some(({ cert }) => !cert.enabled) ? `${base} ${t('cert.manualDisabled')}` : base
})
function issueLabel(target: IssueTarget) {
  return `${target.name} · ${caDisplayName(target.ca)}`
}
function issuerLabel(item: IssuerScope) {
  return `${item.cert.name} · ${caDisplayName(item.issuer.ca)}`
}
function storageName(id: number, cert: Certificate) {
  return storageNames.value.get(id)
    ?? cert.issuers.flatMap(issuer => issuer.publish_results).find(item => item.storage_id === id)?.storage_name
    ?? `#${id}`
}
function publishTargets(storageID: number | undefined, cert: Certificate) {
  if (storageID !== undefined) return storageName(storageID, cert)
  return [t('cert.localTarget'), ...cert.storage_ids.map(id => storageName(id, cert))].join(', ')
}
const actionScope = computed(() => {
  const action = dialog.value
  if (!action) return []
  if (action.kind === 'remove') return action.cert.issuers.map(issuer => `${caDisplayName(issuer.ca)} · ${localRoot.value}/${issuer.ca}/${action.cert.name}/`)
  if (action.kind === 'toggle') return action.preview.changes.map(change => {
    const effects = [change.issue !== 'unchanged' ? t(`editor.issueMode.${change.issue}`) : '',
      change.publish !== 'unchanged' ? t(`editor.publishMode.${change.publish}`) : '',
      change.cancelled_tasks?.length ? t('editor.cancelled', { tasks: change.cancelled_tasks.map(kind => t(`cert.${kind}`)).join(', ') }) : '',
      change.continuing_tasks?.length ? t('editor.continuing', { tasks: change.continuing_tasks.map(kind => t(`cert.${kind}`)).join(', ') }) : '',
      change.cancelled_storage_ids?.length ? t('editor.cancelledTargets', { names: change.cancelled_storage_ids.map(id => storageName(id, action.cert)).join(', ') }) : '',
    ].filter(Boolean)
    return `${caDisplayName(change.ca)} · ${effects.join(' · ') || t('editor.instance.keep')}`
  })
  if (action.kind === 'issue') return action.items.map(item => issueLabel(item.target))
  if (action.kind === 'batchPublish') return action.items.map(item => `${issuerLabel(item)} → ${publishTargets(action.storageID, item.cert)}`)
  return [`${issuerLabel(action.item)} → ${publishTargets(action.storageID, action.item.cert)}`]
})
function jobLink(job: JobDetail) {
  return { name: 'certificates', query: { ...route.query, cert: job.name, issuer: job.issuer_id } }
}
</script>

<template>
  <div class="page-action-layout">
    <h1 class="sr-only">{{ t(activity ? 'cert.activityView' : 'nav.certificates') }}</h1>
    <div class="page-view-toolbar">
      <div class="page-views">
        <button type="button" :aria-pressed="!activity" @click="replaceQuery({ view: undefined, cert: undefined, issuer: undefined })">{{ t('cert.configView') }}</button>
        <button type="button" :aria-pressed="activity" @click="replaceQuery({ view: 'jobs', cert: undefined, issuer: undefined })">{{ t('cert.activityView') }}</button>
      </div>
      <UButton
        v-if="!activity" type="button" color="primary" variant="solid"
        class="ms-auto" icon="i-lucide-plus" :label="t('cert.add')"
        :disabled="operationLocked" @click="edit($event)"
      />
    </div>

    <RequestError :error="operationError" refresh @refresh="refreshAfterError" />
    <RequestError :error="pollingError" />
    <ActivityTable v-if="activity" v-model:page="jobPage" v-model:kind="jobKind" v-model:status="jobStatus" :data="jobs" :loading="jobsLoading" :error="jobsError" :link="jobLink" />

    <RequestError v-if="!activity" :error="overviewError" />
    <RequestError v-if="!activity" :error="directoriesError || storagesError" refresh @refresh="refreshOptions" />

    <section v-if="!activity" class="surface certificate-ledger" :aria-label="t('cert.configView')">
      <div class="certificate-totals">
        <button
          v-for="stat in stats" :key="stat.key" type="button"
          :aria-pressed="attention === stat.key" :data-metric="stat.key"
          :class="stat.tone" :data-attention="stat.attention"
          :data-zero="stat.count === 0"
          @click="resetQuery(stat.key)"
        >
          <span class="certificate-total">{{ stat.count ?? '—' }}</span>
          <span class="certificate-total-label">{{ t(`cert.${stat.key}`) }}</span>
        </button>
      </div>
      <PageActionHeader class="list-action-header certificate-filters">
        <div class="certificate-filter-fields">
          <div class="certificate-filter">
            <span aria-hidden="true">{{ t('cert.nameFilter') }}</span>
            <UInput v-model="search" icon="i-lucide-search" :placeholder="t('cert.search')" :aria-label="t('cert.search')" />
          </div>
          <div class="certificate-filter">
            <span aria-hidden="true">{{ t('cert.filterCA') }}</span>
            <USelect v-model="ca" :items="caItems" :aria-label="t('cert.filterCA')" />
          </div>
          <div class="certificate-filter">
            <span aria-hidden="true">{{ t('cert.filterSchedule') }}</span>
            <USelect v-model="schedule" :items="scheduleItems" :aria-label="t('cert.filterSchedule')" />
          </div>
          <div class="certificate-filter">
            <span aria-hidden="true">{{ t('cert.filterIssue') }}</span>
            <USelect v-model="issueStatus" :items="issueItems" :aria-label="t('cert.filterIssue')" />
          </div>
          <div class="certificate-filter">
            <span aria-hidden="true">{{ t('cert.filterExpiry') }}</span>
            <USelect v-model="expiry" :items="expiryItems" :aria-label="t('cert.filterExpiry')" />
          </div>
        </div>
        <template v-if="activeFilters" #actions>
          <UButton color="neutral" variant="ghost" @click="resetQuery()">{{ t('common.reset') }}</UButton>
        </template>
      </PageActionHeader>

      <div v-if="selected.size" class="list-toolbar issuer-toolbar">
        <div class="flex min-w-0 grow basis-56 flex-wrap items-center gap-2">
          <span class="whitespace-nowrap font-medium" aria-live="polite">{{ t('cert.selected', selected.size) }}</span>
          <UButton color="neutral" variant="ghost" :disabled="busy" @click="selected.clear()">{{ t('cert.clearSelection') }}</UButton>
          <template v-if="offPage">
            <span class="content-note text-muted">{{ t('cert.offPage', offPage) }}</span>
            <UButton color="neutral" variant="outline" :disabled="busy || !list" @click="keepPage">{{ t('cert.keepPage') }}</UButton>
          </template>
        </div>
        <div class="ms-auto flex max-w-full flex-wrap items-center justify-end gap-3">
          <div class="flex max-w-full flex-wrap items-center gap-2">
            <USelect v-model="batchTarget" class="min-w-0 max-w-48" :disabled="!!offPage" :items="batchTargets" :aria-label="t('editor.storage')" />
            <UButton color="neutral" variant="outline" :disabled="operationLocked || !!offPage" @click="confirmBatchPublish">{{ t('cert.bulkPublish') }}</UButton>
          </div>
          <UButton color="primary" variant="solid" :disabled="operationLocked" @click="confirmBatchIssue">{{ t('cert.bulkIssue') }}</UButton>
        </div>
      </div>

      <div v-if="listError" class="p-3"><RequestError :error="listError" /></div>
      <template v-if="rows.length">
        <UTable
          v-model:expanded="expanded" :data="rows" :columns="columns"
          :get-row-id="row => row.id" :get-sub-rows="row => row.children" class="cert-table certificate-config-table"
        >
          <template #select-header>
            <UCheckbox :model-value="selection(visibleIssuers)" :aria-label="t('cert.selectPage')" @update:model-value="select(visibleIssuers, $event === true)" />
          </template>
          <template #select-cell="{ row }">
            <UCheckbox
              :model-value="selection(rowIssuers(row.original))"
              :aria-label="t('cert.select', { name: row.depth && row.original.issuer ? caDisplayName(row.original.issuer.ca) : row.original.cert.name })"
              @update:model-value="select(rowIssuers(row.original), $event === true)"
            />
          </template>
          <template #name-cell="{ row }">
            <div
              v-if="row.depth && row.original.issuer"
              class="certificate-name-cell issuer-row"
            >
              <button type="button" class="issuer-title justify-self-start text-start" @click="inspect($event, row.original.cert, row.original.issuer)">
                {{ caDisplayName(row.original.issuer.ca) }}
              </button>
            </div>
            <div v-else class="certificate-name-cell items-start">
              <UButton
                v-if="row.getCanExpand()" size="xs" color="neutral" variant="ghost" class="certificate-expand app-row-action"
                icon="i-lucide-chevron-right"
                :aria-label="t(row.getIsExpanded() ? 'cert.collapse' : 'cert.expand', { name: row.original.cert.name })"
                :aria-expanded="row.getIsExpanded()"
                @click="row.toggleExpanded()"
              />
              <div class="col-start-2 grid min-w-0">
                <span class="certificate-config-name">{{ row.original.cert.name }}</span>
                <div class="certificate-config-meta flex min-w-0 items-center gap-2">
                  <span class="max-w-80 truncate" :title="certificateMetadata(row.original.cert)">{{ certificateMetadata(row.original.cert) }}</span>
                  <button v-if="row.original.issuer" class="issuer-title shrink-0 whitespace-nowrap" type="button" @click="inspect($event, row.original.cert, row.original.issuer)">{{ caDisplayName(row.original.issuer.ca) }}</button>
                </div>
              </div>
            </div>
          </template>
          <template #validity-cell="{ row }">
            <CertificateExpiry :class="{ 'certificate-instance-expiry': row.depth > 0 }"
              :issuers="rowIssuers(row.original)" :now="now" show-expiry-date />
          </template>
          <template #issue-cell="{ row }"><CertificateIssuance :issuers="rowIssuers(row.original)" /></template>
          <template #publish-cell="{ row }"><CertificatePublish :issuers="rowIssuers(row.original)" /></template>
          <template #actions-cell="{ row }">
            <CertificateActions
              :config="row.depth === 0" :issuer="row.original.issuer" :enabled="row.original.cert.enabled" :busy="operationLocked"
              @edit="edit($event, row.original.cert)"
              @remove="confirmConfig($event, 'remove', row.original.cert)"
              @toggle="confirmConfig($event, 'toggle', row.original.cert)"
              @issue="confirmIssue($event, row.original.cert, rowIssuers(row.original))"
              @publish="row.original.issuer && confirmPublish($event, row.original.cert, row.original.issuer)"
            />
          </template>
        </UTable>

        <div class="cert-cards divide-y divide-default">
          <div class="p-3.5">
            <UCheckbox :model-value="selection(visibleIssuers)" :label="t('cert.selectPage')" @update:model-value="select(visibleIssuers, $event === true)" />
          </div>
          <article v-for="{ cert } in rows" :key="cert.id" class="grid grid-cols-[auto_minmax(0,1fr)] items-start gap-2 p-3.5">
            <UCheckbox :model-value="selection(cert.issuers)" :aria-label="t('cert.select', { name: cert.name })" @update:model-value="select(cert.issuers, $event === true)" />
            <div class="mb-1.5 grid min-w-0 grid-cols-1 gap-1">
              <span class="certificate-config-name wrap-anywhere">{{ cert.name }}</span>
              <p class="certificate-config-meta truncate" :title="certificateMetadata(cert)">{{ certificateMetadata(cert) }}</p>
              <CertificateActions
                config :enabled="cert.enabled" :busy="operationLocked"
                @issue="confirmIssue($event, cert)" @edit="edit($event, cert)"
                @remove="confirmConfig($event, 'remove', cert)" @toggle="confirmConfig($event, 'toggle', cert)"
              />
            </div>
            <div v-for="issuer in cert.issuers" :key="issuer.issuer_id"
              class="col-start-2 flex min-w-0 items-start gap-2 rounded-lg border border-default bg-muted p-3.5"
              :data-selected="matchedIssuer(cert, issuer) || selected.has(issuer.issuer_id)">
              <UCheckbox
                v-if="cert.issuers.length > 1" class="shrink-0"
                :model-value="selected.has(issuer.issuer_id)" :aria-label="t('cert.select', { name: caDisplayName(issuer.ca) })"
                @update:model-value="select([issuer], $event === true)"
              />
              <div class="grid min-w-0 flex-1 grid-cols-1 gap-1.5">
                <button type="button" class="issuer-title justify-self-start text-start wrap-anywhere" @click="inspect($event, cert, issuer)">{{ caDisplayName(issuer.ca) }}</button>
                <CertificateExpiry class="certificate-instance-expiry" :issuers="[issuer]" :now="now" show-expiry-date inline />
                <dl class="issuer-statuses grid grid-cols-2 gap-2">
                  <div>
                    <dt class="text-muted">{{ t('cert.issue') }}</dt>
                    <dd><CertificateIssuance :issuers="[issuer]" /></dd>
                  </div>
                  <div>
                    <dt class="text-muted">{{ t('cert.publish') }}</dt>
                    <dd><CertificatePublish :issuers="[issuer]" /></dd>
                  </div>
                </dl>
                <footer class="border-t border-default pt-1.5">
                  <CertificateActions
                    :issuer="issuer" :busy="operationLocked"
                    @issue="confirmIssue($event, cert, [issuer])"
                    @publish="confirmPublish($event, cert, issuer)"
                  />
                </footer>
              </div>
            </div>
          </article>
        </div>
      </template>

      <p v-else-if="listLoading" role="status" class="list-message">{{ t('common.loading') }}</p>
      <div v-else-if="!listError && list" class="certificate-empty">
        <span v-if="!activeFilters" class="certificate-empty-mark" aria-hidden="true">
          <img :src="certificateIcon" width="20" height="20" alt="" class="size-5">
        </span>
        <h2>{{ t(activeFilters ? 'cert.noResults' : 'cert.empty') }}</h2>
        <div v-if="!activeFilters" class="certificate-empty-actions">
          <UButton :to="{ name: 'dns' }" color="neutral" variant="outline">{{ t('cert.setupDNS') }}</UButton>
          <UButton type="button" color="primary" variant="solid" icon="i-lucide-plus" :disabled="operationLocked" @click="edit($event)">{{ t('cert.add') }}</UButton>
        </div>
      </div>

      <footer v-if="list" class="list-results">
        <span class="text-xs text-muted" aria-live="polite">{{ t('cert.results', { count: list.total }) }}</span>
        <UPagination v-if="list.total > list.page_size" v-model:page="page" :total="list.total" :items-per-page="list.page_size" :sibling-count="0" />
      </footer>
    </section>

    <CertificateEditor v-model:open="editing" :certificate="editCert" :return-focus="editFocus" :local-root="localRoot" @saved="editorSaved" />
    <IssuerDrawer
      v-model:open="drawerOpen" :certificate="inspection?.cert" :issuer="inspection?.issuer" :now="now" :return-focus="drawerFocus"
      :loading="detailLoading" :error="detailError" :busy="operationLocked"
      @issue="inspection && confirmIssue($event, inspection.cert, [inspection.issuer])"
      @publish="(event, storageID) => inspection && confirmPublish(event, inspection.cert, inspection.issuer, storageID)"
    />
    <ConfirmDialog
      v-model:open="confirming" :title="actionTitle" :description="actionDescription" :scope="actionScope"
      :destructive="dialog?.kind === 'remove'" :return-focus="dialog?.focus" @confirm="executeConfirmed"
    />
  </div>
</template>
