import { createRouter, createWebHistory } from 'vue-router'

export const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: '/', redirect: '/certs' },
    { path: '/certs', name: 'certificates', component: () => import('../pages/CertificatesPage.vue') },
    { path: '/ca-accounts', name: 'ca', component: () => import('../pages/CAAccountsPage.vue') },
    { path: '/dns-accounts', name: 'dns', component: () => import('../pages/DNSAccountsPage.vue') },
    { path: '/publish', name: 'publish', component: () => import('../pages/PublishPage.vue') },
    { path: '/storages', name: 'storages', component: () => import('../pages/StoragesPage.vue') },
    { path: '/settings', name: 'settings', component: () => import('../pages/SettingsPage.vue') },
  ],
})
