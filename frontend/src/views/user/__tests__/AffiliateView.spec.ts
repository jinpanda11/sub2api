import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import AffiliateView from '../AffiliateView.vue'

const { copyToClipboard, getAffiliateDetail } = vi.hoisted(() => ({
  copyToClipboard: vi.fn(),
  getAffiliateDetail: vi.fn(),
}))

vi.mock('@/api/user', () => ({
  default: {
    getAffiliateDetail,
    transferAffiliateQuota: vi.fn(),
  },
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError: vi.fn(),
    showSuccess: vi.fn(),
  }),
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({
    refreshUser: vi.fn(),
  }),
}))

vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({ copyToClipboard }),
}))

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => key,
    }),
  }
})

describe('AffiliateView', () => {
  const affiliateCode = 'affiliate-code-that-is-long-enough-to-overflow-a-mobile-viewport'

  beforeEach(() => {
    vi.clearAllMocks()
    copyToClipboard.mockResolvedValue(true)
    getAffiliateDetail.mockResolvedValue({
      user_id: 1,
      aff_code: affiliateCode,
      inviter_id: null,
      aff_count: 0,
      aff_level2_count: 0,
      aff_quota: 0,
      aff_debt_quota: 0,
      aff_frozen_quota: 0,
      aff_history_quota: 0,
      aff_clawed_back_quota: 0,
      effective_rebate_rate_percent: 10,
      effective_rebate_rate_level2_percent: 0,
      invitees: [],
      level2_invitees: [],
    })
  })

  it('stacks long values and copy controls on mobile while retaining desktop rows', async () => {
    const wrapper = mount(AffiliateView, {
      global: {
        stubs: {
          AppLayout: { template: '<main><slot /></main>' },
          Icon: true,
        },
      },
    })

    await flushPromises()

    const values = wrapper.findAll('code')
    expect(values).toHaveLength(2)
    for (const value of values) {
      expect(value.classes()).toEqual(expect.arrayContaining([
        'min-w-0',
        'break-all',
        'sm:flex-1',
        'sm:truncate',
      ]))
      expect(Array.from(value.element.parentElement?.classList ?? [])).toEqual(expect.arrayContaining([
        'flex-col',
        'items-stretch',
        'sm:flex-row',
        'sm:items-center',
      ]))
    }

    const copyButtons = wrapper.findAll('button').filter((button) =>
      ['affiliate.copyCode', 'affiliate.copyLink'].includes(button.text()),
    )
    expect(copyButtons).toHaveLength(2)
    for (const button of copyButtons) {
      expect(button.classes()).toEqual(expect.arrayContaining([
        'w-full',
        'sm:w-auto',
        'sm:shrink-0',
      ]))
    }

    await copyButtons[0].trigger('click')
    await copyButtons[1].trigger('click')
    await flushPromises()

    expect(copyToClipboard).toHaveBeenNthCalledWith(1, affiliateCode, 'affiliate.codeCopied')
    expect(copyToClipboard).toHaveBeenNthCalledWith(
      2,
      `${window.location.origin}/register?aff=${encodeURIComponent(affiliateCode)}`,
      'affiliate.linkCopied',
    )
  })

  it('shows level 1 and level 2 invitees with gross, clawed back, and net rebates', async () => {
    getAffiliateDetail.mockResolvedValue({
      user_id: 1,
      aff_code: affiliateCode,
      inviter_id: null,
      aff_count: 1,
      aff_level2_count: 1,
      aff_quota: 8,
      aff_debt_quota: 0,
      aff_frozen_quota: 0,
      aff_history_quota: 10,
      aff_clawed_back_quota: 2,
      effective_rebate_rate_percent: 10,
      effective_rebate_rate_level2_percent: 5,
      invitees: [
        {
          user_id: 2,
          email: 'direct@example.com',
          username: 'direct',
          created_at: '2026-12-01T08:00:00Z',
          gross_rebate: 8,
          clawed_back_rebate: 2,
          total_rebate: 6,
        },
      ],
      level2_invitees: [
        {
          user_id: 3,
          email: 'indirect@example.com',
          username: 'indirect',
          created_at: '2026-12-02T08:00:00Z',
          gross_rebate: 2,
          clawed_back_rebate: 0,
          total_rebate: 2,
        },
      ],
    })

    const wrapper = mount(AffiliateView, {
      global: {
        stubs: {
          AppLayout: { template: '<main><slot /></main>' },
          Icon: true,
        },
      },
    })
    await flushPromises()

    const level1 = wrapper.get('[data-test="affiliate-invitees-level1"]')
    expect(level1.text()).toContain('direct@example.com')
    expect(level1.text()).toContain('$8.00')
    expect(level1.text()).toContain('$2.00')
    expect(level1.text()).toContain('$6.00')

    const level2 = wrapper.get('[data-test="affiliate-invitees-level2"]')
    expect(level2.text()).toContain('indirect@example.com')
    expect(level2.text()).toContain('$2.00')

    expect(wrapper.find('[data-test="affiliate-debt-card"]').exists()).toBe(false)
    const transferButton = wrapper.findAll('button').find((button) =>
      button.text().includes('affiliate.transfer.button'),
    )
    expect(transferButton?.attributes('disabled')).toBeUndefined()
  })

  it('shows the debt warning and disables transfer when there is debt to offset', async () => {
    getAffiliateDetail.mockResolvedValue({
      user_id: 1,
      aff_code: affiliateCode,
      inviter_id: null,
      aff_count: 0,
      aff_level2_count: 0,
      aff_quota: 0,
      aff_debt_quota: 3.5,
      aff_frozen_quota: 0,
      aff_history_quota: 5,
      aff_clawed_back_quota: 8.5,
      effective_rebate_rate_percent: 10,
      effective_rebate_rate_level2_percent: 0,
      invitees: [],
      level2_invitees: [],
    })

    const wrapper = mount(AffiliateView, {
      global: {
        stubs: {
          AppLayout: { template: '<main><slot /></main>' },
          Icon: true,
        },
      },
    })
    await flushPromises()

    expect(wrapper.find('[data-test="affiliate-debt-card"]').exists()).toBe(true)
    expect(wrapper.find('[data-test="affiliate-debt-card"]').text()).toContain('$3.50')
    expect(wrapper.find('[data-test="affiliate-debt-hint"]').exists()).toBe(true)

    const transferButton = wrapper.findAll('button').find((button) =>
      button.text().includes('affiliate.transfer.button'),
    )
    expect(transferButton?.attributes('disabled')).toBeDefined()
  })
})
