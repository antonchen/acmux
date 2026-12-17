<script setup lang="ts">
import UPagination from '@nuxt/ui/components/Pagination.vue'
import USelect from '@nuxt/ui/components/Select.vue'
import UTable from '@nuxt/ui/components/Table.vue'
import type { TableColumn } from '@nuxt/ui'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, type RouteLocationRaw } from 'vue-router'
import type { JobDetail, Page } from '../../api/certs'
import JobErrorMessage from '../../components/JobErrorMessage.vue'
import StatusBadge from '../../components/StatusBadge.vue'
import RequestError from './RequestError.vue'
import { jobStatuses } from './presentation'
import { caDisplayName } from '../../locales/caNames'

defineProps<{
  data?: Page<JobDetail>
  loading: boolean
  error: unknown
  link: (job: JobDetail) => RouteLocationRaw
}>()
const kind = defineModel<string>('kind', { required: true })
const status = defineModel<string>('status', { required: true })
const page = defineModel<number>('page', { required: true })
const { t, d } = useI18n()
const kinds = computed(() => ['all', 'issue', 'publish'].map(value => ({
  value, label: t(value === 'all' ? 'common.all' : `cert.${value}`),
})))
const statuses = computed(() => [{ value: 'all', label: t('common.all') }, ...jobStatuses.map(value => ({
  value, label: t(value === 'failed' ? 'cert.taskFailed' : `status.${value}`),
}))])
const columns = computed<TableColumn<JobDetail>[]>(() => [
  { id: 'name', header: t('cert.jobCertificate') },
  { id: 'kind', header: t('cert.jobKind') },
  { id: 'status', header: t('cert.jobStatus') },
  { id: 'phase', header: t('cert.phaseLabel') },
  { id: 'time', header: t('cert.nextRun') },
  { id: 'error', header: t('cert.jobError') },
])
</script>

<template>
  <section class="surface min-w-0">
    <div class="list-toolbar">
      <USelect v-model="kind" :items="kinds" :aria-label="t('cert.jobKind')" icon="i-lucide-list-filter" />
      <USelect v-model="status" :items="statuses" :aria-label="t('cert.jobStatus')" icon="i-lucide-activity" />
    </div>
    <div v-if="error" class="p-3"><RequestError :error="error" /></div>
    <UTable v-if="data?.items.length" :data="data.items" :columns="columns" :get-row-id="job => String(job.id)">
      <template #name-cell="{ row: { original: job } }">
        <RouterLink :to="link(job)" class="app-link grid gap-1 font-medium">
          <span>{{ job.name }}</span>
          <span class="table-note text-xs text-muted">{{ caDisplayName(job.ca) }} · #{{ job.id }}</span>
        </RouterLink>
      </template>
      <template #kind-cell="{ row }">{{ t(`cert.${row.original.kind}`) }}</template>
      <template #status-cell="{ row: { original: job } }"><StatusBadge :category="job.kind" :status="job.status" /></template>
      <template #phase-cell="{ row: { original: job } }">{{ job.phase ? t(`cert.phase.${job.phase}`, job.phase) : '—' }}</template>
      <template #time-cell="{ row: { original: job } }"><span class="table-note text-muted">{{ job.next_run_at === null ? '—' : d(job.next_run_at * 1000, 'dateTime') }}</span></template>
      <template #error-cell="{ row: { original: job } }"><JobErrorMessage v-if="job.last_error" class="table-note" :code="job.last_error.code" /></template>
    </UTable>
    <p v-else-if="loading" class="list-message" role="status">{{ t('common.loading') }}</p>
    <p v-else-if="!error" class="list-message">{{ t('cert.noTasks') }}</p>
    <footer v-if="data" class="list-results">
      <span class="text-xs text-muted" aria-live="polite">{{ t('cert.jobCount', { count: data.total }) }}</span>
      <UPagination v-if="data.total > data.page_size" v-model:page="page" :total="data.total" :items-per-page="data.page_size" :sibling-count="0" />
    </footer>
  </section>
</template>
