import { ref } from 'vue'
import { createRouter, createWebHistory, loadRouteLocation, type RouteLocationNormalized, type RouteLocationRaw } from 'vue-router'

import { onUnauthorized } from '@/api/client'
import type { HubKind } from '@/api/hub'
import { t } from '@/i18n'
import { ADMIN_NAV, SETTINGS_NAV } from '@/layouts/consoleNav'
import { useAuthStore } from '@/stores/auth'

declare module 'vue-router' {
  interface RouteMeta {
    admin?: boolean
    guest?: boolean
    public?: boolean
    /** Route name of the highlighted menu item; child pages point to their parent list page. */
    nav?: string
    /** Use a wider content area for editors and catalogs. */
    wide?: boolean
    /** Kind of the packages listed by the Sayrud Hub catalog page. */
    hubKind?: HubKind
    /** Height of the header with the button of the inbox, whose drawer opens below it. The other pages have no drawer. */
    inbox?: number
  }
}

const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: '/', name: 'home', component: () => import('@/pages/HomePage.vue'), meta: { inbox: 56 } },
    // Linked by the emails, the home page with the drawer open.
    { path: '/inbox', name: 'inbox', component: () => import('@/pages/HomePage.vue'), meta: { inbox: 56 } },
    {
      path: '/share/:shareToken/:tableUID?/:viewUID?',
      name: 'shared-base',
      component: () => import('@/pages/BasePage.vue'),
      meta: { public: true },
    },
    {
      path: '/base/:projectUID/workflow/:workflowUID',
      name: 'base-workflow',
      component: () => import('@/pages/BasePage.vue'),
      meta: { public: true, inbox: 52 },
    },
    {
      path: '/base/:projectUID/credentials',
      name: 'base-credentials',
      component: () => import('@/pages/BasePage.vue'),
      meta: { inbox: 52 },
    },
    {
      path: '/base/:projectUID/webhooks',
      name: 'base-webhooks',
      component: () => import('@/pages/BasePage.vue'),
      meta: { inbox: 52 },
    },
    {
      path: '/base/:projectUID/:tableUID?/:viewUID?',
      name: 'base',
      component: () => import('@/pages/BasePage.vue'),
      meta: { public: true, inbox: 52 },
    },
    {
      path: '/settings',
      component: () => import('@/layouts/ConsoleLayout.vue'),
      // The function props are evaluated when rendering, so the title follows the language.
      props: () => ({ title: t('userMenu.accountSettings'), nav: SETTINGS_NAV }),
      redirect: { name: 'settings-profile' },
      children: [
        { path: 'profile', name: 'settings-profile', component: () => import('@/pages/settings/ProfilePage.vue') },
        {
          path: 'preferences',
          name: 'settings-preferences',
          component: () => import('@/pages/settings/PreferencesPage.vue'),
        },
        { path: 'security', name: 'settings-security', component: () => import('@/pages/settings/SecurityPage.vue') },
        { path: 'devices', name: 'settings-devices', component: () => import('@/pages/settings/DevicesPage.vue') },
        { path: 'tokens', name: 'settings-tokens', component: () => import('@/pages/settings/TokensPage.vue') },
        { path: 'bots', name: 'settings-bots', component: () => import('@/pages/settings/MyBotsPage.vue') },
        {
          path: 'bots/:botId',
          name: 'settings-bot',
          component: () => import('@/pages/settings/MyBotPage.vue'),
          meta: { nav: 'settings-bots' },
        },
      ],
    },
    {
      path: '/admin',
      component: () => import('@/layouts/ConsoleLayout.vue'),
      props: () => ({ title: t('userMenu.adminConsole'), nav: ADMIN_NAV }),
      meta: { admin: true },
      redirect: { name: 'admin-overview' },
      children: [
        { path: 'overview', name: 'admin-overview', component: () => import('@/pages/admin/OverviewPage.vue') },
        { path: 'users', name: 'admin-users', component: () => import('@/pages/admin/UsersPage.vue') },
        { path: 'bots', name: 'admin-bots', component: () => import('@/pages/admin/BotsPage.vue') },
        { path: 'bots/:botId', name: 'admin-bot', component: () => import('@/pages/admin/BotPage.vue'), meta: { nav: 'admin-bots' } },
        { path: 'projects', name: 'admin-projects', component: () => import('@/pages/admin/ProjectsPage.vue') },
        {
          path: 'sign-in-methods',
          name: 'admin-sign-in-methods',
          component: () => import('@/pages/admin/SignInMethodsPage.vue'),
        },
        {
          path: 'security',
          name: 'admin-security',
          component: () => import('@/pages/admin/SecuritySettingsPage.vue'),
        },
        { path: 'site', name: 'admin-site', component: () => import('@/pages/admin/SitePage.vue') },
        { path: 'ai', name: 'admin-ai', component: () => import('@/pages/admin/AIModelPage.vue') },
        { path: 'mail', name: 'admin-mail', component: () => import('@/pages/admin/MailPage.vue') },
        {
          path: 'field-shortcuts',
          name: 'admin-field-shortcuts',
          component: () => import('@/pages/admin/FieldShortcutsPage.vue'),
        },
        {
          path: 'field-shortcuts/new',
          name: 'admin-field-shortcut-new',
          redirect: { name: 'admin-field-shortcuts' },
        },
        {
          path: 'field-shortcuts/:shortcutUID',
          name: 'admin-field-shortcut-edit',
          component: () => import('@/pages/admin/FieldShortcutEditPage.vue'),
          meta: { nav: 'admin-field-shortcuts', wide: true },
        },
        {
          path: 'workflow-plugins',
          name: 'admin-workflow-plugins',
          component: () => import('@/pages/admin/WorkflowPluginsPage.vue'),
        },
        {
          path: 'workflow-plugins/builtin/:type',
          name: 'admin-workflow-builtin',
          component: () => import('@/pages/admin/WorkflowPluginPage.vue'),
          meta: { nav: 'admin-workflow-plugins', wide: true },
        },
        {
          path: 'workflow-plugins/:pluginID',
          name: 'admin-workflow-plugin',
          component: () => import('@/pages/admin/WorkflowPluginPage.vue'),
          meta: { nav: 'admin-workflow-plugins', wide: true },
        },
        {
          path: 'hub/workflow-plugins',
          name: 'admin-hub-workflow-plugins',
          component: () => import('@/pages/admin/HubCatalogPage.vue'),
          meta: { nav: 'admin-workflow-plugins', hubKind: 'workflow_plugin', wide: true },
        },
        {
          path: 'hub/field-shortcuts',
          name: 'admin-hub-field-shortcuts',
          component: () => import('@/pages/admin/HubCatalogPage.vue'),
          meta: { nav: 'admin-field-shortcuts', hubKind: 'field_shortcut', wide: true },
        },
      ],
    },
    { path: '/login', name: 'login', component: () => import('@/pages/AuthPage.vue'), meta: { guest: true } },
    { path: '/register', name: 'register', component: () => import('@/pages/AuthPage.vue'), meta: { guest: true } },
    { path: '/setup', name: 'setup', component: () => import('@/pages/SetupPage.vue'), meta: { public: true } },
    { path: '/:pathMatch(.*)*', redirect: '/' },
  ],
})

