import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'

import IntelligenceStatusView from '../IntelligenceStatusView.vue'
import type { IntelligenceStatusResponse } from '@/api/admin/intelligence'

const mocks = vi.hoisted(() => ({
  status: vi.fn(),
  runTarget: vi.fn(),
  createTarget: vi.fn(),
  updateTarget: vi.fn(),
  deleteTarget: vi.fn(),
  artifact: vi.fn(),
  showSuccess: vi.fn(),
  showError: vi.fn(),
  groupsList: vi.fn(),
  runs: vi.fn(),
  authState: { isAdmin: true },
}))

vi.mock('@/api/admin/intelligence', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/api/admin/intelligence')>()),
  intelligenceAPI: {
    status: mocks.status,
    runTarget: mocks.runTarget,
    createTarget: mocks.createTarget,
    updateTarget: mocks.updateTarget,
    deleteTarget: mocks.deleteTarget,
    artifact: mocks.artifact,
    runs: mocks.runs,
  },
}))

vi.mock('@/api/admin/groups', () => {
  const groupsAPI = { getAllIncludingInactive: mocks.groupsList }
  return { groupsAPI, default: groupsAPI }
})

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showSuccess: mocks.showSuccess,
    showError: mocks.showError,
  }),
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({
    get isAdmin() {
      return mocks.authState.isAdmin
    },
  }),
}))

vi.mock('vue-i18n', async (importOriginal) => ({
  ...(await importOriginal<typeof import('vue-i18n')>()),
  useI18n: () => ({
    t: (key: string) => key,
    locale: { value: 'zh' },
  }),
}))

function statusFixture(overrides: Partial<IntelligenceStatusResponse> = {}): IntelligenceStatusResponse {
  const now = '2026-12-26T05:25:00Z'
  return {
    updated_at: now,
    chanshui_base_url: 'https://chanshui.cc',
    gateway_base_url: 'https://sub2api.example',
    gateway_configured: true,
    items: [
      {
        target: {
          id: 1,
          group_id: 5,
          group_name: 'Codex - 0.08【不降 | 混】',
          group_platform: 'openai',
          model: 'gpt-6.3-astra',
          enabled: true,
          interval_seconds: 600,
          animation_enabled: true,
          animation_interval_seconds: 3600,
          audit_enabled: true,
          audit_interval_seconds: 86400,
          audit_sections: ['iq', 'fingerprint'],
          audit_protocol: 'auto',
          audit_timeout_seconds: 360,
          baseline_iq_score: 90,
          last_probe_at: '2026-12-26T05:17:00Z',
          last_animation_at: null,
          last_audit_at: null,
        },
        probe: {
          total: 50,
          passed: 50,
          recent_rate: 1,
          day_total: 144,
          day_passed: 143,
          day_rate: 143 / 144,
          effective_rate: 143 / 144,
          state: 'stable',
          score: 85.2,
          avg_first_token_ms: 4100,
          p95_duration_ms: 14400,
          slowest_avg_ms: 15000,
          cache_rate_24h: 0.5,
          cache_requests_24h: 100,
          latest_question: '小明有 3 个盒子，每个盒子里有 5 个红球和 2 个蓝球。他从中取出 4 个红球后，还剩多少个球？',
          runs: [
            {
              id: 1,
              outcome: 'pass',
              first_token_ms: 4100,
              duration_ms: 14000,
              created_at: '2026-12-26T05:17:00Z',
            },
          ],
        },
        animation: null,
        animation_run: null,
        audit: {
          baseline_iq_score: 90,
          latest: {
            id: 3,
            target_id: 1,
            group_id: 5,
            model: 'gpt-6.3-astra',
            audit_id: 'audit-3',
            status: 'done',
            iq_score: 92,
            iq_complete: true,
            fingerprint_top_model: 'gpt-6.3-astra',
            fingerprint_state: 'match',
            fingerprint_prob: 0.99,
            total_score: 88,
            integrity_score: 95,
            integrity_coverage: 100,
            scoring_version: 'v11',
            decision_status: 'normal',
            decision_reason: 'IQ 92，基线 90.0',
            error_message: '',
            probes: [{ id: 'iq', name: 'IQ', status: 'done', ms: 1200 }],
            created_at: '2026-12-26T05:00:00Z',
          },
          job: {
            id: 4,
            target_id: 1,
            group_id: 5,
            model: 'gpt-6.3-astra',
            service_url: 'https://chanshui.cc',
            audit_id: 'audit-3',
            poll_url: '/api/v1/audits/audit-3',
            status: 'done',
            error_message: '',
            expires_at: 1999999999,
            created_at: '2026-12-26T04:58:00Z',
            updated_at: '2026-12-26T05:00:00Z',
          },
        },
      },
    ],
    ...overrides,
  }
}

