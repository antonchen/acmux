import { watchEffect } from 'vue'
import { createI18n } from 'vue-i18n'
import en from './en'
import zhCN from './zh-CN'
import { en as accountsEn, zhCN as accountsZh } from './accounts'
import { en as publishEn, zhCN as publishZh } from './publish'
import { en as storagesEn, zhCN as storagesZh } from './storages'
import { timeZone } from '../composables/preferences'

const savedLocale = localStorage.getItem('acmux.language')
const locale = savedLocale === 'en' ? 'en' : 'zh-CN'
const dateTime = { dateStyle: 'medium', timeStyle: 'short' } as const

export const i18n = createI18n({
  legacy: false,
  locale,
  fallbackLocale: 'en',
  messages: {
    en: { ...en, accounts: accountsEn, publish: publishEn, storages: storagesEn },
    'zh-CN': { ...zhCN, accounts: accountsZh, publish: publishZh, storages: storagesZh },
  },
  datetimeFormats: { en: { dateTime }, 'zh-CN': { dateTime } },
})

watchEffect(() => {
  const format = { ...dateTime, timeZone: timeZone.value === 'UTC' ? 'UTC' : undefined }
  for (const language of ['zh-CN', 'en'] as const) {
    i18n.global.setDateTimeFormat(language, { dateTime: format })
  }
})

watchEffect(() => {
  const current = i18n.global.locale.value
  document.documentElement.lang = current
  localStorage.setItem('acmux.language', current)
})
