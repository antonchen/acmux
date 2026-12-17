import { createApp, watch } from 'vue'
import ui from '@nuxt/ui/vue-plugin'
import App from './App.vue'
import { session } from './composables/session'
import { i18n } from './locales'
import { router } from './router'
import './assets/css/main.css'

const app = createApp(App).use(i18n).use(ui)

// Initial navigation loads the requested admin page, even on a direct link.
watch(session.authenticated, () => {
  app.use(router)
}, { once: true, flush: 'sync' })

app.mount('#app')
void session.restore()
