<script setup lang="ts">
import UAlert from '@nuxt/ui/components/Alert.vue'
import UButton from '@nuxt/ui/components/Button.vue'
import UInput from '@nuxt/ui/components/Input.vue'
import { computed, onBeforeUnmount, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { ApiError, NetworkError } from '../api/client'
import PreferencesMenu from '../components/PreferencesMenu.vue'
import { session } from '../composables/session'

const { t, d } = useI18n()
const token = ref('')
const showToken = ref(false)
const busy = ref(false)
const failure = ref<unknown>()
const cause = computed(() => failure.value ?? session.restoreError.value)
const error = computed(() => {
  const value = cause.value
  if (value instanceof NetworkError) return t('errors.network')
  if (value instanceof ApiError) {
    if (value.status === 401) return t('errors.unauthorized')
    if (value.status === 403) return t('errors.forbidden')
    if (value.status === 409) return t('errors.conflict')
    if (value.status === 429) {
      return value.retryAt ? t('errors.retryAt', { time: d(value.retryAt, 'dateTime') }) : t('errors.rateLimited')
    }
  }
  if (value) return t('errors.request')
  return session.expired.value ? t('errors.expired') : ''
})
const code = computed(() => cause.value instanceof ApiError ? cause.value.code : undefined)

async function submit() {
  if (busy.value || !token.value.trim()) return
  busy.value = true
  failure.value = undefined
  const candidate = token.value.trim()
  try {
    await session.login(candidate)
  } catch (error) {
    failure.value = error
  } finally {
    busy.value = false
  }
}

onBeforeUnmount(() => { token.value = '' })
</script>

<template>
  <main class="login-page">
    <div class="login-prefs"><PreferencesMenu /></div>
    <section class="login-card surface" aria-labelledby="login-title">
      <div class="login-brand">
        <div class="brand-mark login-brand-mark" aria-hidden="true"></div>
        <h1 id="login-title">ACMUX</h1>
      </div>
      <form class="form-stack" @submit.prevent="submit">
        <UInput
          v-model="token"
          class="w-full"
          size="lg"
          :type="showToken ? 'text' : 'password'"
          :aria-label="t('login.token')"
          :placeholder="t('login.tokenPlaceholder')"
          :ui="{ trailing: 'pe-1' }"
          autocomplete="off"
          :disabled="busy"
          autofocus
          required
        >
          <template #trailing>
            <UButton
              type="button" color="neutral" variant="link" size="sm"
              :icon="showToken ? 'i-lucide-eye-off' : 'i-lucide-eye'"
              :aria-label="t(showToken ? 'login.hideToken' : 'login.showToken')"
              @click="showToken = !showToken"
            />
          </template>
        </UInput>
        <UAlert v-if="error" class="app-tone-error" color="error" variant="subtle" icon="i-lucide-circle-alert" :title="error" role="alert">
          <template v-if="code" #description><code>{{ code }}</code></template>
          <template v-if="session.restoreError.value && !failure" #actions>
            <UButton type="button" variant="outline" color="neutral" @click="session.restore">{{ t('login.retry') }}</UButton>
          </template>
        </UAlert>
        <UButton type="submit" color="primary" variant="solid" block :loading="busy" :disabled="!token.trim()">
          {{ t('login.submit') }}
        </UButton>
      </form>
    </section>
  </main>
</template>
