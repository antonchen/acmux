<script setup lang="ts">
import UAlert from '@nuxt/ui/components/Alert.vue'
import UButton from '@nuxt/ui/components/Button.vue'
import USelect from '@nuxt/ui/components/Select.vue'
import UFormField from '@nuxt/ui/components/FormField.vue'
import UInput from '@nuxt/ui/components/Input.vue'
import USlideover from '@nuxt/ui/components/Slideover.vue'
import { computed, onScopeDispose, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ApiError, NetworkError } from '../../api/client'
import { storageAPI, type Provider, type Storage, type StorageInput } from '../../api/storages'

const props = defineProps<{ mode: 'create' | 'edit' | 'copy'; providers: Provider[]; storage?: Storage; returnFocus?: HTMLElement; archiveReady: boolean }>()
const emit = defineEmits<{ saved: []; closed: [] }>()
const { t } = useI18n()
const existing = props.mode === 'edit' ? props.storage : undefined
const source = props.storage
const initialType = source?.type ?? 's3'
const draft = reactive({
  type: initialType,
  name: props.mode === 'create' ? initialType : existing?.name ?? '',
  endpoint: source?.endpoint ?? '',
  region: source?.region ?? '',
  bucket: source?.bucket ?? '',
  prefix: source?.prefix ?? '',
  force_path_style: source?.force_path_style ?? null,
  access_key_id: existing?.access_key_id ?? '',
  secret_access_key: '',
})
const open = ref(true)
const pending = ref<'save' | 'test'>()
const saveError = ref('')
const testError = ref('')
const testKey = ref<string>()
const addressLocked = (existing?.cert_count ?? 0) > 0
const provider = computed(() => props.providers.find(item => item.type === draft.type)!)
const providerItems = computed(() => props.providers.map(item => ({ label: item.name, value: item.type })))
const needsSecret = computed(() => !existing || draft.type !== existing.type ||
  draft.access_key_id !== existing.access_key_id || draft.endpoint !== existing.endpoint ||
  (!draft.endpoint && draft.region.trim() !== existing.region))

function selectProvider(type: string) {
  if (draft.type === type) return
  if (props.mode === 'create' && (!draft.name.trim() || draft.name === draft.type)) {
    draft.name = type
  }
  Object.assign(draft, { type, region: '', endpoint: '', force_path_style: null, access_key_id: '', secret_access_key: '' })
}

const style = computed({
  get() {
    if (draft.force_path_style === null) return 'auto'
    return draft.force_path_style ? 'path' : 'virtual'
  },
  set(value: string) { draft.force_path_style = value === 'auto' ? null : value === 'path' },
})
const styles = computed(() => [
  { value: 'auto', label: t('storages.automatic', { style: t(provider.value.path_style_default ? 'storages.pathStyle' : 'storages.virtual') }) },
  { value: 'path', label: t('storages.pathStyle') },
  { value: 'virtual', label: t('storages.virtual') },
])
const connection = computed(() => ({
  type: draft.type,
  endpoint: draft.endpoint,
  region: draft.region,
  bucket: draft.bucket,
  prefix: draft.prefix,
  force_path_style: draft.force_path_style,
  access_key_id: draft.access_key_id,
  ...(draft.secret_access_key ? { secret_access_key: draft.secret_access_key } : {}),
}))
const validConnection = computed(() => (provider.value.region_mode !== 'required' || !!draft.region.trim()) &&
  (!provider.value.endpoint_required || !!draft.endpoint.trim()) && !!draft.bucket.trim() && !!draft.access_key_id.trim() &&
  (!needsSecret.value || !!draft.secret_access_key.trim()))
const addressFields = [
  { name: 'bucket', required: true },
  { name: 'prefix', required: false },
] as const
const canSave = computed(() => validConnection.value && !!draft.name.trim() && !pending.value && (!!existing || props.archiveReady))

const lifetime = new AbortController()
onScopeDispose(() => lifetime.abort())

watch(connection, () => {
  testError.value = ''
  testKey.value = undefined
})
watch([connection, () => draft.name], () => {
  saveError.value = ''
})

function errorKey(error: unknown, test: boolean) {
  if (error instanceof NetworkError) return 'errors.network'
  if (error instanceof ApiError) {
    if (error.status === 403) return 'errors.forbidden'
    if (error.status === 404) return 'storages.notFound'
    if (error.status === 429) return 'errors.rateLimited'
    if (error.status === 400) return 'storages.invalid'
    if (error.code === 'archive_not_ready') return 'storages.archiveMissing'
    if (error.code === 'storage_in_use') return 'storages.addressLocked'
    if (error.code === 'storage_write_timeout') return 'storages.testTimeout'
    if (error.status === 409) return 'storages.duplicate'
  }
  return test ? 'storages.testFailed' : 'errors.request'
}

