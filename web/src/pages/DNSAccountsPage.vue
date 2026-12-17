<script setup lang="ts">
import UButton from '@nuxt/ui/components/Button.vue'
import UFormField from '@nuxt/ui/components/FormField.vue'
import UInput from '@nuxt/ui/components/Input.vue'
import USelect from '@nuxt/ui/components/Select.vue'
import { computed, onMounted, onScopeDispose, ref, shallowRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { createDNSAccount, deleteDNSAccount, getDNSAccount, listDNSAccounts, listDNSProviders, updateDNSAccount, type DNSAccount, type DNSAccountEditDetails } from '../api/accounts'
import AccountEditor from './accounts/AccountEditor.vue'
import AccountList from './accounts/AccountList.vue'
import { requestError, useQuery } from './accounts/useQuery'

const { t, te } = useI18n()
const { data: providers, error, pending, reload } = useQuery(listDNSProviders)
onMounted(reload)

const open = ref(false)
const revision = ref(0)
const original = shallowRef<DNSAccount>()
const returnFocus = shallowRef<HTMLElement>()
const name = ref('')
const provider = ref('')
const detail = shallowRef<DNSAccountEditDetails>()
const detailError = ref('')
let detailRequest: AbortController | undefined
const credentials = ref<Record<string, string>>({})
const selected = computed(() => providers.value?.find(item => item.name === provider.value))
const sameProvider = computed(() => detail.value?.provider === provider.value)
const replacingCredentials = computed(() => !sameProvider.value || selected.value?.fields.some(({ key, secret }) =>
  secret ? !!credentials.value[key]?.trim() : credentials.value[key] !== detail.value?.credentials[key]))
const ready = computed(() => Boolean(name.value.trim() && provider.value &&
  (!original.value || detail.value) &&
  selected.value && (!replacingCredentials.value || selected.value.fields.every(field => credentials.value[field.key]?.trim()))))

function providerLabel(value: string) {
  const key = `accounts.dns.providers.${value}`
  return te(key) ? t(key) : value
}

function credentialLabel(field: string) {
  const key = `accounts.dns.fields.${field}`
  return te(key) ? t(key) : field
}

const providerItems = computed(() => {
  const names = new Set(providers.value?.map(item => item.name))
  if (original.value) names.add(original.value.provider)
  return Array.from(names, value => ({ value, label: providerLabel(value) }))
})

watch(provider, (value, previous) => {
  credentials.value = sameProvider.value ? { ...detail.value?.credentials } : {}
  if (value && !original.value && (!name.value.trim() || name.value === previous)) {
    name.value = value
  }
}, { flush: 'sync' })

function clearDetail() {
  detailRequest?.abort()
  detail.value = undefined
  detailError.value = ''
  credentials.value = {}
}
onScopeDispose(clearDetail)
watch(open, value => { if (!value) clearDetail() }, { flush: 'sync' })

async function loadDetail(id: number) {
  detailRequest?.abort()
  const request = new AbortController()
  detailRequest = request
  detailError.value = ''
  try {
    const account = await getDNSAccount(id, request.signal)
    if (request.signal.aborted) return
    detail.value = account
    name.value = account.name
    provider.value = account.provider
    credentials.value = { ...account.credentials }
  } catch (cause) {
    if (!request.signal.aborted) detailError.value = requestError(cause)
  } finally {
    if (detailRequest === request) detailRequest = undefined
  }
}

function edit(focus: HTMLElement, account?: DNSAccount) {
  clearDetail()
  original.value = account
  returnFocus.value = focus
  name.value = account?.name ?? ''
  provider.value = account?.provider ?? ''
  open.value = true
  if (account) void loadDetail(account.id)
}

function save(signal: AbortSignal) {
  const account = { name: name.value, provider: provider.value }
  if (original.value && !replacingCredentials.value) {
    return updateDNSAccount(original.value.id, account, signal)
  }
  const fields = selected.value?.fields ?? []
  const replacement = Object.fromEntries(fields.map(field => [field.key, credentials.value[field.key]]))
  if (original.value) {
    return updateDNSAccount(original.value.id, { ...account, credentials: replacement }, signal)
  }
  return createDNSAccount({ ...account, credentials: replacement }, signal)
}
</script>

<template>
  <AccountList
    :title="t('nav.dns')" :detail-label="t('accounts.dns.provider')" :revision="revision"
    :load="listDNSAccounts" :remove="deleteDNSAccount" @add="edit" @edit="(account, focus) => edit(focus, account)"
  >
    <template #detail="{ account }">{{ providerLabel(account.provider) }}</template>
  </AccountList>

  <AccountEditor
    v-model:open="open" :title="t(original ? 'accounts.dns.edit' : 'accounts.dns.add')"
    :save-label="t('accounts.save')" :return-focus="returnFocus" :ready="ready" :save="save" @saved="revision++"
  >
    <UFormField :label="t('accounts.name')" required>
      <UInput v-model="name" :placeholder="t('accounts.dns.namePlaceholder')" :disabled="!!original && !detail" required class="w-full" />
    </UFormField>
    <UFormField :label="t('accounts.dns.provider')" required>
      <USelect
        v-model="provider" :items="providerItems" :placeholder="t('accounts.select')" :loading="pending"
        :disabled="!providerItems.length || (!!original && !detail)" class="w-full"
      />
    </UFormField>
    <div v-if="error" class="flex flex-wrap items-center gap-2">
      <p role="alert" class="text-error">{{ t(error) }}</p>
      <UButton type="button" color="neutral" variant="outline" :label="t('accounts.retry')" @click="reload" />
    </div>
    <p v-else-if="providers && !providers.length" class="text-muted">{{ t('accounts.dns.noProviders') }}</p>
    <div v-if="detailError && original" class="flex flex-wrap items-center gap-2">
      <p role="alert" class="text-error">{{ t(detailError) }}</p>
      <UButton type="button" color="neutral" variant="outline" :label="t('accounts.retry')" @click="loadDetail(original.id)" />
    </div>
    <p v-else-if="original && !detail" role="status" class="text-muted">{{ t('accounts.loading') }}</p>
    <template v-else-if="selected">
      <UFormField v-for="field in selected.fields" :key="field.key" :label="credentialLabel(field.key)" :required="!field.secret || replacingCredentials">
        <UInput
          v-model="credentials[field.key]" :type="field.secret ? 'password' : 'text'"
          :placeholder="field.secret && !replacingCredentials ? t('accounts.dns.keepSecret') : t('accounts.dns.fieldPlaceholder', { field: credentialLabel(field.key) })"
          :autocomplete="field.secret ? 'new-password' : 'off'" :required="!field.secret || replacingCredentials" class="w-full"
        />
      </UFormField>
    </template>
  </AccountEditor>
</template>
