<script setup lang="ts">
import UButton from '@nuxt/ui/components/Button.vue'
import USlideover from '@nuxt/ui/components/Slideover.vue'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { Certificate, Issuer } from '../../api/certs'
import JobErrorMessage from '../../components/JobErrorMessage.vue'
import StatusBadge from '../../components/StatusBadge.vue'
import { timeZone } from '../../composables/preferences'
import CertificateExpiry from './CertificateExpiry.vue'
import RequestError from './RequestError.vue'
import { caDisplayName } from '../../locales/caNames'

defineProps<{ certificate?: Certificate; issuer?: Issuer; now: number; returnFocus?: HTMLElement; loading?: boolean; error?: unknown; busy?: boolean }>()
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ publish: [event: MouseEvent, storageID?: number]; issue: [event: MouseEvent] }>()
const { t } = useI18n()
const dateTime = computed(() => new Intl.DateTimeFormat('sv-SE', {
  year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit',
  hourCycle: 'h23', timeZone: timeZone.value === 'UTC' ? 'UTC' : undefined,
}))

function time(seconds: number) {
  return dateTime.value.format(seconds * 1000)
}
</script>

<template>
  <USlideover
    v-model:open="open"
    :title="issuer ? caDisplayName(issuer.ca) : t('cert.inspect')"
    :description="certificate?.name"
    :ui="{ content: 'app-overlay app-drawer' }"
    :content="{ onCloseAutoFocus: () => returnFocus?.focus() }"
  >
    <template #body>
      <RequestError :error="error" />
      <p v-if="loading && !issuer" class="text-muted" role="status">{{ t('common.loading') }}</p>
      <p v-else-if="!issuer && !error" class="text-muted">{{ t('cert.issuerMissing') }}</p>
      <div v-if="issuer && certificate" class="form-stack">
        <dl class="cert-facts">
          <dt>{{ t('cert.validity') }}</dt><dd><CertificateExpiry :issuers="[issuer]" :now="now" /></dd>
          <template v-if="issuer.not_before !== null && issuer.not_after !== null">
            <dt>{{ t('cert.validFrom') }}</dt><dd>{{ time(issuer.not_before) }}</dd>
            <dt>{{ t('cert.validUntil') }}</dt><dd class="font-medium tabular-nums text-highlighted">{{ time(issuer.not_after) }}</dd>
          </template>
          <dt>{{ t('cert.issue') }}</dt><dd><StatusBadge category="issue" :status="issuer.issue.status" /></dd>
          <template v-if="issuer.issue.status === 'running' && issuer.issue.phase">
            <dt>{{ t('cert.phaseLabel') }}</dt><dd>{{ t(`cert.phase.${issuer.issue.phase}`, issuer.issue.phase) }}</dd>
          </template>
          <dt>{{ t('cert.attempts') }}</dt><dd>{{ issuer.issue.attempts }}</dd>
          <template v-if="issuer.renew_on">
            <dt>{{ t(certificate.enabled ? 'cert.renewOn' : 'cert.renewReference') }}</dt><dd><time :datetime="issuer.renew_on">{{ issuer.renew_on }}</time></dd>
          </template>
          <template v-if="issuer.issue.next_run_at !== null">
            <dt>{{ t('cert.nextRun') }}</dt><dd>{{ time(issuer.issue.next_run_at) }}</dd>
          </template>
          <template v-if="issuer.issue.last_error">
            <dt>{{ t('cert.lastError') }}</dt><dd class="text-error"><JobErrorMessage :code="issuer.issue.last_error.code" /></dd>
            <template v-if="issuer.issue.last_error.retry_after_at">
              <dt>{{ t('cert.retryAfter') }}</dt><dd>{{ time(issuer.issue.last_error.retry_after_at) }}</dd>
            </template>
          </template>
          <dt>{{ t('cert.publish') }}</dt>
          <dd>
            <StatusBadge category="publish" :status="issuer.publish.status" />
          </dd>
          <template v-if="issuer.publish.next_run_at !== null">
            <dt>{{ t('cert.nextPublish') }}</dt><dd>{{ time(issuer.publish.next_run_at) }}</dd>
          </template>
          <template v-if="issuer.publish.last_error">
            <dt>{{ t('cert.lastPublishError') }}</dt><dd class="text-error"><JobErrorMessage :code="issuer.publish.last_error.code" /></dd>
          </template>
        </dl>
        <section class="grid gap-3">
          <h2>{{ t('cert.remote') }}</h2>
          <StatusBadge v-if="!issuer.publish_results.length" class="justify-self-start" category="summary" status="local_only" />
          <article v-for="target in issuer.publish_results" :key="target.storage_id" class="grid gap-2 rounded-lg border border-default p-3.5 md:p-3">
            <div class="flex flex-wrap items-center justify-between gap-2">
              <h3>{{ target.storage_name }}</h3>
              <StatusBadge category="remote" :status="target.status" />
            </div>
            <JobErrorMessage v-if="target.last_error" class="wrap-anywhere text-error" :code="target.last_error.code" />
            <div class="grid gap-1 text-sm text-muted">
              <span>{{ t('cert.lastPublished') }}</span>
              <span v-if="target.not_before !== null && target.not_after !== null" class="font-medium text-highlighted">{{ time(target.not_before) }} – {{ time(target.not_after) }}<template v-if="target.encryption"> · {{ target.encryption }}</template></span>
              <span v-else>{{ t('cert.noRecord') }}</span>
            </div>
            <UButton
              color="neutral" variant="outline" size="xs" class="justify-self-start"
              :disabled="busy || issuer.not_after === null"
              @click="emit('publish', $event, target.storage_id)"
            >{{ t('cert.targetOnly', { name: target.storage_name }) }}</UButton>
          </article>
        </section>
      </div>
    </template>
    <template #footer>
      <div v-if="issuer" class="flex flex-wrap gap-2">
        <UButton color="primary" variant="solid" :disabled="busy" @click="emit('issue', $event)">{{ t('cert.issueAction') }}</UButton>
        <UButton :disabled="busy || issuer.not_after === null" color="neutral" variant="outline" @click="emit('publish', $event)">{{ t('cert.publishAll') }}</UButton>
        <UButton :disabled="busy || issuer.not_after === null" color="neutral" variant="outline" @click="emit('publish', $event, 0)">{{ t('cert.localOnly') }}</UButton>
      </div>
    </template>
  </USlideover>
</template>
