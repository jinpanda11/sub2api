import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { reactive, ref } from 'vue'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import AppSidebar from '../AppSidebar.vue'
import { useTicketNotificationStore } from '@/stores/ticketNotifications'

const stats = vi.hoisted(() => ({ user: vi.fn(), admin: vi.fn() }))
const apiFactory = vi.hoisted(() => vi.fn())

const app = reactive({
  sidebarCollapsed: false,
  mobileOpen: false,
  sidebarScrollTop: 0,
  backendModeEnabled: false,
  siteName: 'SIGNAL',
  siteLogo: '',
  siteVersion: '1.0.0',
  publicSettingsLoaded: true,
  cachedPublicSettings: {} as Record<string, unknown>,
  toggleSidebar: vi.fn(),
  setMobileOpen: vi.fn(),
})
const auth = reactive({
  isAdmin: true,
  isSimpleMode: false,
  isAuthenticated: true,
  user: { id: 1, role: 'admin' } as { id: number; role: string } | null,
})

vi.mock('@/api/tickets', () => ({ ticketsAPI: apiFactory }))
vi.mock('@/stores/app', () => ({ useAppStore: () => app }))
vi.mock('@/stores', async () => {
  const { useTicketNotificationStore } = await import('@/stores/ticketNotifications')
  return {
    useAppStore: () => app,
    useAuthStore: () => auth,
    useOnboardingStore: () => ({ isCurrentStep: () => false, nextStep: vi.fn() }),
    useAdminSettingsStore: () => ({ customMenuItems: [], fetch: vi.fn(), opsMonitoringEnabled: false, paymentEnabled: false }),
    useTicketNotificationStore,
  }
})
vi.mock('@/composables/useBatchImageAccess', () => ({
  useBatchImageAccess: () => ({ canUseBatchImage: ref(false), refreshBatchImageAccess: vi.fn() })
}))
vi.mock('@/components/common/VersionBadge.vue', () => ({ default: { template: '<span />' } }))

const paths = [
  '/admin/dashboard', '/admin/tickets', '/tickets', '/keys', '/dashboard',
  '/admin/tickets/42', '/:pathMatch(.*)*'
]

let wrapper: VueWrapper | undefined

async function renderAdminSidebar(path = '/admin/tickets') {
  const pinia = createPinia()
  setActivePinia(pinia)
  vi.stubGlobal('matchMedia', () => ({ matches: false }))

  const router = createRouter({
    history: createMemoryHistory(),
    routes: [...new Set(paths)].map((path) => ({ path, component: { template: '<div />' } }))
  })
  await router.push(path)
  await router.isReady()

  wrapper = mount(AppSidebar, {
    global: {
      plugins: [
        pinia,
        router,
        createI18n({ legacy: false, locale: 'en', missingWarn: false, fallbackWarn: false, messages: { en: {} } })
      ],
    }
  })
  await flushPromises()
  return useTicketNotificationStore()
}

const linkFor = (href: string) =>
  wrapper!.findAll('a').find((link) => link.attributes('href') === href)

beforeEach(() => {
  localStorage.clear()
  vi.resetAllMocks()
  vi.spyOn(console, 'error').mockImplementation(() => {})
  auth.isAdmin = true
  auth.isSimpleMode = false
  auth.isAuthenticated = true
  auth.user = { id: 1, role: 'admin' }
  app.cachedPublicSettings = {}
  apiFactory.mockImplementation((admin: boolean) => ({ stats: admin ? stats.admin : stats.user }))
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('sidebar ticket badge', () => {
  it('shows the unread count next to the admin ticket link and the personal ticket link', async () => {
    stats.user.mockResolvedValue({ unread: 2, total: 6 })
    stats.admin.mockResolvedValue({ unread: 4, total: 9 })
    const store = await renderAdminSidebar()
    await store.fetchAll(true, true)
    await flushPromises()

    expect(linkFor('/admin/tickets')?.text()).toContain('4')
    expect(linkFor('/tickets')?.text()).toContain('2')
    expect(linkFor('/admin/tickets')?.find('.sidebar-badge').text()).toBe('4')
    expect(linkFor('/tickets')?.find('.sidebar-badge').text()).toBe('2')
  })

  it('keeps the entry clean when nothing is pending', async () => {
    stats.user.mockResolvedValue({ unread: 0, total: 6 })
    stats.admin.mockResolvedValue({ unread: 0, total: 9 })
    const store = await renderAdminSidebar()
    await store.fetchAll(true, true)
    await flushPromises()

    const text = linkFor('/admin/tickets')?.text() ?? ''
    expect(text).not.toContain('!')
    expect(text).not.toMatch(/[0-9]/)
    expect(linkFor('/admin/tickets')?.find('.sidebar-badge').exists()).toBe(false)
    expect(linkFor('/tickets')?.find('.sidebar-badge').exists()).toBe(false)
  })

  it('shows a warning instead of zero when the count cannot be loaded', async () => {
    stats.user.mockRejectedValue(new Error('offline'))
    stats.admin.mockRejectedValue(new Error('offline'))
    const store = await renderAdminSidebar()
    await store.fetchAll(true, true)
    await flushPromises()

    expect(linkFor('/admin/tickets')?.text()).toContain('!')
    expect(linkFor('/admin/tickets')?.find('.sidebar-badge-warning').exists()).toBe(true)
    expect(linkFor('/tickets')?.text()).toContain('!')
  })

  it('keeps a nested ticket page highlighted', async () => {
    stats.user.mockResolvedValue({ unread: 0, total: 0 })
    stats.admin.mockResolvedValue({ unread: 0, total: 0 })
    const store = await renderAdminSidebar('/admin/tickets/42')
    await store.fetchAll(true, true)
    await flushPromises()

    expect(linkFor('/admin/tickets')?.classes()).toContain('sidebar-link-active')
  })
})
