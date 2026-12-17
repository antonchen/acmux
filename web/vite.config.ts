import ui from '@nuxt/ui/vite'
import vue from '@vitejs/plugin-vue'
import { defineConfig } from 'vite'

export default defineConfig({
  plugins: [
    vue(),
    ui({
      components: false,
      autoImport: false,
      colorMode: false,
      ui: {
        colors: {
          primary: 'blue',
          neutral: 'slate',
          success: 'emerald',
          warning: 'amber',
          error: 'red',
          info: 'sky',
        },
        button: {
          slots: { base: 'app-button' },
          defaultVariants: { color: 'neutral', variant: 'outline' },
          compoundVariants: [
            { color: 'primary', variant: 'solid', class: 'app-button-primary' },
            { color: 'neutral', variant: 'outline', class: 'app-button-secondary' },
            { variant: 'ghost', class: 'app-button-ghost' },
            { color: 'primary', variant: 'soft', class: 'app-selection' },
            { color: 'error', variant: ['solid', 'subtle'], class: 'app-tone-error' },
          ],
        },
        input: { slots: { base: 'app-field' } },
        select: { slots: { base: 'app-field', content: 'z-10 dark:bg-muted', item: 'inline-flex items-center', itemLabel: 'leading-tight' } },
        dropdownMenu: { slots: { item: 'inline-flex items-center', itemLabel: 'leading-tight' } },
        table: { slots: { base: 'app-table' } },
        alert: {
          slots: { icon: 'self-center' },
          compoundVariants: (['success', 'info', 'warning', 'error'] as const).map(color => ({
            color,
            variant: 'subtle' as const,
            class: { root: `app-alert app-alert-${color}` },
          })),
        },
        toast: {
          slots: { icon: 'self-center' },
          variants: {
            color: {
              success: { root: 'app-tone-success' },
              info: { root: 'app-tone-info' },
              warning: { root: 'app-tone-warning' },
              error: { root: 'app-tone-error' },
            },
          },
        },
      },
      icon: { clientBundle: { scan: true } },
    }),
  ],
  server: {
    proxy: { '^/v1(?:/|$)': 'http://127.0.0.1:8080' },
  },
  build: {
    outDir: '../internal/server/web/dist',
    emptyOutDir: true,
  },
})
