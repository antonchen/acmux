<script setup lang="ts">
import UApp from '@nuxt/ui/components/App.vue'
import { en, zh_cn } from '@nuxt/ui/locale'
import { defineAsyncComponent } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterView } from 'vue-router'
import { session } from './composables/session'

const DefaultLayout = defineAsyncComponent(() => import('./layouts/DefaultLayout.vue'))
const LoginPage = defineAsyncComponent(() => import('./pages/LoginPage.vue'))

const { locale, t } = useI18n()
const { authenticated, restoring } = session
</script>

<template>
  <UApp :locale="locale === 'en' ? en : zh_cn">
    <DefaultLayout v-if="authenticated">
      <RouterView />
    </DefaultLayout>
    <main v-else-if="restoring" class="login-page">
      <p role="status" class="text-muted">{{ t('common.loading') }}</p>
    </main>
    <LoginPage v-else />
  </UApp>
</template>
