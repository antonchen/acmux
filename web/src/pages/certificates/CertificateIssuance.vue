<script setup lang="ts">
import { computed } from 'vue'
import StatusBadge from '../../components/StatusBadge.vue'
import type { Issuer } from '../../api/certs'

const props = defineProps<{ issuers: Issuer[] }>()
const statuses = computed(() => [...new Set(props.issuers.map(issuer => issuer.issue.status))])
</script>

<template>
  <StatusBadge v-if="statuses.includes('failed')" category="issue" status="failed" />
  <StatusBadge v-else-if="statuses.length > 1" category="summary" status="issue_mixed" />
  <StatusBadge v-else-if="statuses[0] === 'succeeded' && issuers.length > 1" category="summary" status="all_issued" />
  <StatusBadge v-else-if="statuses[0]" category="issue" :status="statuses[0]" />
</template>
