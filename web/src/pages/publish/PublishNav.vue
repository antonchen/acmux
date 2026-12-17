<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'

const { t } = useI18n()
</script>

<template>
  <div class="page-view-toolbar">
    <nav class="page-views" :aria-label="t('nav.publish')">
      <RouterLink :to="{ name: 'publish' }">
        {{ t('publish.records') }}
      </RouterLink>
      <RouterLink :to="{ name: 'storages' }">
        {{ t('nav.storages') }}
      </RouterLink>
    </nav>
    <div v-if="$slots.actions" class="ms-auto">
      <slot name="actions" />
    </div>
  </div>
</template>
