<script setup lang="ts">
import UButton from '@nuxt/ui/components/Button.vue'
import UDropdownMenu from '@nuxt/ui/components/DropdownMenu.vue'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { theme } from '../composables/preferences'

const { locale, t } = useI18n()
const themes = [
  { value: 'system', icon: 'i-lucide-monitor' },
  { value: 'light', icon: 'i-lucide-sun' },
  { value: 'dark', icon: 'i-lucide-moon' },
] as const
const themeIcon = computed(() => themes.find(item => item.value === theme.value)?.icon)
const themeItems = computed(() => themes.map(item => ({
  label: t(`theme.${item.value}`),
  icon: item.icon,
  type: 'checkbox' as const,
  checked: item.value === theme.value,
  onSelect: () => { theme.value = item.value },
})))
const languageItems = computed(() => [
  { value: 'zh-CN', label: '简体中文' },
  { value: 'en', label: 'English' },
].map(item => ({
  label: item.label,
  type: 'checkbox' as const,
  checked: item.value === locale.value,
  onSelect: () => { locale.value = item.value },
})))
</script>

<template>
  <UDropdownMenu :items="themeItems">
    <UButton :icon="themeIcon" color="neutral" variant="ghost" :aria-label="t('theme.label')" />
  </UDropdownMenu>
  <UDropdownMenu :items="languageItems">
    <UButton icon="i-lucide-languages" color="neutral" variant="ghost" :aria-label="t('language')" />
  </UDropdownMenu>
</template>
