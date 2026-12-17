import { ref, watchEffect } from 'vue'

export type Theme = 'system' | 'light' | 'dark'

export const timeZone = ref<'local' | 'UTC'>(localStorage.getItem('acmux.timeZone') === 'UTC' ? 'UTC' : 'local')
watchEffect(() => localStorage.setItem('acmux.timeZone', timeZone.value))

const saved = localStorage.getItem('acmux.theme')
export const theme = ref<Theme>(saved === 'dark' || saved === 'light' ? saved : 'system')
const media = matchMedia('(prefers-color-scheme: dark)')
const darkSystem = ref(media.matches)
media.addEventListener('change', event => { darkSystem.value = event.matches })

watchEffect(() => {
  const dark = theme.value === 'dark' || (theme.value === 'system' && darkSystem.value)
  document.documentElement.classList.toggle('dark', dark)
  document.documentElement.style.colorScheme = dark ? 'dark' : 'light'
  localStorage.setItem('acmux.theme', theme.value)
})
