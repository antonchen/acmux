<script setup lang="ts">
import UButton from '@nuxt/ui/components/Button.vue'
import UModal from '@nuxt/ui/components/Modal.vue'
import { useI18n } from 'vue-i18n'

defineProps<{
  title: string
  description: string
  scope: string[]
  destructive?: boolean
  returnFocus?: HTMLElement
}>()
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ confirm: [] }>()
const { t } = useI18n()

function confirm() {
  open.value = false
  emit('confirm')
}
</script>

<template>
  <UModal
    v-model:open="open"
    :title="title"
    :description="description"
    :ui="{ content: 'app-overlay' }"
    :content="{ onCloseAutoFocus: () => returnFocus?.focus() }"
  >
    <template #body>
      <ul class="grid max-h-[50dvh] list-disc gap-1 overflow-y-auto ps-5">
        <li v-for="item in scope" :key="item" class="break-all">{{ item }}</li>
      </ul>
    </template>
    <template #footer>
      <div class="flex w-full justify-end gap-2">
        <UButton color="neutral" variant="outline" @click="open = false">{{ t('common.cancel') }}</UButton>
        <UButton :color="destructive ? 'error' : 'primary'" :variant="destructive ? 'subtle' : 'solid'" @click="confirm">{{ t('common.confirm') }}</UButton>
      </div>
    </template>
  </UModal>
</template>
