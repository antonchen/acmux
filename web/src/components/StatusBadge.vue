<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { RemoteStatus, TaskStatus } from '../api/certs'
import { outcomes } from '../locales/status'

const tones = {
  valid: 'success',
  no_certificate: 'neutral',
  not_yet_valid: 'warning',
  expired: 'error',
  idle: 'neutral',
  queued: 'warning',
  running: 'info',
  retry_wait: 'warning',
  issue_success: 'success',
  issue_failure: 'error',
  publish_complete: 'info',
  publish_failure: 'error',
  all_issued: 'success',
  issue_mixed: 'info',
  pending: 'warning',
  remote_success: 'success',
  remote_failure: 'error',
  partial_failure: 'warning',
  not_published: 'neutral',
  local_only: 'neutral',
  unrecorded: 'neutral',
  publish_mixed: 'info',
} as const

type Status = keyof typeof tones
type Category = 'validity' | 'issue' | 'publish' | 'remote' | 'summary'

const props = defineProps<{
  category: Category
  status: Status | TaskStatus | RemoteStatus
}>()
const { t } = useI18n()
const key = computed(() => {
  if (props.category === 'remote' && props.status === 'idle') return 'not_published'
  if (props.status !== 'succeeded' && props.status !== 'failed') return props.status
  if (props.category === 'summary' || props.category === 'validity') return 'idle'
  return outcomes[props.category][props.status]
})
</script>

<template>
  <span class="certificate-status" :class="`app-tone-${tones[key]}`">
    {{ t(`status.${key}`) }}
  </span>
</template>
