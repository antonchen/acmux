<script setup lang="ts">
import { computed } from 'vue'
import { I18nT, useI18n } from 'vue-i18n'
import StatusBadge from '../../components/StatusBadge.vue'
import type { Issuer } from '../../api/certs'
import { day, expiryTone, validity } from './presentation'

const props = defineProps<{ issuers: Issuer[]; now: number; showExpiryDate?: boolean; inline?: boolean }>()
const { t } = useI18n()
const valid = computed(() => props.issuers.filter(issuer => validity(issuer, props.now) === 'valid'))
const exceptions = computed(() => [...new Set(props.issuers.map(issuer => validity(issuer, props.now)))].filter(status => status !== 'valid'))
const remainingSeconds = computed(() => {
  if (!valid.value.length) return
  return Math.min(...valid.value.map(issuer => issuer.not_after!)) - props.now
})
const remaining = computed(() => {
  const seconds = remainingSeconds.value
  if (seconds === undefined) return ''
  if (seconds >= day) return t('cert.days', Math.floor(seconds / day))
  if (seconds >= 3600) return t('cert.hours', Math.floor(seconds / 3600))
  return t('cert.minutes', Math.ceil(seconds / 60))
})
const expiryDate = computed(() => {
  if (!props.showExpiryDate || props.issuers.length !== 1) return
  const expiry = props.issuers[0]?.not_after
  if (expiry == null) return
  return new Date(expiry * 1000).toISOString().slice(0, 10)
})
</script>

<template>
  <div :class="inline ? 'inline-flex flex-wrap items-center gap-x-1.5 gap-y-0.5' : 'grid justify-items-start gap-1'">
    <span v-if="remainingSeconds !== undefined" class="certificate-expiry whitespace-nowrap" :data-tone="expiryTone(remainingSeconds)">
      {{ remaining }}
    </span>
    <div v-if="exceptions.length" class="inline-flex flex-wrap items-center gap-1">
      <template v-for="status in exceptions" :key="status">
        <span v-if="status === 'expired'" class="certificate-expiry" data-tone="urgent">{{ t('status.expired') }}</span>
        <StatusBadge v-else category="validity" :status="status" />
      </template>
    </div>
    <span v-if="issuers.length > 1" class="certificate-expiry-note text-xs">{{ t('cert.instanceCount', issuers.length) }}</span>
    <span v-else-if="expiryDate" class="certificate-expiry-note whitespace-nowrap text-xs">
      <span v-if="inline && remainingSeconds !== undefined" class="me-1.5" aria-hidden="true">·</span>
      <I18nT keypath="cert.expiryDate" tag="span">
        <template #date><time :datetime="expiryDate">{{ expiryDate }}</time></template>
      </I18nT>
    </span>
  </div>
</template>
