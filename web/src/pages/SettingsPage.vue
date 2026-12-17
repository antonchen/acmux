<script setup lang="ts">
import UFormField from '@nuxt/ui/components/FormField.vue'
import USelect from '@nuxt/ui/components/Select.vue'
import { computed, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { getSystemInfo, listDirectories } from '../api/accounts'
import { storageAPI } from '../api/storages'
import { theme, timeZone } from '../composables/preferences'
import { useAutoRefresh } from '../composables/useAutoRefresh'
import { useQuery } from './accounts/useQuery'
import { caDisplayName } from '../locales/caNames'

const { locale, t, n } = useI18n()
const languages = [{ value: 'zh-CN', label: '简体中文' }, { value: 'en', label: 'English' }]
const themes = computed(() => (['system', 'light', 'dark'] as const)
  .map(value => ({ value, label: t(`theme.${value}`) })))
const timeZones = computed(() => [
  { value: 'local' as const, label: t('accounts.settings.localTime') },
  { value: 'UTC' as const, label: 'UTC' },
])
const { data, error, pending, reload, refreshInBackground } = useQuery(async signal => {
  const [system, directories, storages] = await Promise.all([
    getSystemInfo(signal), listDirectories(signal), storageAPI.list(signal),
  ])
  const local = storages.items.find(item => item.required)
  return { system, directories, storages, local }
})
onMounted(reload)
useAutoRefresh(refreshInBackground)

function durationUnit(value: number, unit: 'day' | 'hour' | 'minute' | 'second') {
  return new Intl.NumberFormat(locale.value, {
    style: 'unit', unit, unitDisplay: locale.value === 'zh-CN' ? 'short' : 'long', maximumFractionDigits: 9,
  })
    .formatToParts(value)
    .filter(part => part.type !== 'literal')
    .map(part => part.type === 'unit' ? ` ${part.value}` : part.value)
    .join('')
}

function duration(seconds: number): { value: string; secondsCaption?: string } {
  const days = Math.floor(seconds / 86400)
  const hours = Math.floor(seconds % 86400 / 3600)
  const minutes = Math.floor(seconds % 3600 / 60)
  const remainingSeconds = seconds % 60
  const parts: string[] = []
  if (days) parts.push(durationUnit(days, 'day'))
  if (hours) parts.push(durationUnit(hours, 'hour'))
  if (minutes) parts.push(durationUnit(minutes, 'minute'))
  if (seconds >= 3600 && remainingSeconds > 0) {
    return { value: parts.join(' '), secondsCaption: durationUnit(remainingSeconds, 'second') }
  }
  if (remainingSeconds || !parts.length) {
    parts.push(durationUnit(remainingSeconds, 'second'))
  }
  return { value: parts.join(' ') }
}

const details = computed(() => {
  const system = data.value?.system
  if (!system) return []
  return [
    { label: 'version', value: system.version === 'dev' ? t('accounts.settings.dev') : system.version },
    { label: 'uptime', ...duration(system.uptime_seconds) },
    { label: 'dailyInterval', ...duration(system.scheduler.daily_interval_seconds) },
    { label: 'retryJitter', ...duration(system.scheduler.retry_jitter_seconds) },
    { label: 'maxAttempts', value: n(system.scheduler.max_attempts) },
    { label: 'perCAConcurrency', value: n(system.scheduler.per_ca_concurrency) },
    { label: 'beforeDays', value: durationUnit(system.renewal.before_days, 'day') },
    { label: 'forceDays', value: durationUnit(system.renewal.force_days, 'day') },
  ]
})
</script>

<template>
  <div class="settings-page">
    <h1 class="sr-only">{{ t('nav.settings') }}</h1>

    <section class="surface panel-section" :aria-busy="pending">
      <h2>{{ t('accounts.settings.server') }}</h2>
      <p v-if="error" class="text-error" role="alert">{{ t(error) }}</p>
      <p v-if="pending && !data" class="text-muted" role="status">{{ t('accounts.loading') }}</p>
      <template v-if="data">
        <dl class="grid gap-3 sm:grid-cols-2 xl:grid-cols-4">
          <div v-for="item in details" :key="item.label" class="settings-parameter">
            <dt class="settings-caption">{{ t(`accounts.settings.${item.label}`) }}</dt>
            <dd class="wrap-anywhere font-medium text-highlighted">
              {{ item.value }}<span v-if="item.secondsCaption" class="settings-caption font-normal">{{ ' ' + item.secondsCaption }}</span>
            </dd>
          </div>
          <div class="settings-parameter">
            <dt class="settings-caption">{{ t('accounts.settings.localStorage') }}</dt>
            <dd class="wrap-anywhere font-mono text-highlighted">{{ data.local?.path }}</dd>
          </div>
          <div class="settings-parameter">
            <dt class="settings-caption">{{ t('storages.archive') }}</dt>
            <dd class="font-medium text-highlighted">
              {{ t(data.storages.archive_ready ? 'storages.archiveReady' : 'storages.archiveUnready') }} · {{ data.storages.encryption }}
            </dd>
          </div>
        </dl>
        <div class="grid gap-3 border-t border-default pt-4">
          <h3>{{ t('accounts.settings.directories') }}</h3>
          <ul v-if="data.directories.length" class="grid gap-3 sm:grid-cols-2 xl:grid-cols-3">
            <li v-for="item in data.directories" :key="item.name" class="settings-directory">
              <p class="wrap-anywhere font-medium text-highlighted">{{ caDisplayName(item.name) }}</p>
              <p class="settings-caption truncate" :title="item.url">{{ item.url }}</p>
            </li>
          </ul>
          <p v-else class="content-note text-muted">{{ t('accounts.ca.noDirectories') }}</p>
        </div>
      </template>
    </section>

    <section class="surface panel-section">
      <div>
        <h2>{{ t('accounts.settings.preferences') }}</h2>
        <p class="content-note text-muted">{{ t('accounts.settings.preferenceDescription') }}</p>
      </div>
      <div class="grid gap-4 sm:grid-cols-3">
        <UFormField :label="t('language')">
          <USelect v-model="locale" :items="languages" class="w-full" />
        </UFormField>
        <UFormField :label="t('theme.label')">
          <USelect v-model="theme" :items="themes" class="w-full" />
        </UFormField>
        <UFormField :label="t('accounts.settings.timeZone')">
          <USelect v-model="timeZone" :items="timeZones" class="w-full" />
        </UFormField>
      </div>
    </section>
  </div>
</template>