function mountView() {
  return mount(IntelligenceStatusView, {
    global: {
      stubs: {
        AppLayout: { template: '<div><slot /></div>' },
        BaseDialog: {
          props: ['show', 'title'],
          template: '<div v-if="show" class="base-dialog"><slot /><slot name="footer" /></div>',
        },
        IntelligenceTargetsDialog: {
          props: ['show', 'targets', 'initialEditId'],
          template: '<div data-testid="targets-dialog" :data-show="String(show)" />',
        },
      },
    },
  })
}

beforeEach(() => {
  vi.resetAllMocks()
  mocks.status.mockResolvedValue(statusFixture())
  mocks.runTarget.mockResolvedValue(undefined)
  mocks.authState.isAdmin = true
  mocks.runs.mockResolvedValue([
    {
      id: 1,
      target_id: 1,
      kind: 'reasoning',
      question_id: '1:q01',
      question_prompt: '小明有 3 个盒子，每个盒子里有 5 个红球和 2 个蓝球。他从中取出 4 个红球后，还剩多少个球？',
      outcome: 'pass',
      error_kind: '',
      error_message: '',
      expected_answer: '17',
      answer_text: '17',
      raw_response: '最终答案：17',
      first_token_ms: 900,
      duration_ms: 4200,
      created_at: '2026-12-26T05:17:00Z',
    },
  ])
  mocks.groupsList.mockResolvedValue([
    { id: 5, name: 'Codex - 0.08', platform: 'openai', status: 'active' },
  ])
  mocks.artifact.mockResolvedValue({
    id: 8,
    run_id: 9,
    target_id: 1,
    html: '<!DOCTYPE html><html><body><svg></svg></body></html>',
    html_bytes: 50,
    has_svg: true,
    has_animation: true,
    created_at: '2026-12-26T05:10:00Z',
  })
})

