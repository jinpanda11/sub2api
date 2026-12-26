import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import CanvasView from '@/views/CanvasView.vue'
import type { ApiKey, Group } from '@/types'

const {
  listKeys,
  createKey,
  updateKey,
  getAvailableGroups,
  showSuccess,
  fetchPublicSettings,
  appState,
  authState
} = vi.hoisted(() => ({
  listKeys: vi.fn(),
  createKey: vi.fn(),
  updateKey: vi.fn(),
  getAvailableGroups: vi.fn(),
  showSuccess: vi.fn(),
  fetchPublicSettings: vi.fn(),
  appState: {
    publicSettingsLoaded: true,
    cachedPublicSettings: { canvas_url: '/canvas' } as { canvas_url?: string } | null,
    showSuccess: vi.fn(),
    fetchPublicSettings: vi.fn()
  },
  authState: { isAdmin: false as boolean }
}))

vi.mock('@/api/keys', () => ({
  keysAPI: { list: listKeys, create: createKey, update: updateKey }
}))

vi.mock('@/api/groups', () => ({
  userGroupsAPI: { getAvailable: getAvailableGroups }
}))

vi.mock('@/stores', () => ({
  useAppStore: () => appState,
  useAuthStore: () => authState
}))

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, string>) => (params ? `${key}:${JSON.stringify(params)}` : key)
    })
  }
})

function response(status: number, headers: Record<string, string> = {}): Response {
  const normalized = Object.fromEntries(Object.entries(headers).map(([key, value]) => [key.toLowerCase(), value]))
  return {
    status,
    headers: { get: (name: string) => normalized[name.toLowerCase()] ?? null }
  } as unknown as Response
}

function canvasKey(overrides: Partial<ApiKey> = {}): ApiKey {
  return {
    id: 7,
    user_id: 1,
    key: 'sk-smart',
    name: 'Infinite Canvas',
    group_id: 1,
    smart_routing_enabled: true,
    route_group_ids: [1, 2],
    status: 'active',
    ip_whitelist: [],
    ip_blacklist: [],
    last_used_at: null,
    last_used_ip: null,
    quota: 0,
    quota_used: 0,
    expires_at: null,
    created_at: '2026-12-25T00:00:00Z',
    updated_at: '2026-12-25T00:00:00Z',
    current_concurrency: 0,
    rate_limit_5h: 0,
    rate_limit_1d: 0,
    rate_limit_7d: 0,
    usage_5h: 0,
    usage_1d: 0,
    usage_7d: 0,
    window_5h_start: null,
    window_1d_start: null,
    window_7d_start: null,
    reset_5h_at: null,
    reset_1d_at: null,
    reset_7d_at: null,
    ...overrides
  }
}

function mountView() {
  return mount(CanvasView, {
    global: {
      stubs: {
        AppLayout: { template: '<div><slot /></div>' },
        Icon: true,
        RouterLink: { template: '<a><slot /></a>' }
      }
    }
  })
}

