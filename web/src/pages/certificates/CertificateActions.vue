<script setup lang="ts">
import UButton from '@nuxt/ui/components/Button.vue'
import { useI18n } from 'vue-i18n'
import type { Issuer } from '../../api/certs'

defineProps<{ config?: boolean; issuer?: Issuer; enabled?: boolean; busy?: boolean }>()
const emit = defineEmits<{
  edit: [event: MouseEvent]
  remove: [event: MouseEvent]
  toggle: [event: MouseEvent]
  issue: [event: MouseEvent]
  publish: [event: MouseEvent]
}>()
const { t } = useI18n()
</script>

<template>
  <div class="flex flex-wrap items-center gap-1">
    <UButton size="sm" variant="ghost" class="app-row-action" :disabled="busy" @click="emit('issue', $event)">{{ t('cert.issueAction') }}</UButton>
    <template v-if="config">
      <UButton size="sm" variant="ghost" class="app-row-action" :disabled="busy" @click="emit('edit', $event)">{{ t('cert.edit') }}</UButton>
      <UButton size="sm" variant="ghost" class="app-row-action" data-tone="error" :disabled="busy" @click="emit('remove', $event)">{{ t('cert.removeShort') }}</UButton>
      <UButton size="sm" variant="ghost" class="app-row-action" :data-tone="enabled ? 'warning' : undefined" :disabled="busy" @click="emit('toggle', $event)">{{ t(enabled ? 'cert.disableSchedule' : 'cert.enableSchedule') }}</UButton>
    </template>
    <UButton v-if="issuer" size="sm" variant="ghost" class="app-row-action" :disabled="busy || issuer.not_after === null" @click="emit('publish', $event)">{{ t('cert.publishAction') }}</UButton>
  </div>
</template>