async function save() {
  if (!canSave.value) return
  const input: StorageInput = { name: draft.name.trim(), ...connection.value }
  pending.value = 'save'
  saveError.value = ''
  try {
    await storageAPI.save(input, existing?.id, lifetime.signal)
    emit('saved')
    open.value = false
  } catch (error) {
    if (!lifetime.signal.aborted) saveError.value = errorKey(error, false)
  } finally {
    pending.value = undefined
  }
}

async function test() {
  if (!validConnection.value || pending.value) return
  const input = connection.value
  pending.value = 'test'
  testError.value = ''
  testKey.value = undefined
  try {
    const result = await storageAPI.test(input, existing?.id, lifetime.signal)
    testKey.value = result.object_key
  } catch (error) {
    if (!lifetime.signal.aborted) testError.value = errorKey(error, true)
  } finally {
    pending.value = undefined
  }
}

watch(open, visible => {
  if (!visible) {
    lifetime.abort()
    draft.secret_access_key = ''
  }
})
</script>

<template>
  <USlideover
    v-model:open="open" :title="t(`storages.${mode}`)" :dismissible="!pending" :close="!pending"
    :ui="{ content: 'app-overlay app-drawer' }"
    :content="{ onCloseAutoFocus: () => returnFocus?.focus() }"
    @after:leave="emit('closed')"
  >
    <template #body>
      <p v-if="addressLocked" class="mb-4 text-sm text-muted">{{ t('storages.addressLocked') }}</p>
      <form class="form-stack" @submit.prevent="save">
        <UFormField :label="t('storages.name')" required>
          <UInput v-model="draft.name" class="w-full" :disabled="!!pending" required />
        </UFormField>
        <UFormField :label="t('storages.provider')" required>
          <USelect :model-value="draft.type" :items="providerItems" class="w-full"
            :disabled="addressLocked || !!pending" @update:model-value="selectProvider" />
        </UFormField>
        <div class="grid gap-3 sm:grid-cols-2">
          <UFormField v-if="provider.region_mode !== 'fixed'" :label="t('storages.region')" :required="provider.region_mode === 'required'">
            <UInput v-model="draft.region" :placeholder="provider.region_hint" :required="provider.region_mode === 'required'" :disabled="addressLocked || !!pending" class="w-full" />
          </UFormField>
          <UFormField :label="t('storages.endpoint')" :required="provider.endpoint_required">
            <UInput v-model="draft.endpoint" placeholder="https://..." :required="provider.endpoint_required" :disabled="addressLocked || !!pending" class="w-full" />
          </UFormField>
          <UFormField v-for="field in addressFields" :key="field.name" :label="t(`storages.${field.name}`)" :required="field.required">
            <UInput v-model="draft[field.name]" class="w-full" :disabled="addressLocked || !!pending"
              :required="field.required" />
          </UFormField>
        </div>
        <UFormField :label="t('storages.accessKey')" required>
          <UInput v-model="draft.access_key_id" class="w-full" autocomplete="off" :disabled="!!pending" required />
        </UFormField>
        <UFormField :label="t('storages.secretKey')" :description="existing && needsSecret ? t('storages.secretReplace') : undefined" :required="needsSecret">
          <UInput v-model="draft.secret_access_key" class="w-full" type="password" autocomplete="new-password"
            :placeholder="needsSecret ? undefined : t('storages.secretKeep')" :disabled="!!pending" :required="needsSecret" />
        </UFormField>
        <UFormField v-if="!provider.path_style_locked" :label="t('storages.addressing')">
          <USelect v-model="style" :items="styles" class="w-full" :disabled="addressLocked || !!pending" />
        </UFormField>
        <p class="text-sm text-muted">{{ t('storages.testEffect') }}</p>
        <UAlert v-if="testKey" color="success" variant="subtle" :description="t('storages.testSuccess', { key: testKey })" />
        <UAlert v-if="testError" color="error" variant="subtle" :description="t(testError)" />
        <UAlert v-if="saveError" color="error" variant="subtle" :description="t(saveError)" />
        <div class="flex flex-wrap gap-2">
          <UButton type="button" :loading="pending === 'test'" :disabled="!!pending || !validConnection" @click="test">{{ t('storages.test') }}</UButton>
          <UButton type="submit" color="primary" variant="solid" :loading="pending === 'save'" :disabled="!canSave">{{ t('common.save') }}</UButton>
          <UButton type="button" variant="ghost" :disabled="!!pending" @click="open = false">{{ t('common.cancel') }}</UButton>
        </div>
      </form>
    </template>
  </USlideover>
</template>
