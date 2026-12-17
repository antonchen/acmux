<script setup lang="ts">
import { useOperationToast } from '../composables/useOperationToast'
import UButton from '@nuxt/ui/components/Button.vue'
import UCheckbox from '@nuxt/ui/components/Checkbox.vue'
import UPagination from '@nuxt/ui/components/Pagination.vue'
import USelect from '@nuxt/ui/components/Select.vue'
import UTable from '@nuxt/ui/components/Table.vue'
import type { TableColumn } from '@nuxt/ui'
import { computed, onMounted, onScopeDispose, ref, shallowRef, watch, h } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { ApiError } from '../api/client'
import { certAPI, type Page, type RemoteStatus } from '../api/certs'
import { listPublishRecords, publishStatuses, publish, publishBatch, type BatchResult, type PublishRow } from '../api/publish'
import { storageAPI } from '../api/storages'
import ConfirmDialog from '../components/ConfirmDialog.vue'
import JobErrorMessage from '../components/JobErrorMessage.vue'
import PageActionHeader from '../components/PageActionHeader.vue'
import StatusBadge from '../components/StatusBadge.vue'
import { useAutoRefresh } from '../composables/useAutoRefresh'
import { caDisplayName } from '../locales/caNames'
import { outcomes } from '../locales/status'
import { useQuery } from './accounts/useQuery'
import RequestError from './certificates/RequestError.vue'
import { isActive } from './certificates/presentation'
import { useRead } from './certificates/useRead'
import PublishNav from './publish/PublishNav.vue'

const { t } = useI18n()
const lifetime = new AbortController()
const page = ref(1)
const storage = ref<number | 'all'>('all')
const local = computed(() => storage.value === 0)
const status = ref<RemoteStatus | 'all'>('all')
const data = shallowRef<Page<PublishRow>>()
const listError = shallowRef<unknown>()
const { toast, failed, publication } = useOperationToast()
let listRequest: AbortController | undefined

const storages = useQuery(storageAPI.list)
const targetLabel = (id: number, name: string) => id === 0 ? t('cert.localTarget') : name
const storageNames = computed(() => new Map(storages.data.value?.items.map(item => [item.id, targetLabel(item.id, item.name)])))
const storageItems = computed(() => [
  { label: t('common.all'), value: 'all' as const },
  ...Array.from(storageNames.value, ([value, label]) => ({ label, value })),
])
const statusItems = computed(() => [
  { label: t('common.all'), value: 'all' as const },
  ...publishStatuses.map(value => ({ label: t(`publish.filterStatuses.${value}`), value })),
])
const columns = computed<TableColumn<PublishRow>[]>(() => [
  { id: 'select' },
  { id: 'name', header: t('publish.certificate') },
  { id: 'ca', accessorFn: row => caDisplayName(row.ca), header: t('publish.ca') },
  { id: 'storage', header: t('publish.storage'), accessorFn: row => targetLabel(row.storage_id, row.storage_name) },
  { id: 'status', header: t('publish.status') },
  { id: 'actions', header: t('cert.actions') },
])
const rows = computed(() => data.value?.items ?? [])
const filtered = computed(() => storage.value !== 'all' || status.value !== 'all')

async function refreshList() {
  listRequest?.abort()
  const request = new AbortController()
  listRequest = request
  const { signal } = request
  try {
    const result = await listPublishRecords(page.value, {
      storage_id: storage.value === 'all' ? undefined : storage.value,
      status: status.value === 'all' ? undefined : status.value,
    }, signal)
    signal.throwIfAborted()
    const lastPage = Math.max(1, Math.ceil(result.total / result.page_size))
    if (page.value > lastPage) {
      page.value = lastPage
      return
    }
    data.value = result
    listError.value = undefined
  } catch (error) {
    if (!signal.aborted) listError.value = error
  } finally {
    if (listRequest === request) listRequest = undefined
  }
}

onMounted(storages.reload)
useAutoRefresh(() => {
  if (!listRequest) void refreshList()
  storages.refreshInBackground()
  if (shouldRefreshJob.value) refreshJob()
})
onScopeDispose(() => {
  lifetime.abort()
  listRequest?.abort()
})

function resetFilters() {
  storage.value = 'all'
  status.value = 'all'
}

watch(storages.data, list => {
  if (list && typeof storage.value === 'number' && !storageNames.value.has(storage.value)) storage.value = 'all'
})

