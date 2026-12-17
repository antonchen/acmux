<script setup lang="ts">
import UButton from '@nuxt/ui/components/Button.vue'
import UCheckbox from '@nuxt/ui/components/Checkbox.vue'
import UFormField from '@nuxt/ui/components/FormField.vue'
import UInput from '@nuxt/ui/components/Input.vue'
import UPagination from '@nuxt/ui/components/Pagination.vue'
import USelect from '@nuxt/ui/components/Select.vue'
import USlideover from '@nuxt/ui/components/Slideover.vue'
import USwitch from '@nuxt/ui/components/Switch.vue'
import { computed, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { getCAAccount, getDNSAccount, listCAAccounts, listDNSAccounts, type CAAccountDetails, type DNSAccountDetails, type Page } from '../../api/accounts'
import { storageAPI, type StorageTarget } from '../../api/storages'
import { ApiError, NetworkError } from '../../api/client'
import { certAPI, fullInput, type Certificate, type CertificateInput, type CertificatePreview, type KeyType, type SavedCertificate } from '../../api/certs'
import ConfirmDialog from '../../components/ConfirmDialog.vue'
import PreviewChanges from './PreviewChanges.vue'
import RequestError from './RequestError.vue'
import { keys } from './presentation'
import { caDisplayName } from '../../locales/caNames'

const props = defineProps<{ certificate?: Certificate; returnFocus?: HTMLElement; localRoot: string }>()
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ saved: [certificate: SavedCertificate] }>()
const { t } = useI18n()

const original = shallowRef<Certificate>()
const name = ref('')
const domains = ref<string[]>([])
const domain = ref('')
const accounts = ref<number[]>([])
const dns = ref<number>()
const key = ref<KeyType>('EC384')
const storage = ref<number[]>([])
const enabled = ref(true)

const caPage = ref(1)
const dnsPage = ref(1)
const caData = shallowRef<Page<CAAccountDetails>>()
const dnsData = shallowRef<Page<DNSAccountDetails>>()
const caSelected = shallowRef<CAAccountDetails[]>([])
const dnsSelected = shallowRef<DNSAccountDetails>()
const storageOptions = shallowRef<StorageTarget[]>()
const caError = shallowRef<unknown>()
const dnsError = shallowRef<unknown>()
const referenceError = shallowRef<unknown>()
const optionsRevision = ref(0)
const referencesLoading = ref(false)
const caChoices = computed(() => {
  const selected = caSelected.value.filter(item => accounts.value.includes(item.id))
  const choices = new Map(selected.map(item => [item.id, item]))
  if (caData.value?.page === caPage.value) {
    for (const item of caData.value.items) choices.set(item.id, item)
  }
  return [...choices.values()]
})
const dnsChoices = computed(() => {
  const choices = new Map<number, DNSAccountDetails>()
  const selected = dnsSelected.value
  if (selected && selected.id === dns.value) choices.set(selected.id, selected)
  if (dnsData.value?.page === dnsPage.value) {
    for (const item of dnsData.value.items) choices.set(item.id, item)
  }
  return Array.from(choices.values(), item => ({ label: `${item.provider} · ${item.name}`, value: item.id }))
})
const loadingAccounts = computed(() =>
  (!caError.value && caData.value?.page !== caPage.value) || (!dnsError.value && dnsData.value?.page !== dnsPage.value))
const storageNames = computed(() => new Map([
  ...(original.value?.issuers ?? []).flatMap(issuer => issuer.publish_results.map(item => [item.storage_id, item.storage_name] as const)),
  ...(storageOptions.value ?? []).map(item => [item.id, item.name] as const),
]))

const preview = shallowRef<{ result: CertificatePreview; input: CertificateInput }>()
const failure = shallowRef<unknown>()
const needsRefresh = ref(false)
const hint = ref('')
const pending = ref<'preview' | 'save' | 'refresh'>()
let request: AbortController | undefined
const confirming = ref(false)
const saveButton = shallowRef<HTMLElement>()
const canPreview = computed(() => !pending.value && !needsRefresh.value && !referencesLoading.value && storageOptions.value !== undefined)

