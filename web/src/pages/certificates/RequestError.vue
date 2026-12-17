<script setup lang="ts">
import UAlert from '@nuxt/ui/components/Alert.vue'
import UButton from '@nuxt/ui/components/Button.vue'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRequestMessage } from '../../composables/useOperationToast'
import { ApiError } from '../../api/client'

const props = defineProps<{ error: unknown; refresh?: boolean }>()
const emit = defineEmits<{ refresh: [] }>()
const { t } = useI18n()
const code = computed(() => props.error instanceof ApiError ? props.error.code : undefined)
const message = useRequestMessage()
</script>

<template>
  <UAlert v-if="error" class="app-tone-error" color="error" variant="subtle" icon="i-lucide-circle-alert" :title="message(error)" role="alert">
    <template v-if="code" #description><code>{{ code }}</code></template>
    <template v-if="refresh" #actions>
      <UButton size="sm" color="neutral" variant="outline" @click="emit('refresh')">{{ t('common.refresh') }}</UButton>
    </template>
  </UAlert>
</template>