const selected = ref(new Set<string>())
const rowKey = (row: PublishRow | BatchResult) => `${row.issuer_id}:${row.storage_id ?? 'all'}`
const certificateRoute = (row: PublishRow) => ({ name: 'certificates', query: { cert: row.name, issuer: row.issuer_id } })
const instanceLabel = (row: PublishRow) => `${row.name} · ${caDisplayName(row.ca)}`
const rowLabel = (row: PublishRow) => `${instanceLabel(row)} → ${targetLabel(row.storage_id, row.storage_name)}`
const selectedRows = computed(() => rows.value.filter(row => selected.value.has(rowKey(row))))
const selectedLocal = computed(() => selectedRows.value.every(row => row.storage_id === 0))
const pageChecked = computed(() => {
  if (!selectedRows.value.length) return false
  return selectedRows.value.length === rows.value.length ? true : 'indeterminate'
})
function select(items: PublishRow[], checked: boolean) {
  for (const row of items) {
    if (checked) selected.value.add(rowKey(row))
    else selected.value.delete(rowKey(row))
  }
}

watch(storage, id => { if (id === 0) status.value = 'all' }, { flush: 'sync' })
watch([storage, status], () => { page.value = 1 }, { flush: 'sync' })
watch([page, storage, status], () => {
  selected.value.clear()
  data.value = undefined
  listError.value = undefined
  void refreshList()
}, { immediate: true })
watch(rows, items => {
  const visible = new Set(items.map(rowKey))
  for (const key of selected.value) {
    if (!visible.has(key)) selected.value.delete(key)
  }
})

type Action = { focus?: HTMLElement } & (
  | { kind: 'single'; row: PublishRow }
  | { kind: 'selected'; items: PublishRow[] }
  | { kind: 'all'; storageID: number | 'all'; target: string }
)
const action = shallowRef<Action>()
const confirming = ref(false)
const submitting = ref(false)
const jobID = ref<string>()
const { data: job, error: jobError, refresh: refreshJob } = useRead(jobID, ref(0), (id, signal) => certAPI.job(Number(id), signal))
const shouldRefreshJob = computed(() => {
  if (jobID.value === undefined || (jobError.value instanceof ApiError && jobError.value.status === 404)) return false
  return job.value === undefined || isActive(job.value)
})
watch(job, result => {
  if (!result || isActive(result)) return
  jobID.value = undefined
  if (result.status !== 'succeeded' && result.status !== 'failed') return
  const outcome = outcomes.publish[result.status]
  const code = result.last_error?.code
  toast.add({
    title: `${result.name} · ${caDisplayName(result.ca)} · ${t(`status.${outcome}`)}`,
    description: code ? () => h(JobErrorMessage, { code }) : undefined,
    color: result.status === 'succeeded' ? 'success' : 'error',
  })
})
const confirmationMode = computed(() => {
  const current = action.value
  if (!current) return 'remote'
  if (current.kind === 'selected') {
    if (current.items.every(row => row.storage_id === 0)) return 'local'
    return current.items.some(row => row.storage_id === 0) ? 'mixed' : 'remote'
  }
  const id = current.kind === 'all' ? current.storageID : current.row.storage_id
  if (id === 'all') return 'system'
  return id === 0 ? 'local' : 'remote'
})
const confirmationTitle = computed(() => {
  if (confirmationMode.value === 'local') return t('publish.confirmLocal')
  return t(action.value?.kind === 'all' ? 'publish.confirmAll' : 'publish.confirm')
})
const rowActionDisabled = computed(() => submitting.value || !!listError.value)
function rowActionLabel(row: PublishRow) {
  return t(row.storage_id === 0 ? 'publish.writeLocal' : 'publish.republish')
}
const confirmationScope = computed(() => {
  const current = action.value
  if (!current) return []
  if (current.kind === 'all') {
    if (current.storageID === 'all') return [t('publish.systemScope')]
    return [t(current.storageID === 0 ? 'publish.localAllScope' : 'publish.allScope', { target: current.target })]
  }
  return current.kind === 'single' ? [rowLabel(current.row)] : current.items.map(rowLabel)
})
const allTarget = computed(() => storage.value === 'all' ? t('cert.localAndAll') : storageNames.value.get(storage.value))