watch(open, value => {
  if (!value) {
    request?.abort()
    request = undefined
    pending.value = undefined
    confirming.value = false
    return
  }
  original.value = props.certificate
  const input = original.value && fullInput(original.value)
  name.value = input?.name ?? ''
  domains.value = input?.domains ?? []
  domain.value = ''
  accounts.value = input?.ca_account_ids ?? []
  dns.value = input?.dns_account_id
  key.value = input?.key_type ?? 'EC384'
  storage.value = input?.storage_ids ?? []
  enabled.value = input?.enabled ?? true
  caPage.value = 1
  dnsPage.value = 1
  caData.value = undefined
  dnsData.value = undefined
  caSelected.value = []
  dnsSelected.value = undefined
  storageOptions.value = undefined
  failure.value = undefined
  needsRefresh.value = false
  hint.value = ''
  preview.value = undefined
})

watch([open, caPage, optionsRevision], async ([visible, page], _, cleanup) => {
  if (!visible) return
  const controller = new AbortController()
  cleanup(() => controller.abort())
  caError.value = undefined
  try {
    const result = await listCAAccounts(page, undefined, controller.signal)
    controller.signal.throwIfAborted()
    caData.value = result
    const known = new Map(caSelected.value.map(item => [item.id, item]))
    for (const item of result.items) {
      if (accounts.value.includes(item.id)) known.set(item.id, item)
    }
    caSelected.value = [...known.values()]
  } catch (error) {
    if (!controller.signal.aborted) caError.value = error
  }
})

watch([open, dnsPage, optionsRevision], async ([visible, page], _, cleanup) => {
  if (!visible) return
  const controller = new AbortController()
  cleanup(() => controller.abort())
  dnsError.value = undefined
  try {
    const result = await listDNSAccounts(page, undefined, controller.signal)
    controller.signal.throwIfAborted()
    dnsData.value = result
    dnsSelected.value = result.items.find(item => item.id === dns.value) ?? dnsSelected.value
  } catch (error) {
    if (!controller.signal.aborted) dnsError.value = error
  }
})

watch([open, optionsRevision], async ([visible], _, cleanup) => {
  if (!visible) return
  const controller = new AbortController()
  cleanup(() => controller.abort())
  referenceError.value = undefined
  referencesLoading.value = true
  try {
    const { items } = await storageAPI.list(controller.signal)
    controller.signal.throwIfAborted()
    storageOptions.value = items
    const originalAccounts = original.value?.issuers.filter(issuer => accounts.value.includes(issuer.ca_account_id)) ?? []
    const ids = new Set([...caSelected.value, ...(caData.value?.items ?? [])].map(item => item.id))
    const missing = originalAccounts.filter(issuer => !ids.has(issuer.ca_account_id))
    const dnsID = dns.value
    const [ca, selectedDNS] = await Promise.all([
      Promise.all(missing.map(issuer => getCAAccount(issuer.ca_account_id, controller.signal))),
      dnsID !== undefined && !dnsChoices.value.some(item => item.value === dnsID)
        ? getDNSAccount(dnsID, controller.signal) : undefined,
    ])
    controller.signal.throwIfAborted()
    caSelected.value = [...new Map([...caSelected.value, ...ca].map(item => [item.id, item])).values()]
    if (selectedDNS && selectedDNS.id === dns.value) dnsSelected.value = selectedDNS
  } catch (error) {
    if (!controller.signal.aborted) referenceError.value = error
  } finally {
    if (!controller.signal.aborted) referencesLoading.value = false
  }
})

watch([name, domains, domain, accounts, dns, key, storage, enabled], () => {
  if (pending.value === 'preview') {
    request?.abort()
    request = undefined
    pending.value = undefined
  }
  preview.value = undefined
  hint.value = ''
}, { flush: 'sync' })

onBeforeUnmount(() => request?.abort())

function addDomain() {
  const value = domain.value.trim()
  if (!value) return
  if (!domains.value.includes(value)) domains.value = [...domains.value, value]
  domain.value = ''
}

function toggleAccount(account: CAAccountDetails, checked: boolean) {
  const aliases = new Map([
    ...(original.value?.issuers ?? []).map(issuer => [issuer.ca_account_id, issuer.ca] as const),
    ...caChoices.value.map(item => [item.id, item.directory] as const),
  ])
  const next = accounts.value.filter(id => checked ? aliases.get(id) !== account.directory : id !== account.id)
  if (checked) {
    caSelected.value = [...caSelected.value.filter(item => item.id !== account.id), account]
    next.push(account.id)
  }
  accounts.value = next
}

function selectDNS(value: number | undefined) {
  dnsSelected.value = dnsData.value?.items.find(item => item.id === value) ?? dnsSelected.value
  dns.value = value
}

