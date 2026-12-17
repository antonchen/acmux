<script setup lang="ts">
import UButton from '@nuxt/ui/components/Button.vue'
import USlideover from '@nuxt/ui/components/Slideover.vue'
import { useToast } from '@nuxt/ui/composables'
import { onScopeDispose, ref, useId, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ApiError } from '../../api/client'
import { requestError } from './useQuery'

const props = defineProps<{
  title: string
  saveLabel: string
  returnFocus?: HTMLElement
  ready: boolean
  save: (signal: AbortSignal) => Promise<void>
}>()
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ saved: [] }>()
const { t, d } = useI18n()
const toast = useToast()
const formID = useId()
const saving = ref(false)
const error = ref('')
const retryAt = ref<Date>()
const code = ref<string>()
const lifetime = new AbortController()
onScopeDispose(() => lifetime.abort())
watch(open, () => { error.value = '' })

async function submit() {
  if (!props.ready || saving.value) return
  error.value = ''
  saving.value = true
  try {
    await props.save(lifetime.signal)
    if (lifetime.signal.aborted) return
    open.value = false
    emit('saved')
    toast.add({ title: t('accounts.saved'), color: 'success' })
  } catch (cause) {
    if (!lifetime.signal.aborted) {
      error.value = requestError(cause)
      retryAt.value = cause instanceof ApiError ? cause.retryAt : undefined
      code.value = cause instanceof ApiError ? cause.code : undefined
    }
  } finally {
    if (!lifetime.signal.aborted) saving.value = false
  }
}
</script>

<template>
  <USlideover
    v-model:open="open" :title="title" :dismissible="!saving" :close="!saving"
    :ui="{ content: 'app-overlay app-drawer sm:max-w-lg' }"
    :content="{ onCloseAutoFocus: () => returnFocus?.focus() }"
  >
    <template #body>
      <form :id="formID" :aria-busy="saving" @submit.prevent="submit">
        <fieldset class="form-stack min-w-0" :disabled="saving">
          <slot />
          <p v-if="error" role="alert" class="text-error">
            {{ retryAt ? t('errors.retryAt', { time: d(retryAt, 'dateTime') }) : t(error) }}
            <code v-if="code">{{ code }}</code>
          </p>
        </fieldset>
      </form>
    </template>
    <template #footer>
      <div class="flex w-full justify-end gap-2">
        <UButton
          type="button" color="neutral" variant="outline" :disabled="saving" :label="t('common.cancel')"
          @click="open = false"
        />
        <UButton type="submit" color="primary" variant="solid" :form="formID" :disabled="!ready" :loading="saving" :label="saveLabel" />
      </div>
    </template>
  </USlideover>
</template>
