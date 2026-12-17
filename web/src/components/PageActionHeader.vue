<script setup lang="ts">
import UButton from '@nuxt/ui/components/Button.vue'

defineProps<{
  label?: string
  icon?: string
  disabled?: boolean
}>()

const emit = defineEmits<{ action: [event: MouseEvent] }>()
</script>

<template>
  <header class="page-action-header">
    <div v-if="$slots.default" class="page-action-header-context"><slot /></div>
    <div v-if="label || $slots.actions" class="page-action-header-actions">
      <slot name="actions" />
      <UButton
        v-if="label" type="button" color="primary" variant="solid"
        :icon="icon || 'i-lucide-plus'" :label="label" :disabled="disabled"
        @click="emit('action', $event)"
      />
    </div>
  </header>
</template>