describe('CanvasView', () => {
  const fetchMock = vi.fn()

  beforeEach(() => {
    listKeys.mockReset()
    createKey.mockReset()
    updateKey.mockReset()
    getAvailableGroups.mockReset()
    showSuccess.mockReset()
    fetchPublicSettings.mockReset()
    fetchMock.mockReset()
    localStorage.clear()
    appState.publicSettingsLoaded = true
    appState.cachedPublicSettings = { canvas_url: '/canvas' }
    appState.showSuccess = showSuccess
    appState.fetchPublicSettings = fetchPublicSettings
    authState.isAdmin = false
    vi.stubGlobal('fetch', fetchMock)
  })

  it('reuses an existing Infinite Canvas key and configures the iframe automatically', async () => {
    fetchMock.mockResolvedValue(response(200))
    listKeys.mockResolvedValue({ items: [canvasKey()], total: 1 })
    getAvailableGroups.mockResolvedValue([
      { id: 1, subscription_type: 'standard' },
      { id: 2, subscription_type: 'standard' }
    ] as Group[])

    const wrapper = mountView()
    await flushPromises()

    expect(listKeys).toHaveBeenCalledWith(1, 100, {
      search: 'Infinite Canvas',
      sort_by: 'created_at',
      sort_order: 'desc'
    })
    const iframe = wrapper.get('iframe')
    expect(iframe.attributes('src')).toBe(`${window.location.origin}/canvas/`)

    const iframeEl = iframe.element as HTMLIFrameElement
    const postMessage = vi.fn()
    Object.defineProperty(iframeEl, 'contentWindow', { configurable: true, value: { postMessage } })

    window.dispatchEvent(new MessageEvent('message', {
      data: { type: 'sub2api:ready' },
      origin: window.location.origin,
      source: iframeEl.contentWindow
    }))
    await flushPromises()

    expect(postMessage).toHaveBeenCalledWith(
      {
        type: 'sub2api:configure',
        baseUrl: window.location.origin,
        apiKey: 'sk-smart',
        keyId: 7,
        keyName: 'Infinite Canvas'
      },
      window.location.origin
    )
    expect(createKey).not.toHaveBeenCalled()
    expect(updateKey).not.toHaveBeenCalled()
  })

  it('asks for confirmation and creates a smart-routing key with subscription groups first', async () => {
    fetchMock.mockResolvedValue(response(200))
    listKeys.mockResolvedValue({ items: [], total: 0 })
    const groups = [
      { id: 2, subscription_type: 'standard' },
      { id: 1, subscription_type: 'subscription' },
      { id: 1, subscription_type: 'subscription' },
      { id: 0, subscription_type: 'standard' }
    ] as Group[]
    getAvailableGroups.mockResolvedValue(groups)
    createKey.mockResolvedValue(canvasKey({ id: 9, key: 'sk-new', status: 'active' }))

    const wrapper = mountView()
    await flushPromises()

    expect(wrapper.get('[data-testid="canvas-confirm"]').text()).toContain('canvas.notConfiguredTitle')
    await wrapper.get('[data-testid="canvas-confirm-submit"]').trigger('click')
    await flushPromises()

    expect(createKey).toHaveBeenCalledTimes(1)
    const args = createKey.mock.calls[0]!
    expect(args[0]).toBe('Infinite Canvas')
    expect(args[1]).toBe(1)
    expect(args[8]).toEqual({ smart_routing_enabled: true, route_group_ids: [1, 2] })
    expect(showSuccess).toHaveBeenCalledWith('canvas.keyCreated')
    expect(wrapper.get('iframe').attributes('src')).toBe(`${window.location.origin}/canvas/`)
  })

  it('repairs a stale Infinite Canvas key route order before configuring the canvas', async () => {
    fetchMock.mockResolvedValue(response(200))
    listKeys.mockResolvedValue({
      items: [canvasKey({ id: 7, group_id: 1, smart_routing_enabled: false, route_group_ids: [] })],
      total: 1
    })
    getAvailableGroups.mockResolvedValue([
      { id: 1, subscription_type: 'standard' },
      { id: 2, subscription_type: 'subscription' },
      { id: 3, subscription_type: 'standard' }
    ] as Group[])
    updateKey.mockResolvedValue(canvasKey({
      id: 7,
      key: 'sk-smart',
      group_id: 2,
      smart_routing_enabled: true,
      route_group_ids: [2, 1, 3]
    }))

    const wrapper = mountView()
    await flushPromises()

    expect(updateKey).toHaveBeenCalledWith(7, {
      group_id: 2,
      smart_routing_enabled: true,
      route_group_ids: [2, 1, 3]
    })
    expect(createKey).not.toHaveBeenCalled()
    expect(wrapper.get('iframe').attributes('src')).toBe(`${window.location.origin}/canvas/`)
  })

  it('shows the not-installed state when /canvas/ is missing', async () => {
    fetchMock.mockResolvedValue(response(404, { 'X-Infinite-Canvas-Status': 'not-installed' }))

    const wrapper = mountView()
    await flushPromises()

    expect(wrapper.get('[data-testid="canvas-not-installed"]').exists()).toBe(true)
    expect(listKeys).not.toHaveBeenCalled()
  })

  it('shows a manage-key error when the existing canvas key is unavailable', async () => {
    fetchMock.mockResolvedValue(response(200))
    listKeys.mockResolvedValue({ items: [canvasKey({ status: 'inactive' })], total: 1 })

    const wrapper = mountView()
    await flushPromises()

    expect(wrapper.get('[data-testid="canvas-error-message"]').text()).toBe('canvas.keyUnavailable')
    expect(wrapper.get('[data-testid="canvas-error"]').text()).toContain('canvas.manageKeys')
  })

  it('shows the disabled state when canvas_url is off', async () => {
    appState.cachedPublicSettings = { canvas_url: '' }

    const wrapper = mountView()
    await flushPromises()

    expect(wrapper.get('[data-testid="canvas-disabled"]').exists()).toBe(true)
    expect(fetchMock).not.toHaveBeenCalled()
    expect(listKeys).not.toHaveBeenCalled()
  })

  it('reports no bindable groups when creating the canvas key', async () => {
    fetchMock.mockResolvedValue(response(200))
    listKeys.mockResolvedValue({ items: [], total: 0 })
    getAvailableGroups.mockResolvedValue([])

    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-testid="canvas-confirm-submit"]').trigger('click')
    await flushPromises()

    expect(createKey).not.toHaveBeenCalled()
    expect(wrapper.get('[data-testid="canvas-error-message"]').text()).toBe('canvas.noGroups')
  })

  it('shows a configure error when the canvas bridge rejects the configuration', async () => {
    fetchMock.mockResolvedValue(response(200))
    listKeys.mockResolvedValue({ items: [canvasKey()], total: 1 })

    const wrapper = mountView()
    await flushPromises()
    const iframeEl = wrapper.get('iframe').element as HTMLIFrameElement
    const postMessage = vi.fn()
    Object.defineProperty(iframeEl, 'contentWindow', { configurable: true, value: { postMessage } })

    window.dispatchEvent(new MessageEvent('message', {
      data: { type: 'sub2api:error', message: 'model list failed' },
      origin: window.location.origin,
      source: iframeEl.contentWindow
    }))
    await flushPromises()

    expect(wrapper.get('[data-testid="canvas-error-message"]').text()).toContain('canvas.configureFailed')
    expect(wrapper.get('[data-testid="canvas-error-message"]').text()).toContain('model list failed')
    expect(wrapper.find('iframe').exists()).toBe(false)
  })
})
