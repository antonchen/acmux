<script setup lang="ts">
import UButton from '@nuxt/ui/components/Button.vue'
import UFormField from '@nuxt/ui/components/FormField.vue'
import UInput from '@nuxt/ui/components/Input.vue'
import USelect from '@nuxt/ui/components/Select.vue'
import USwitch from '@nuxt/ui/components/Switch.vue'
import { computed, onMounted, ref, shallowRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { createCAAccount, deleteCAAccount, listCAAccounts, listDirectories, updateCAAccount, type CAAccount } from '../api/accounts'
import AccountEditor from './accounts/AccountEditor.vue'
import AccountList from './accounts/AccountList.vue'
import { useQuery } from './accounts/useQuery'
import { caDisplayName } from '../locales/caNames'

const { t } = useI18n()
const { data: directories, error, pending, reload } = useQuery(listDirectories)
onMounted(reload)

const open = ref(false)
const revision = ref(0)
const original = shallowRef<CAAccount>()
const returnFocus = shallowRef<HTMLElement>()
const name = ref('')
const email = ref('')
const directory = ref('')
const wantsBinding = ref(false)
const kid = ref('')
const hmacKey = ref('')
const selected = computed(() => directories.value?.find(item => item.name === directory.value))
const directoryItems = computed(() => directories.value?.map(({ name }) => ({ value: name, label: caDisplayName(name) })) ?? [])
const needsBinding = computed(() => selected.value?.eab_mode === 'required' || wantsBinding.value)
const ready = computed(() => Boolean(name.value.trim() && email.value.trim() &&
  (original.value || selected.value && (!needsBinding.value || kid.value.trim() && hmacKey.value.trim()))))

function clearBinding() {
  wantsBinding.value = false
  kid.value = ''
  hmacKey.value = ''
}

watch(directory, (value, previous) => {
  clearBinding()
  if (value && !original.value && (!name.value.trim() || name.value === previous)) {
    name.value = value
  }
}, { flush: 'sync' })
watch(open, value => { if (!value) clearBinding() }, { flush: 'sync' })
watch(wantsBinding, value => {
  if (value) return
  kid.value = ''
  hmacKey.value = ''
}, { flush: 'sync' })

function edit(focus: HTMLElement, account?: CAAccount) {
  original.value = account
  returnFocus.value = focus
  name.value = account?.name ?? ''
  email.value = account?.email ?? ''
  directory.value = account?.directory ?? ''
  clearBinding()
  open.value = true
}

function save(signal: AbortSignal) {
  const contact = { name: name.value, email: email.value.trim() }
  if (original.value) return updateCAAccount(original.value.id, contact, signal)
  const eab = needsBinding.value ? { kid: kid.value.trim(), hmac_key: hmacKey.value.trim() } : undefined
  return createCAAccount({ ...contact, directory: directory.value, eab }, signal)
}
</script>

<template>
  <AccountList stack-details
    :title="t('nav.ca')" :add-label="t('accounts.ca.add')" :detail-label="t('accounts.ca.identity')" :revision="revision"
    :load="listCAAccounts" :remove="deleteCAAccount" @add="edit" @edit="(account, focus) => edit(focus, account)"
  >
    <template #detail="{ account }">
      <div>{{ caDisplayName(account.directory) }}</div>
      <div class="table-note text-muted">{{ account.email.slice(0, account.email.lastIndexOf('@') + 1) }}<wbr>{{ account.email.slice(account.email.lastIndexOf('@') + 1) }}</div>
    </template>
  </AccountList>

  <AccountEditor
    v-model:open="open" :title="t(original ? 'accounts.ca.edit' : 'accounts.ca.add')"
    :save-label="t(original ? 'accounts.save' : 'accounts.ca.register')" :return-focus="returnFocus"
    :ready="ready" :save="save" @saved="revision++"
  >
    <UFormField :label="t('accounts.name')" required>
      <UInput v-model="name" required class="w-full" />
    </UFormField>
    <UFormField :label="t('accounts.ca.email')" required>
      <UInput v-model="email" type="email" autocomplete="email" required class="w-full" />
    </UFormField>
    <UFormField v-if="original" :label="t('accounts.ca.directory')">
      <p>{{ caDisplayName(original.directory) }}</p>
    </UFormField>
    <template v-else>
      <UFormField :label="t('accounts.ca.directory')" required>
        <USelect
          v-model="directory" :items="directoryItems" :placeholder="t('accounts.select')"
          :loading="pending" :disabled="!!error || !directoryItems.length" class="w-full"
        />
      </UFormField>
      <div v-if="error" class="flex flex-wrap items-center gap-2">
        <p role="alert" class="text-error">{{ t(error) }}</p>
        <UButton type="button" color="neutral" variant="outline" :label="t('accounts.retry')" @click="reload" />
      </div>
      <p v-else-if="directories && !directories.length" class="text-muted">{{ t('accounts.ca.noDirectories') }}</p>
      <template v-if="selected">
        <p v-if="selected.eab_mode !== 'optional'" class="text-sm text-muted">
          {{ t(`accounts.ca.eab.${selected.eab_mode}`) }}
        </p>
        <USwitch v-if="selected.eab_mode !== 'required'" v-model="wantsBinding" :label="t('accounts.ca.useBinding')" />
        <template v-if="needsBinding">
          <UFormField :label="t('accounts.ca.kid')" required>
            <UInput v-model="kid" autocomplete="off" required class="w-full" />
          </UFormField>
          <UFormField :label="t('accounts.ca.hmacKey')" required>
            <UInput v-model="hmacKey" type="password" autocomplete="new-password" required class="w-full" />
          </UFormField>
        </template>
      </template>
    </template>
  </AccountEditor>
</template>
