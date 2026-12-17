<script setup lang="ts">
import UAlert from '@nuxt/ui/components/Alert.vue'
import UButton from '@nuxt/ui/components/Button.vue'
import { computed, onMounted, onScopeDispose, ref, shallowRef } from 'vue'
import { useI18n } from 'vue-i18n'
import { ApiError } from '../api/client'
import { storageAPI, type Storage } from '../api/storages'
import ConfirmDialog from '../components/ConfirmDialog.vue'
import { useAutoRefresh } from '../composables/useAutoRefresh'
import { useQuery } from './accounts/useQuery'
import RequestError from './certificates/RequestError.vue'
import PublishNav from './publish/PublishNav.vue'
import StorageEditor from './publish/StorageEditor.vue'

const { t } = useI18n()
const { data, error, pending, reload, refreshInBackground } = useQuery(storageAPI.list)
const storageCards = computed(() => {
  if (!data.value) return []
  const { items, providers } = data.value
  const providerNames = new Map(providers.map(provider => [provider.type, provider.name]))
  return items.slice()
    .sort((a, b) => Number(a.required) - Number(b.required))
    .map(item => ({
      item,
      title: item.required ? t('storages.local') : item.name,
      address: item.required ? item.path : storageAddress(item),
      provider: providerNames.get(item.type),
    }))
})
onMounted(reload)
useAutoRefresh(refreshInBackground)

const lifetime = new AbortController()
onScopeDispose(() => lifetime.abort())
const editor = shallowRef<{ mode: 'create' | 'edit' | 'copy'; storage?: Storage; focus?: HTMLElement }>()
const deletion = shallowRef<{ storage: Storage; focus?: HTMLElement }>()
const confirming = ref(false)
const busy = ref(false)
const writeError = shallowRef<unknown>()

function storageAddress({ bucket, prefix }: Storage) {
  return prefix ? `${bucket}/${prefix}` : bucket
}

function focusTarget(event: Event) {
  return event.currentTarget instanceof HTMLElement ? event.currentTarget : undefined
}

async function openEditor(event: Event, mode: 'create' | 'edit' | 'copy', storage?: Storage) {
  const focus = focusTarget(event)
  writeError.value = undefined
  if (mode === 'edit' && storage) {
    busy.value = true
    try {
      storage = await storageAPI.detail(storage.id, lifetime.signal)
    } catch (cause) {
      if (!lifetime.signal.aborted) writeError.value = cause
      return
    } finally {
      busy.value = false
    }
  }
  editor.value = { mode, storage, focus }
}

function confirmDelete(event: Event, storage: Storage) {
  writeError.value = undefined
  deletion.value = { storage, focus: focusTarget(event) }
  confirming.value = true
}

async function remove() {
  if (!deletion.value || busy.value) return
  busy.value = true
  try {
    await storageAPI.remove(deletion.value.storage.id, lifetime.signal)
    await reload()
  } catch (cause) {
    if (!lifetime.signal.aborted) {
      writeError.value = cause
      if (cause instanceof ApiError && (cause.status === 409 || cause.status === 404)) void reload()
    }
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="page-action-layout">
    <h1 class="sr-only">{{ t('nav.storages') }}</h1>
    <PublishNav>
      <template #actions>
        <UButton
          type="button" color="primary" variant="solid" icon="i-lucide-plus"
          :label="t('storages.create')" :disabled="busy || !data"
          @click="openEditor($event, 'create')"
        />
      </template>
    </PublishNav>

    <UAlert v-if="data && !data.archive_ready" color="warning" variant="subtle" :description="t('storages.archiveMissing')" />
    <UAlert v-if="writeError instanceof ApiError && writeError.code === 'storage_in_use'" color="warning" variant="subtle" :description="t('storages.deleteConflict')" />
    <RequestError v-else :error="writeError" />
    <section class="grid min-w-0 gap-3" :aria-busy="pending">
      <div v-if="error" class="list-toolbar">
        <p class="text-error" role="alert">{{ t(error) }}</p>
        <UButton size="sm" @click="reload">{{ t('publish.refresh') }}</UButton>
      </div>
      <p v-if="pending && !data" class="list-message" role="status">{{ t('common.loading') }}</p>
      <ul v-if="storageCards.length" class="grid min-w-0 grid-cols-1 gap-4 lg:grid-cols-2">
        <li v-for="{ item, title, address, provider } in storageCards" :key="item.id" class="surface flex min-w-0 flex-col gap-3 p-4">
          <header class="flex items-center justify-between gap-3">
            <h2 class="truncate text-highlighted" :title="title">{{ title }}</h2>
            <span v-if="item.read_only" class="content-note shrink-0 rounded border border-default px-2 text-muted">{{ t('storages.readOnly') }}</span>
            <span v-else class="content-note text-muted">{{ provider }}</span>
          </header>
          <dl class="grid grid-cols-[max-content_minmax(0,1fr)] items-baseline gap-x-4 gap-y-1 text-sm">
            <dt class="text-muted">{{ t('storages.path') }}</dt>
            <dd class="truncate font-mono" :title="address">{{ address }}</dd>
            <template v-if="!item.required">
              <dt class="text-muted">{{ t('storages.endpoint') }}</dt>
              <dd class="truncate" :title="item.effective.endpoint">{{ item.effective.endpoint || t('storages.defaultEndpoint') }}</dd>
              <dt class="text-muted">{{ t('storages.region') }}</dt>
              <dd class="truncate" :title="item.effective.region">{{ item.effective.region }}</dd>
              <dt class="text-muted">{{ t('storages.accessKey') }}</dt>
              <dd class="truncate font-mono" :title="item.access_key_id">{{ item.access_key_id }}</dd>
            </template>
          </dl>
          <footer class="mt-auto flex flex-wrap items-center gap-2 border-t border-default pt-2">
            <span class="content-note text-muted">{{ t('storages.certCount') }} {{ item.cert_count }}</span>
            <div v-if="!item.read_only" class="ms-auto flex flex-wrap gap-1">
              <UButton size="sm" variant="ghost" class="app-row-action" :disabled="busy" @click="openEditor($event, 'edit', item)">{{ t('cert.edit') }}</UButton>
              <UButton size="sm" variant="ghost" class="app-row-action" :disabled="busy" @click="openEditor($event, 'copy', item)">{{ t('storages.copyShort') }}</UButton>
              <UButton size="sm" variant="ghost" class="app-row-action" data-tone="error" :disabled="busy || item.cert_count > 0" @click="confirmDelete($event, item)">{{ t('cert.removeShort') }}</UButton>
            </div>
          </footer>
        </li>
      </ul>
    </section>

    <StorageEditor
      v-if="editor && data" :providers="data.providers" :mode="editor.mode" :storage="editor.storage" :return-focus="editor.focus" :archive-ready="data.archive_ready"
      @closed="editor = undefined" @saved="reload"
    />
    <ConfirmDialog
      v-model:open="confirming" :title="t('storages.delete')" :description="t('storages.deleteEffect')"
      :scope="deletion ? [deletion.storage.name] : []" :return-focus="deletion?.focus" destructive @confirm="remove"
    />
  </div>
</template>
