import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import UserApiKeysModal from '../UserApiKeysModal.vue'
import type { AdminUser } from '@/types'

const { getKeys, updateApiKeyGroup, showWarning } = vi.hoisted(() => ({
  getKeys: vi.fn(),
  updateApiKeyGroup: vi.fn(),
  showWarning: vi.fn(),
}))
vi.mock('@/api/admin', () => ({
  adminAPI: {
    users: { getUserApiKeys: getKeys },
    groups: { getAll: vi.fn().mockResolvedValue([]) },
    apiKeys: { updateApiKeyGroup },
  },
}))
vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showError: vi.fn(), showSuccess: vi.fn(), showWarning }),
}))
vi.mock('@/utils/format', () => ({ formatDateTime: (value: string) => value }))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
enableAutoUnmount(afterEach)
beforeEach(() => {
  getKeys.mockReset()
  updateApiKeyGroup.mockReset()
  showWarning.mockReset()
  vi.spyOn(console, 'error').mockImplementation(() => {})
})
afterEach(() => vi.restoreAllMocks())
function deferred() {
  let resolve!: (value: unknown) => void
  let reject!: (error: Error) => void
  const promise = new Promise((res, rej) => { resolve = res; reject = rej })
  return { promise, resolve, reject }
}
const user = (id: number) => ({ id, email: `user${id}@example.com`, username: `user${id}` }) as AdminUser
const keys = (id: number, name: string) => ({ items: [{ id, name, key: 'sk-example-key-value-for-tests', status: 'active', created_at: '2026-09-20', group_id: null }] })
const smartKeys = (id: number, name: string) => ({
  items: [{
    id,
    name,
    key: 'sk-example-key-value-for-tests',
    status: 'active',
    created_at: '2026-09-20',
    group_id: 1,
    smart_routing_enabled: true,
    route_group_ids: [1, 2],
    route_mode: 'smart',
    group: { id: 1, name: 'Primary group', platform: 'anthropic' },
  }],
})
async function open() {
  const wrapper = mount(UserApiKeysModal, {
    props: { show: false, user: user(1) },
    global: { stubs: {
      BaseDialog: { props: ['show'], template: '<div v-if="show"><slot /></div>' },
      GroupBadge: true, GroupOptionItem: true,
    } },
  })
  await wrapper.setProps({ show: true })
  return wrapper
}
async function switchUser(wrapper: Awaited<ReturnType<typeof open>>) {
  await wrapper.setProps({ show: false })
  await wrapper.setProps({ show: true, user: user(2) })
}

describe('user API key loading', () => {
  it('does not display the previous user keys when the next load fails', async () => {
    getKeys.mockResolvedValueOnce(keys(1, 'first-user-key')).mockRejectedValueOnce(new Error('unavailable'))
    const wrapper = await open(); await flushPromises()
    expect(wrapper.text()).toContain('first-user-key')
    await switchUser(wrapper); await flushPromises()
    expect(wrapper.text()).toContain('user2@example.com')
    expect(wrapper.text()).not.toContain('first-user-key')
  })

  it('does not replace current keys with a late previous response', async () => {
    const old = deferred()
    getKeys.mockReturnValueOnce(old.promise).mockResolvedValueOnce(keys(2, 'current-user-key'))
    const wrapper = await open()
    await switchUser(wrapper); await flushPromises()
    old.resolve(keys(1, 'old-user-key')); await flushPromises()
    expect(wrapper.text()).toContain('current-user-key')
    expect(wrapper.text()).not.toContain('old-user-key')
  })

  it('keeps the current request loading when an obsolete request fails', async () => {
    const old = deferred(); const current = deferred()
    getKeys.mockReturnValueOnce(old.promise).mockReturnValueOnce(current.promise)
    const wrapper = await open()
    await switchUser(wrapper)
    old.reject(new Error('obsolete')); await flushPromises()
    expect(wrapper.find('.animate-spin').exists()).toBe(true)
    current.resolve(keys(2, 'current-user-key')); await flushPromises()
    expect(wrapper.text()).toContain('current-user-key')
    expect(wrapper.find('.animate-spin').exists()).toBe(false)
  })

  it('loads keys when the selected user changes while the dialog is open', async () => {
    getKeys.mockResolvedValueOnce(keys(1, 'first-user-key')).mockResolvedValueOnce(keys(2, 'second-user-key'))
    const wrapper = await open(); await flushPromises()
    await wrapper.setProps({ user: user(2) }); await flushPromises()
    expect(getKeys).toHaveBeenLastCalledWith(2)
    expect(wrapper.text()).toContain('second-user-key')
    expect(wrapper.text()).not.toContain('first-user-key')
  })
})

describe('user API key routing labels', () => {
  it('shows a smart routing badge with the backup count', async () => {
    getKeys.mockResolvedValueOnce(smartKeys(1, 'smart-key'))
    const wrapper = await open(); await flushPromises()

    const badge = wrapper.get('[data-test="admin-key-smart-routing-badge"]')
    expect(badge.text()).toBe('keys.smartRoutingLabel +1')
    expect(wrapper.find('[data-test="admin-key-single-routing-badge"]').exists()).toBe(false)
  })

  it('falls back to group_ids when route_group_ids is missing', async () => {
    const smart = smartKeys(1, 'compat-key').items[0] as Record<string, unknown>
    delete smart.route_group_ids
    smart.group_ids = [1, 2, 3]
    getKeys.mockResolvedValueOnce({ items: [smart] })
    const wrapper = await open(); await flushPromises()

    expect(wrapper.get('[data-test="admin-key-smart-routing-badge"]').text()).toBe('keys.smartRoutingLabel +2')
  })

  it('labels single-group keys and keeps quick group switching enabled', async () => {
    getKeys.mockResolvedValueOnce({
      ...keys(1, 'single-key'),
      items: [{ ...keys(1, 'single-key').items[0], group_id: 1, group: { id: 1, name: 'Only group', platform: 'openai' } }],
    })
    const wrapper = await open(); await flushPromises()

    expect(wrapper.get('[data-test="admin-key-single-routing-badge"]').text()).toBe('keys.smartRoutingStatusSingle')
    const trigger = wrapper.get('[data-test="admin-key-group-trigger"]')
    expect(trigger.attributes('disabled')).toBeUndefined()
  })

  it('blocks quick group changes for smart routing keys', async () => {
    getKeys.mockResolvedValueOnce(smartKeys(1, 'smart-key'))
    const wrapper = await open(); await flushPromises()

    const trigger = wrapper.get('[data-test="admin-key-group-trigger"]')
    expect(trigger.attributes('disabled')).toBeDefined()
    expect(trigger.attributes('title')).toBe('keys.smartRoutingQuickGroupDisabled')
  })
})