function confirm(event: Event, kind: Action['kind'], row?: PublishRow) {
  const focus = event.currentTarget instanceof HTMLElement ? event.currentTarget : undefined
  if (kind === 'all') {
    if (!allTarget.value) return
    action.value = { kind, storageID: storage.value, target: allTarget.value, focus }
  } else if (kind === 'single') {
    if (!row) return
    action.value = { kind, row, focus }
  } else {
    if (!selectedRows.value.length) return
    action.value = { kind, items: selectedRows.value, focus }
  }
  confirming.value = true
}

async function submit() {
  const current = action.value
  if (!current || submitting.value) return
  submitting.value = true
  const { signal } = lifetime
  try {
    if (current.kind === 'single') {
      const result = await publish(current.row.issuer_id, current.row.storage_id, signal)
      if (signal.aborted) return
      if (result) {
        jobID.value = String(result.job_id)
        toast.add({ title: t('publish.accepted', { id: result.job_id }), description: t('publish.acceptedScope'), color: 'info' })
      } else toast.add({ title: t('publish.batch.local_written'), color: 'success' })
    } else {
      const labels = new Map<string, string>()
      let items: BatchResult[]
      if (current.kind === 'selected') {
        for (const row of current.items) labels.set(rowKey(row), rowLabel(row))
        items = await publishBatch({ items: current.items.map(({ issuer_id, storage_id }) => ({ issuer_id, storage_id })) }, signal)
      } else if (current.storageID === 'all') {
        for (const row of rows.value) labels.set(`${row.issuer_id}:all`, instanceLabel(row))
        items = await publishBatch({ all: true }, signal)
      } else {
        for (const row of rows.value) labels.set(rowKey(row), rowLabel(row))
        items = await publishBatch({ all: true, storage_id: current.storageID }, signal)
      }
      if (signal.aborted) return
      const title = current.kind === 'all' ? t('publish.batchResult', { target: current.target }) : t('publish.selectedResult')
      publication(title, items, item => labels.get(rowKey(item)) ?? t('publish.issuer', { id: item.issuer_id }))
      if (current.kind === 'selected') select(current.items, false)
    }
  } catch (error) {
    if (signal.aborted) return
    if (current.kind === 'single' && current.row.storage_id === 0 && error instanceof ApiError && error.status === 500) {
      toast.add({ title: t('publish.batch.local_failed'), color: 'error' })
    } else failed(error)
  } finally {
    submitting.value = false
    if (!signal.aborted) void refreshList()
  }
}
</script>