function toggleStorage(id: number, checked: boolean) {
  if (checked && !storage.value.includes(id)) storage.value = [...storage.value, id]
  if (!checked) storage.value = storage.value.filter(selected => selected !== id)
}

async function previewChanges() {
  const options = storageOptions.value
  if (!canPreview.value || !options) return
  if (domain.value.trim()) {
    hint.value = 'pendingDomain'
    return
  }
  if (!domains.value.length || !accounts.value.length || dns.value === undefined) {
    hint.value = 'required'
    return
  }
  const input: CertificateInput = {
    name: name.value.trim() || undefined, domains: [...domains.value], ca_account_ids: [...accounts.value],
    dns_account_id: dns.value, key_type: key.value,
    storage_ids: storage.value.filter(id => options.some(item => !item.required && item.id === id)),
    enabled: enabled.value,
  }
  const controller = new AbortController()
  request = controller
  pending.value = 'preview'
  failure.value = undefined
  preview.value = undefined
  try {
    const result = await certAPI.preview(input, original.value?.id, controller.signal)
    controller.signal.throwIfAborted()
    preview.value = { result, input }
  } catch (error) {
    if (!controller.signal.aborted) failure.value = error
  } finally {
    if (request === controller) pending.value = undefined
  }
}

const affected = computed(() => preview.value?.result.changes.flatMap(change => {
  if (!change.remove_local_name) return []
  const path = `${props.localRoot}/${change.ca}/${change.remove_local_name}/`
  return [change.write_local_name ? `${caDisplayName(change.ca)} · ${path} → ${props.localRoot}/${change.ca}/${change.write_local_name}/` : `${caDisplayName(change.ca)} · ${path}`]
}) ?? [])
const willIssue = computed(() => preview.value?.result.changes.some(change => change.issue === 'queue'))
const title = computed(() => t(original.value ? 'editor.edit' : 'editor.add'))

function save(event: MouseEvent) {
  if (!preview.value || pending.value) return
  if (affected.value.length) {
    saveButton.value = event.currentTarget as HTMLElement
    confirming.value = true
  } else {
    void finish()
  }
}

async function finish() {
  if (!preview.value || pending.value) return
  const controller = new AbortController()
  request = controller
  pending.value = 'save'
  failure.value = undefined
  try {
    const saved = await certAPI.save(preview.value.input, original.value?.id, controller.signal)
    controller.signal.throwIfAborted()
    emit('saved', saved)
    open.value = false
  } catch (error) {
    if (!controller.signal.aborted) {
      failure.value = error
      preview.value = undefined
      needsRefresh.value = error instanceof NetworkError || (error instanceof ApiError && error.status === 409)
    }
  } finally {
    if (request === controller) pending.value = undefined
  }
}

async function refresh() {
  if (pending.value && pending.value !== 'preview') return
  request?.abort()
  const controller = new AbortController()
  request = controller
  pending.value = 'refresh'
  failure.value = undefined
  preview.value = undefined
  try {
    if (original.value) {
      const latest = await certAPI.detail(original.value.name, controller.signal)
      controller.signal.throwIfAborted()
      original.value = latest
    }
    optionsRevision.value++
    needsRefresh.value = false
  } catch (error) {
    if (!controller.signal.aborted) failure.value = error
  } finally {
    if (request === controller) pending.value = undefined
  }
}
</script>

