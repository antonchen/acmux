<script setup lang="ts" generic="T extends AccountSummary">
import UButton from '@nuxt/ui/components/Button.vue'
import PageActionHeader from '../../components/PageActionHeader.vue'
import { useAutoRefresh } from '../../composables/useAutoRefresh'
import UPagination from '@nuxt/ui/components/Pagination.vue'
import { useToast } from '@nuxt/ui/composables'
import { onScopeDispose, shallowRef, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { AccountSummary, Page } from '../../api/accounts'
import { ApiError } from '../../api/client'
import ConfirmDialog from '../../components/ConfirmDialog.vue'
import { requestError, useQuery } from './useQuery'

const props = defineProps<{
  title: string
  addLabel?: string
  detailLabel: string
  stackDetails?: boolean
  revision: number
  load: (page: number, pageSize: number, signal: AbortSignal) => Promise<Page<T>>
  remove: (id: number, signal: AbortSignal) => Promise<void>
}>()
const emit = defineEmits<{ add: [focus: HTMLElement]; edit: [account: T, focus: HTMLElement] }>()
defineSlots<{ detail: (props: { account: T }) => unknown }>()

const { t } = useI18n()
const toast = useToast()
const page = ref(1)
const pageSize = 20
const { data: listing, error, pending, reload, refreshInBackground } = useQuery(signal => props.load(page.value, pageSize, signal))
watch([page, () => props.revision], reload, { immediate: true })
watch(listing, current => {
  if (!current || current.page !== page.value) return
  const lastPage = Math.max(1, Math.ceil(current.total / current.page_size))
  if (page.value > lastPage) page.value = lastPage
})
useAutoRefresh(refreshInBackground)

const confirmation = ref(false)
const selected = shallowRef<T>()
const deleteFocus = shallowRef<HTMLElement>()
const deleting = ref(false)
const deleteError = ref<{ key: string; name: string }>()
const lifetime = new AbortController()
onScopeDispose(() => lifetime.abort())

function confirmDelete(account: T, event: MouseEvent) {
  selected.value = account
  deleteFocus.value = event.currentTarget as HTMLElement
  deleteError.value = undefined
  confirmation.value = true
}

async function remove() {
  const account = selected.value
  if (!account || deleting.value) return
  deleting.value = true
  try {
    await props.remove(account.id, lifetime.signal)
    if (lifetime.signal.aborted) return
    toast.add({ title: t('accounts.deleted'), color: 'success' })
    await reload()
  } catch (cause) {
    if (lifetime.signal.aborted) return
    const key = cause instanceof ApiError && cause.status === 409
      ? account.cert_count > 0 ? 'accounts.referenced' : 'accounts.deleteConflict'
      : requestError(cause)
    deleteError.value = { key, name: account.name }
  } finally {
    if (!lifetime.signal.aborted) deleting.value = false
  }
}
</script>

<template>
  <h1 class="sr-only">{{ title }}</h1>
  <PageActionHeader :label="addLabel ?? t('accounts.add')" @action="emit('add', $event.currentTarget as HTMLElement)" />

  <section class="surface min-w-0 overflow-hidden" :aria-busy="pending || deleting">
    <div v-if="error || deleteError" class="list-toolbar">
      <p v-if="deleteError" role="alert" class="text-error">{{ t(deleteError.key, { name: deleteError.name }) }}</p>
      <p v-if="error" role="alert" class="text-error">{{ t(error) }}</p>
    </div>

    <p v-if="pending && listing?.page !== page" class="list-message" role="status">{{ t('accounts.loading') }}</p>
    <div v-else-if="listing?.page === page && listing.items.length" class="overflow-x-auto">
      <table class="app-table w-full text-start text-sm max-md:[&_th]:px-[0.5em] max-md:[&_td]:px-[0.5em]" :class="{ 'account-table-stacked': stackDetails }">
        <thead class="border-b border-default text-muted">
          <tr>
            <th scope="col" class="px-4 py-3 text-start font-medium wrap-anywhere">{{ t('accounts.name') }}</th>
            <th scope="col" class="px-4 py-3 text-start font-medium wrap-anywhere">{{ detailLabel }}</th>
            <th scope="col" class="px-4 py-3 text-end font-medium wrap-anywhere">{{ t('accounts.references') }}</th>
            <th scope="col" class="px-4 py-3 text-end font-medium">{{ t('accounts.actions') }}</th>
          </tr>
        </thead>
        <tbody class="divide-y divide-default">
          <tr v-for="account in listing.items" :key="account.id" class="h-[var(--app-row-height)]">
            <th scope="row" class="px-4 py-2 text-start font-medium wrap-anywhere">{{ account.name }}</th>
            <td class="px-4 py-2 wrap-anywhere"><slot name="detail" :account="account" /></td>
            <td class="px-4 py-2 text-end tabular-nums"><span :class="{ 'text-muted': account.cert_count === 0 }">{{ account.cert_count }}</span></td>
            <td class="px-4 py-2">
              <div class="flex flex-col items-end gap-1 md:flex-row md:justify-end">
                <UButton
                  size="sm" variant="ghost" class="app-row-action" :disabled="deleting" :label="t('cert.edit')"
                  :aria-label="t('accounts.editNamed', { name: account.name })"
                  @click="emit('edit', account, $event.currentTarget as HTMLElement)"
                />
                <UButton
                  size="sm" variant="ghost" class="app-row-action" data-tone="error" :disabled="deleting" :label="t('cert.removeShort')"
                  :aria-label="t('accounts.deleteNamed', { name: account.name })" @click="confirmDelete(account, $event)"
                />
              </div>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <p v-else-if="!error" class="list-message">{{ t('accounts.empty') }}</p>

    <footer v-if="listing" class="list-results">
      <span class="text-xs text-muted" aria-live="polite">{{ t('accounts.total', { count: listing.total }) }}</span>
      <UPagination
        v-if="listing.total > pageSize" v-model:page="page" :total="listing.total"
        :items-per-page="pageSize" :sibling-count="0" :disabled="deleting"
      />
    </footer>
  </section>

  <ConfirmDialog
    v-model:open="confirmation" :title="t('accounts.delete')" :description="t('accounts.deleteDescription')"
    :scope="selected ? [selected.name] : []" :return-focus="deleteFocus" destructive @confirm="remove"
  />
</template>