<template>
  <div class="page-action-layout">
    <h1 class="sr-only">{{ t('publish.records') }}</h1>
    <PublishNav>
      <template #actions>
        <UButton
          type="button" color="primary" variant="solid" :label="t('publish.republish')"
          :icon="local ? 'i-lucide-folder' : 'i-lucide-cloud-upload'"
          :disabled="submitting || !allTarget" @click="confirm($event, 'all')"
        />
      </template>
    </PublishNav>

    <RequestError :error="jobError" />
    <section class="surface min-w-0 overflow-hidden" :aria-busy="!data && !listError">
      <PageActionHeader class="list-action-header">
        <div class="flex flex-wrap items-end gap-3">
          <div class="grid gap-1 text-xs text-muted">
            <span class="list-filter-label" aria-hidden="true">{{ t('publish.storage') }}</span>
            <USelect v-model="storage" :items="storageItems" :aria-label="t('publish.filterStorage')"
              :title="allTarget" class="w-36 max-w-full" :ui="{ itemLabel: 'whitespace-normal wrap-anywhere' }" />
          </div>
          <div v-if="!local" class="grid gap-1 text-xs text-muted">
            <span class="list-filter-label" aria-hidden="true">{{ t('publish.uploadStatus') }}</span>
            <USelect v-model="status" :items="statusItems" :aria-label="t('publish.uploadStatus')" class="w-36 max-w-full" />
          </div>
        </div>
        <template #actions>
          <UButton v-if="filtered" color="neutral" variant="ghost" @click="resetFilters">{{ t('common.reset') }}</UButton>
        </template>
      </PageActionHeader>

      <RequestError class="m-3" :error="listError" refresh @refresh="refreshList" />
      <p v-if="storages.error.value" class="list-message text-error" role="alert">{{ t(storages.error.value) }}</p>
      <p v-if="!data && !listError" role="status" class="list-message">{{ t('publish.loading') }}</p>
      <p v-else-if="data && !rows.length" class="list-message">
        {{ t(local ? 'publish.localEmpty' : 'publish.noMatches') }}
      </p>

      <template v-if="rows.length">
        <div v-if="selectedRows.length" class="list-toolbar">
          <span class="font-medium" aria-live="polite">{{ t(selectedLocal ? 'publish.localSelected' : 'publish.selected', selectedRows.length) }}</span>
          <UButton color="neutral" variant="outline" :disabled="rowActionDisabled" @click="confirm($event, 'selected')">
            {{ t(selectedLocal ? 'publish.writeSelected' : 'publish.republishSelected') }}
          </UButton>
        </div>

        <UTable :data="rows" :columns="columns" :get-row-id="rowKey" class="cert-table">
          <template #select-header>
            <UCheckbox :model-value="pageChecked" :aria-label="t('cert.selectPage')" @update:model-value="select(rows, $event === true)" />
          </template>
          <template #select-cell="{ row }">
            <UCheckbox :model-value="selected.has(rowKey(row.original))" :aria-label="t('cert.select', { name: rowLabel(row.original) })" @update:model-value="select([row.original], $event === true)" />
          </template>
          <template #name-cell="{ row }">
            <RouterLink :to="certificateRoute(row.original)" class="publish-certificate-link">{{ row.original.name }}</RouterLink>
          </template>
          <template #status-cell="{ row }">
            <div class="grid justify-items-start gap-1">
              <StatusBadge category="remote" :status="row.original.status || 'unrecorded'" />
              <JobErrorMessage v-if="row.original.status && row.original.last_error" class="table-note wrap-anywhere text-xs text-error" :code="row.original.last_error.code" />
            </div>
          </template>
          <template #actions-cell="{ row }">
            <UButton size="sm" variant="ghost" class="app-row-action" :disabled="rowActionDisabled" @click="confirm($event, 'single', row.original)">{{ rowActionLabel(row.original) }}</UButton>
          </template>
        </UTable>

        <div class="cert-cards divide-y divide-default">
          <div class="p-3.5"><UCheckbox :model-value="pageChecked" :label="t('cert.selectPage')" @update:model-value="select(rows, $event === true)" /></div>
          <article v-for="row in rows" :key="rowKey(row)" class="grid grid-cols-[auto_minmax(0,1fr)] items-center gap-x-2 gap-y-1 p-3.5">
            <UCheckbox :model-value="selected.has(rowKey(row))" :aria-label="t('cert.select', { name: rowLabel(row) })" @update:model-value="select([row], $event === true)" />
            <RouterLink :to="certificateRoute(row)" class="publish-certificate-link">{{ row.name }}</RouterLink>
            <div class="col-start-2 flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
              <p class="table-note flex min-w-0 max-w-full flex-auto basis-24 items-center gap-1 text-sm text-muted">
                <span class="truncate" :title="caDisplayName(row.ca)">{{ caDisplayName(row.ca) }}</span>
                <span>·</span>
                <span class="max-w-1/2 shrink-0 truncate" :title="targetLabel(row.storage_id, row.storage_name)">{{ targetLabel(row.storage_id, row.storage_name) }}</span>
              </p>
              <StatusBadge class="shrink-0 whitespace-nowrap" category="remote" :status="row.status || 'unrecorded'" />
            </div>
            <JobErrorMessage v-if="row.status && row.last_error" class="col-start-2 table-note wrap-anywhere text-xs text-error" :code="row.last_error.code" />
            <UButton size="sm" variant="ghost" class="app-row-action publish-row-action col-start-2 mt-1 justify-self-start" :disabled="rowActionDisabled" @click="confirm($event, 'single', row)">{{ rowActionLabel(row) }}</UButton>
          </article>
        </div>
      </template>

      <footer v-if="data" class="list-results">
        <span class="text-xs text-muted" aria-live="polite">{{ t(local ? 'publish.localResults' : 'publish.results', data.total) }}</span>
        <UPagination v-if="data.total > data.page_size" v-model:page="page" :total="data.total" :items-per-page="data.page_size" :sibling-count="0" />
      </footer>
    </section>

    <ConfirmDialog
      v-model:open="confirming"
      :title="confirmationTitle"
      :description="t(`publish.${confirmationMode}Effect`)"
      :scope="confirmationScope" :return-focus="action?.focus" @confirm="submit"
    />
  </div>
</template>