<template>
  <USlideover
    v-model:open="open"
    :title="title"
    :dismissible="pending !== 'save'"
    :close="pending !== 'save'"
    :ui="{ content: 'app-overlay app-drawer sm:max-w-2xl', footer: 'px-4 py-4 sm:px-6' }"
    :content="{ onCloseAutoFocus: () => returnFocus?.focus() }"
  >
    <template #body>
      <form class="certificate-editor grid gap-5" @submit.prevent="previewChanges">
        <fieldset :disabled="pending === 'save'" class="grid min-w-0 gap-5">
          <UFormField :label="t('editor.name')" :hint="t('editor.nameHint')">
            <UInput v-model="name" class="w-full" />
          </UFormField>

          <UFormField :label="t('editor.domains')" required>
            <div v-if="domains.length" class="mb-2 flex flex-wrap gap-2">
              <UButton
                v-for="value in domains" :key="value" :label="value" :aria-label="t('editor.removeDomain', { domain: value })"
                type="button" trailing-icon="i-lucide-x" color="neutral" variant="soft" @click="domains = domains.filter(item => item !== value)"
              />
            </div>
            <div class="flex gap-2">
              <UInput v-model="domain" :placeholder="t('editor.domainPlaceholder')" class="min-w-0 flex-1" @keydown.enter.prevent="addDomain" />
              <UButton type="button" class="certificate-domain-add" icon="i-lucide-plus" color="neutral" variant="outline" :aria-label="t('editor.addDomain')" @click="addDomain" />
            </div>
          </UFormField>

          <div class="grid gap-5 sm:grid-cols-2">
            <UFormField :label="t('editor.dns')" required>
              <USelect :model-value="dns" :items="dnsChoices" class="w-full" @update:model-value="selectDNS" />
              <UPagination v-if="dnsData && dnsData.total > dnsData.page_size" v-model:page="dnsPage" class="mt-2" :total="dnsData.total" :items-per-page="dnsData.page_size" :sibling-count="0" />
            </UFormField>
            <UFormField :label="t('editor.key')">
              <USelect v-model="key" :items="keys" class="w-full" />
            </UFormField>
          </div>

          <div class="grid min-w-0 gap-5">
            <fieldset class="grid min-w-0 gap-2">
              <legend class="mb-2 font-medium text-highlighted">{{ t('editor.accounts') }}</legend>
              <UCheckbox
                v-for="account in caChoices" :key="account.id"
                class="certificate-option"
                :label="`${caDisplayName(account.directory)} · ${account.name}`" :model-value="accounts.includes(account.id)"
                @update:model-value="toggleAccount(account, $event === true)"
              />
              <p v-if="caData?.total === 0 && !caChoices.length" class="certificate-option text-muted">{{ t('editor.noCAAccounts') }}</p>
              <UPagination v-if="caData && caData.total > caData.page_size" v-model:page="caPage" :total="caData.total" :items-per-page="caData.page_size" :sibling-count="0" />
            </fieldset>

            <fieldset class="grid min-w-0 gap-2">
              <legend class="mb-2 font-medium text-highlighted">{{ t('editor.storage') }}</legend>
              <template v-for="target in storageOptions" :key="target.id">
                <UCheckbox
                  v-if="target.required"
                  class="certificate-option"
                  :model-value="target.required" :disabled="target.read_only"
                  :label="t('editor.local')" :description="target.path"
                  :ui="{ label: 'inline', description: 'ms-2 inline' }"
                />
                <UCheckbox
                  v-else
                  class="certificate-option"
                  :model-value="storage.includes(target.id)" :label="target.name"
                  @update:model-value="toggleStorage(target.id, $event === true)"
                />
              </template>
            </fieldset>

            <USwitch v-model="enabled" :label="t('editor.schedule')" />
          </div>
        </fieldset>

        <p v-if="referencesLoading || loadingAccounts" class="text-muted" role="status">{{ t('common.loading') }}</p>
        <RequestError :error="caError || dnsError || referenceError" refresh @refresh="optionsRevision++" />

        <section class="grid gap-3 rounded-lg border border-default p-4">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <h2>{{ t('editor.preview') }}</h2>
            <UButton type="submit" :loading="pending === 'preview'" :disabled="!canPreview" icon="i-lucide-list-checks" color="neutral" variant="outline">{{ t('editor.previewAction') }}</UButton>
          </div>
          <RequestError v-if="failure" :error="failure" refresh @refresh="refresh" />
          <p v-else-if="hint" role="alert" class="text-error">{{ t(`editor.${hint}`) }}</p>
          <PreviewChanges v-else-if="preview" :preview="preview.result" :storage-names="storageNames" :local-root="localRoot" />
          <p v-else class="text-muted">{{ t('editor.previewPrompt') }}</p>
        </section>
      </form>
    </template>
    <template #footer>
      <div class="certificate-editor-footer flex w-full justify-end">
        <UButton type="button" color="neutral" variant="outline" :disabled="pending === 'save'" @click="open = false">{{ t('common.cancel') }}</UButton>
        <UButton type="button" color="primary" variant="solid" :disabled="!preview || !!pending" :loading="pending === 'save'" @click="save">{{ t(willIssue ? 'editor.saveIssue' : 'editor.save') }}</UButton>
      </div>
    </template>
  </USlideover>
  <ConfirmDialog
    v-model:open="confirming"
    :title="t('common.confirm')"
    :description="t('editor.removeWarning')"
    :scope="affected"
    :return-focus="saveButton"
    destructive
    @confirm="finish"
  />
</template>
