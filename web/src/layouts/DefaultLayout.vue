<script setup lang="ts">
import UButton from '@nuxt/ui/components/Button.vue'
import UDropdownMenu from '@nuxt/ui/components/DropdownMenu.vue'
import UIcon from '@nuxt/ui/components/Icon.vue'
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRoute } from 'vue-router'
import certificateIcon from '../assets/certificate.svg'
import PreferencesMenu from '../components/PreferencesMenu.vue'
import { session } from '../composables/session'

const { t } = useI18n()
const route = useRoute()
const collapsed = ref(false)
const nav = [
  { key: 'certificates', slot: 'certificate' as const, to: '/certs' },
  { key: 'ca', icon: 'i-lucide-landmark', to: '/ca-accounts' },
  { key: 'dns', icon: 'i-lucide-globe', to: '/dns-accounts' },
  { key: 'publish', icon: 'i-lucide-cloud-upload', to: '/publish' },
  { key: 'settings', icon: 'i-lucide-settings', to: '/settings' },
]
const mobileItems = computed(() => nav.map(item => ({
  ...item,
  label: t(`nav.${item.key}`),
})))
</script>

<template>
  <div class="app-layout" :data-collapsed="collapsed">
    <aside id="app-sidebar" class="app-sidebar">
      <RouterLink to="/certs" class="app-brand" aria-label="ACMUX">
        <span class="brand-mark"><img :src="certificateIcon" width="20" height="20" alt=""></span>
        <span v-if="!collapsed">ACMUX</span>
      </RouterLink>
      <nav class="app-nav" :aria-label="t('nav.label')">
        <RouterLink
          v-for="item in nav"
          :key="item.key"
          :to="item.to"
          :aria-label="t(`nav.${item.key}`)"
          :title="t(`nav.${item.key}`)"
          class="app-nav-item"
          :class="{ 'router-link-active': item.key === 'publish' && route.name === 'storages' }"
        >
          <UIcon v-if="item.icon" :name="item.icon" class="app-nav-icon" />
          <span v-else class="app-nav-icon app-nav-certificate" aria-hidden="true" />
          <span v-if="!collapsed">{{ t(`nav.${item.key}`) }}</span>
        </RouterLink>
      </nav>
    </aside>
    <div class="app-workspace">
      <header class="app-topbar">
        <div class="flex min-w-0 items-center gap-2">
          <UButton
            class="desktop-navigation"
            :icon="collapsed ? 'i-lucide-panel-left-open' : 'i-lucide-panel-left-close'"
            color="neutral" variant="ghost"
            aria-controls="app-sidebar"
            :aria-expanded="!collapsed"
            :aria-label="t('nav.toggle')"
            @click="collapsed = !collapsed"
          />
          <UDropdownMenu :items="mobileItems">
            <UButton class="mobile-navigation" icon="i-lucide-menu" color="neutral" variant="ghost" :aria-label="t('nav.label')" />
            <template #certificate-leading>
              <img :src="certificateIcon" width="20" height="20" alt="" class="size-5 shrink-0">
            </template>
          </UDropdownMenu>
          <span class="truncate" aria-current="page">{{ t(`nav.${String(route.name)}`) }}</span>
        </div>
        <div class="flex shrink-0 items-center gap-1">
          <PreferencesMenu />
          <UButton icon="i-lucide-log-out" color="neutral" variant="ghost" :aria-label="t('login.logout')" :title="t('login.logout')" @click="session.logout" />
        </div>
      </header>
      <main class="app-content">
        <slot />
      </main>
    </div>
  </div>
</template>
