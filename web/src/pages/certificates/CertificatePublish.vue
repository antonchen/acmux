<script setup lang="ts">
import { computed } from 'vue'
import StatusBadge from '../../components/StatusBadge.vue'
import type { Issuer } from '../../api/certs'
import { isRemoteError } from './presentation'

const props = defineProps<{ issuers: Issuer[] }>()
const statuses = computed(() => {
  const targets = props.issuers.flatMap(issuer => issuer.publish_results)
  return [...new Set(targets.map(target => target.status))]
})
const summary = computed(() => {
  if (statuses.value.length < 2) return
  return statuses.value.some(isRemoteError) ? 'partial_failure' : 'publish_mixed'
})
</script>

<template>
  <StatusBadge v-if="!statuses.length" category="summary" status="local_only" />
  <StatusBadge v-else-if="summary" category="summary" :status="summary" />
  <StatusBadge v-else-if="statuses[0]" category="remote" :status="statuses[0]" />
</template>