describe('IntelligenceStatusView', () => {
  it('renders the header, rules, status card and standard audit snapshot', async () => {
    const view = mountView()
    await flushPromises()

    expect(mocks.status).toHaveBeenCalledTimes(1)
    expect(view.text()).toContain('admin.intelligence.title')
    expect(view.text()).toContain('admin.intelligence.rules.howTitle')
    expect(view.text()).toContain('admin.intelligence.rules.animationTitle')
    expect(view.text()).toContain('admin.intelligence.chanshuiService')
    const card = view.get('[data-testid="intelligence-card-1"]')
    expect(card.text()).toContain('Codex - 0.08【不降 | 混】')
    expect(card.text()).toContain('gpt-6.3-astra')
    expect(card.text()).toContain('100%')
    expect(card.get('[data-testid="intelligence-score"]').text()).toBe('85.2')
    expect(card.text()).toContain('admin.intelligence.states.stable')
    expect(card.text()).toContain('admin.intelligence.card.auditIQ')
    expect(card.text()).toContain('admin.intelligence.card.auditBaseline')
    expect(card.text()).toContain('admin.intelligence.fingerprintStates.match')
    expect(card.text()).toContain('admin.intelligence.decisions.normal')
    expect(view.find('[data-testid="targets-dialog"]').attributes('data-show')).toBe('false')
  })

  it('opens the targets dialog and the audit detail dialog', async () => {
    const view = mountView()
    await flushPromises()

    await view.get('[data-testid="intelligence-settings-button"]').trigger('click')
    expect(view.find('[data-testid="targets-dialog"]').attributes('data-show')).toBe('true')

    const detailButton = view.findAll('button').find((btn) => btn.text().includes('admin.intelligence.card.auditDetail'))
    expect(detailButton).toBeTruthy()
    await detailButton!.trigger('click')
    await flushPromises()
    expect(view.get('.base-dialog').text()).toContain('gpt-6.3-astra')
    expect(view.get('.base-dialog').text()).toContain('audit-3')
  })

  it('refreshes status on refresh and queues manual audit runs', async () => {
    const view = mountView()
    await flushPromises()

    await view.get('[data-testid="intelligence-refresh-button"]').trigger('click')
    await flushPromises()
    expect(mocks.status).toHaveBeenCalledTimes(2)

    const auditButton = view.findAll('button').find((btn) => btn.text().includes('admin.intelligence.card.auditRun'))
    expect(auditButton).toBeTruthy()
    await auditButton!.trigger('click')
    await flushPromises()
    expect(mocks.runTarget).toHaveBeenCalledWith(1, 'audit')
    expect(mocks.showSuccess).toHaveBeenCalledWith('admin.intelligence.form.runQueued')
  })

  it('shows the empty state with add-target action', async () => {
    mocks.status.mockResolvedValue(statusFixture({ items: [] }))
    const view = mountView()
    await flushPromises()
    expect(view.text()).toContain('admin.intelligence.emptyTitle')
    expect(view.text()).toContain('admin.intelligence.emptyHint')
    const addButton = view.findAll('button').find((btn) => btn.text().includes('admin.intelligence.addTarget'))
    expect(addButton).toBeTruthy()
    await addButton!.trigger('click')
    expect(view.find('[data-testid="targets-dialog"]').attributes('data-show')).toBe('true')
  })

  it('warns when gateway base URL is not configured and shows error state', async () => {
    mocks.status.mockResolvedValue(statusFixture({ gateway_configured: false, gateway_base_url: '' }))
    const view = mountView()
    await flushPromises()
    expect(view.text()).toContain('admin.intelligence.gatewayNotConfigured')

    mocks.status.mockRejectedValueOnce({ message: 'boom' })
    view.unmount()
    const errorView = mountView()
    await flushPromises()
    expect(errorView.text()).toContain('boom')
  })

  it('hides empty internal service URLs in the header', async () => {
    mocks.status.mockResolvedValue(statusFixture({ chanshui_base_url: '', gateway_configured: true }))
    const view = mountView()
    await flushPromises()
    expect(view.text()).not.toContain('admin.intelligence.chanshuiService')
    expect(view.text()).not.toContain('admin.intelligence.gatewayNotConfigured')
  })

  it('queues a refresh requested while a load is already in flight', async () => {
    let resolveFirst!: (value: IntelligenceStatusResponse) => void
    mocks.status.mockImplementationOnce(() => new Promise<IntelligenceStatusResponse>((resolve) => {
      resolveFirst = resolve
    }))
    mocks.status.mockResolvedValueOnce(statusFixture())
    const view = mountView()
    await Promise.resolve()
    expect(mocks.status).toHaveBeenCalledTimes(1)

    const refreshButton = view.get('[data-testid="intelligence-refresh-button"]')
    await refreshButton.trigger('click')
    expect(mocks.status).toHaveBeenCalledTimes(1)
    resolveFirst(statusFixture())
    await flushPromises()
    expect(mocks.status).toHaveBeenCalledTimes(2)
  })

  it('shows read-only intelligence to non-admin users and lets them inspect questions and answers', async () => {
    mocks.authState.isAdmin = false
    const view = mountView()
    await flushPromises()

    expect(view.find('[data-testid="intelligence-settings-button"]').exists()).toBe(false)
    expect(view.text()).not.toContain('admin.intelligence.chanshuiService')
    expect(view.text()).not.toContain('admin.intelligence.gatewayNotConfigured')
    const card = view.get('[data-testid="intelligence-card-1"]')
    expect(card.find('button[aria-label="admin.intelligence.form.edit"]').exists()).toBe(false)
    expect(card.findAll('button').some((b) => b.text().includes('admin.intelligence.card.auditRun'))).toBe(false)
    expect(card.text()).toContain('admin.intelligence.card.latestQuestion')

    await card.get('[data-testid="intelligence-view-runs"]').trigger('click')
    await flushPromises()
    expect(mocks.runs).toHaveBeenCalledWith(1, 'reasoning', 50)
    expect(view.get('.base-dialog').text()).toContain('小明有 3 个盒子')
    expect(view.get('.base-dialog').text()).toContain('17')
  })

  it('hides gateway warnings from non-admin users even when the gateway is not configured', async () => {
    mocks.authState.isAdmin = false
    mocks.status.mockResolvedValue(statusFixture({ gateway_configured: false, chanshui_base_url: 'https://chanshui.cc' }))
    const view = mountView()
    await flushPromises()
    expect(view.text()).not.toContain('admin.intelligence.chanshuiService')
    expect(view.text()).not.toContain('admin.intelligence.gatewayNotConfigured')
  })
})