/** Only redirects to the paths of this site after signing in. */
export function safeRedirect(redirect: unknown): string {
  return typeof redirect === 'string' && redirect.startsWith('/') && !redirect.startsWith('//') ? redirect : '/'
}

export const navigationPending = ref(false)
let pendingNavigation: RouteLocationNormalized | null = null

/** Downloads route components without mounting them or requesting page data. */
export function preloadRoute(to: RouteLocationRaw): Promise<void> {
  return loadRouteLocation(router.resolve(to)).then(() => undefined, () => undefined)
}

router.beforeEach(async (to) => {
  pendingNavigation = to
  navigationPending.value = true
  // Overlap route downloads with the initial profile request.
  void preloadRoute(to)
  if (to.meta.public) return true
  const auth = useAuthStore()
  const user = await auth.ensureLoaded().catch(() => null)
  if (to.meta.guest) return user ? safeRedirect(to.query.redirect) : true
  if (!user) return { name: 'login', query: to.fullPath === '/' ? {} : { redirect: to.fullPath } }
  if (to.matched.some((r) => r.meta.admin) && !user.isAdmin) return { name: 'home' }
  return true
})

function finishNavigation(to: RouteLocationNormalized) {
  if (pendingNavigation !== to) return
  pendingNavigation = null
  navigationPending.value = false
}

router.afterEach(finishNavigation)
router.onError((_error, to) => finishNavigation(to))

onUnauthorized(() => {
  const auth = useAuthStore()
  // Requests in flight when signing out also get 401, they should not add the redirect of the previous user.
  if (!auth.user) return
  const route = router.currentRoute.value
  auth.clear()
  if (!route.meta.guest && !route.meta.public) router.replace({ name: 'login', query: route.fullPath === '/' ? {} : { redirect: route.fullPath } })
})

export default router
