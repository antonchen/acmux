<script setup lang="ts">
import { useI18n } from 'vue-i18n'

defineProps<{ code: string }>()
const { t, te } = useI18n()
</script>

<template>
  <span :title="code">{{ te(`jobErrors.${code}`) ? t(`jobErrors.${code}`) : code }}</span>
</template>
