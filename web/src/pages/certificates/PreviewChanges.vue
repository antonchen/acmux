<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import type { CertificatePreview } from '../../api/certs'
import { caDisplayName } from '../../locales/caNames'

const props = defineProps<{ preview: CertificatePreview; storageNames: ReadonlyMap<number, string>; localRoot: string }>()
const { t } = useI18n()

function names(ids: number[]) {
  return ids.map(id => props.storageNames.get(id) ?? `#${id}`).join(', ')
}
</script>

<template>
  <div class="grid gap-2">
    <p>{{ t('editor.previewName', { name: preview.cert.name }) }}</p>
    <p v-if="preview.added_domains.length">{{ t('editor.addedDomains') }} · {{ preview.added_domains.join(', ') }}</p>
    <ul class="grid gap-3">
      <li v-for="change in preview.changes" :key="change.ca" class="grid gap-1 break-words">
        <span><strong>{{ caDisplayName(change.ca) }}</strong> · {{ t(`editor.instance.${change.instance}`) }}</span>
        <span v-if="change.issue !== 'unchanged'">{{ t(`editor.issueMode.${change.issue}`) }}</span>
        <span v-if="change.publish !== 'unchanged'">{{ t(`editor.publishMode.${change.publish}`) }}</span>
        <span v-if="change.storage_ids?.length">{{ t('editor.targets', { names: names(change.storage_ids) }) }}</span>
        <span v-if="change.removed_storage_ids?.length">{{ t('editor.removedTargets', { names: names(change.removed_storage_ids) }) }}</span>
        <span v-if="change.remove_local_name">{{ t('editor.removeLocal', { path: `${localRoot}/${change.ca}/${change.remove_local_name}/` }) }}</span>
        <span v-if="change.write_local_name">{{ t('editor.writeLocal', { path: `${localRoot}/${change.ca}/${change.write_local_name}/` }) }}</span>
        <span v-if="change.cancelled_tasks?.length">{{ t('editor.cancelled', { tasks: change.cancelled_tasks.map(kind => t(`cert.${kind}`)).join(', ') }) }}</span>
        <span v-if="change.cancelled_storage_ids?.length">{{ t('editor.cancelledTargets', { names: names(change.cancelled_storage_ids) }) }}</span>
        <span v-if="change.continuing_tasks?.length">{{ t('editor.continuing', { tasks: change.continuing_tasks.map(kind => t(`cert.${kind}`)).join(', ') }) }}</span>
      </li>
    </ul>
  </div>
</template>
