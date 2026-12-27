import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import IntelligenceStatusCard from '../IntelligenceStatusCard.vue'
import ProbeTrendStrip from '../ProbeTrendStrip.vue'
import SpeedTrendSparkline from '../SpeedTrendSparkline.vue'
import AnimationPreview from '../AnimationPreview.vue'
import type { IntelligenceStatusItem } from '@/api/admin/intelligence'

const mocks = vi.hoisted(() => ({
  artifact: vi.fn(),
}))

vi.mock('@/api/admin/intelligence', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/api/admin/intelligence')>()),
  intelligenceAPI: {
    artifact: mocks.artifact,
  },
}))

vi.mock('vue-i18n', async (importOriginal) => ({
  ...(await importOriginal<typeof import('vue-i18n')>()),
  useI18n: () => ({
    t: (key: string, params?: Record<string, unknown>) => (params ? `${key}:${JSON.stringify(params)}` : key),
    locale: { value: 'zh' },
  }),
}))

function fixture(): IntelligenceStatusItem {
  const errorRun = { id: 1, outcome: 'error' as const, error_kind: 'timeout', error_message: '探测请求超时', first_token_ms: null, duration_ms: 0, created_at: '2026-12-26T05:00:00Z' }
  const slowRun = { id: 2, outcome: 'pass' as const, first_token_ms: 12000, duration_ms: 35000, created_at: '2026-12-26T05:05:00Z' }
  const fastRun = { id: 3, outcome: 'pass' as const, first_token_ms: 900, duration_ms: 4000, created_at: '2026-12-26T05:10:00Z' }
  return {
    target: {
      id: 1,
      group_id: 5,
      group_name: 'Codex - 0.08',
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
      last_probe_at: '2026-12-26T05:10:00Z',
      last_animation_at: null,
      last_audit_at: null,
    },
    probe: {
      total: 3,
      passed: 2,
      recent_rate: 2 / 3,
      day_total: 10,
      day_passed: 9,
      day_rate: 0.9,
      effective_rate: 2 / 3,
      state: 'observing',
      score: 72.4,
      avg_first_token_ms: 6450,
      p95_duration_ms: 35000,
      slowest_avg_ms: 35000,
      cache_rate_24h: 0.5,
      cache_requests_24h: 20,
      latest_question: '小明有 3 个盒子，还剩多少个球？',
      runs: [errorRun, slowRun, fastRun],
      latest_detection: {
        id: 12,
        target_id: 1,
        group_id: 5,
        kind: 'reasoning',
        seed: 7,
        question_count: 50,
        correct_count: 42,
        wrong_count: 6,
        error_count: 2,
        duration_ms: 96000,
        created_at: '2026-12-26T05:10:00Z',
        completed_at: '2026-12-26T05:11:36Z',
      },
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
        iq_score: 78,
        iq_complete: true,
        fingerprint_top_model: 'gpt-6.3-astra',
        fingerprint_state: 'mismatch',
        fingerprint_prob: 0.99,
        total_score: 70,
        integrity_score: 95,
        integrity_coverage: 100,
        scoring_version: 'v11',
        decision_status: 'watered',
        decision_reason: '模型指纹指向其他模型',
        error_message: '',
        probes: [{ id: 'fingerprint', name: 'Fingerprint', status: 'done' }],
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
  }
}

beforeEach(() => {
  vi.resetAllMocks()
  mocks.artifact.mockResolvedValue({
    id: 8,
    run_id: 9,
    target_id: 1,
    html: '<!DOCTYPE html><html><body><svg><animate/></svg></body></html>',
    html_bytes: 60,
    has_svg: true,
    has_animation: true,
    created_at: '2026-12-26T05:10:00Z',
  })
})

describe('IntelligenceStatusCard', () => {
  it('renders probe metrics, trends, state and audit badges', async () => {
    const view = mount(IntelligenceStatusCard, {
      props: { item: fixture() },
      global: {
        stubs: {
          Icon: { template: '<span class="icon" />' },
          AnimationPreview: { template: '<div class="animation-stub" />' },
        },
      },
    })
    expect(view.text()).toContain('Codex - 0.08')
    expect(view.text()).toContain('gpt-6.3-astra')
    expect(view.get('[data-testid="intelligence-recent-rate"]').text()).toBe('66.7%')
    const latest = view.get('[data-testid="intelligence-latest-detection"]')
    expect(latest.text()).toContain('admin.intelligence.card.latestDetection')
    expect(view.get('[data-testid="intelligence-score"]').text()).toBe('72.4')
    expect(view.text()).toContain('admin.intelligence.states.observing')
    expect(view.text()).toContain('admin.intelligence.card.recentPassed:{"total":3,"passed":2}')
    expect(view.text()).toContain('admin.intelligence.card.dayRate:{"rate":"90.0%"}')
    expect(view.text()).toContain('admin.intelligence.card.auditIQ:{"score":78}')
    expect(view.text()).toContain('admin.intelligence.card.auditBaseline:{"score":"90"}')
    expect(view.text()).toContain('admin.intelligence.fingerprintStates.mismatch')
    expect(view.text()).toContain('admin.intelligence.decisions.watered')
    expect(view.text()).toContain('admin.intelligence.card.auditIntegrityValue:{"score":95,"coverage":"100"}')
    expect(view.text()).toContain('admin.intelligence.card.latestQuestion')
    expect(view.findAll('.rounded-full.h-\\[5px\\]')).toHaveLength(3)
    await view.get('[data-testid="intelligence-view-runs"]').trigger('click')
    expect(view.emitted('view-runs')?.[0]?.[0]).toMatchObject({ id: 1 })
  })

  it('hides management actions for read-only viewers', () => {
    const view = mount(IntelligenceStatusCard, {
      props: { item: fixture(), canManage: false },
      global: {
        stubs: {
          Icon: { template: '<span class="icon" />' },
          AnimationPreview: { template: '<div class="animation-stub" />' },
        },
      },
    })
    expect(view.find('button[aria-label="admin.intelligence.form.edit"]').exists()).toBe(false)
    expect(view.findAll('button').some((b) => b.text().includes('admin.intelligence.card.auditRun'))).toBe(false)
    expect(view.find('[data-testid="intelligence-view-runs"]').exists()).toBe(true)
  })

  it('defaults to read-only when canManage is not provided', () => {
    const view = mount(IntelligenceStatusCard, {
      props: { item: fixture() },
      global: {
        stubs: {
          Icon: { template: '<span class="icon" />' },
          AnimationPreview: { template: '<div class="animation-stub" />' },
        },
      },
    })
    expect(view.find('button[aria-label="admin.intelligence.form.edit"]').exists()).toBe(false)
    expect(view.findAll('button').some((b) => b.text().includes('admin.intelligence.card.auditRun'))).toBe(false)
  })

  it('hides the audit run action when the target or audit is disabled', () => {
    const disabledTarget = fixture()
    disabledTarget.target.enabled = false
    const disabledTargetView = mount(IntelligenceStatusCard, {
      props: { item: disabledTarget, canManage: true },
      global: {
        stubs: {
          Icon: { template: '<span class="icon" />' },
          AnimationPreview: { template: '<div class="animation-stub" />' },
        },
      },
    })
    expect(disabledTargetView.findAll('button').some((b) => b.text().includes('admin.intelligence.card.auditRun'))).toBe(false)

    const disabledAudit = fixture()
    disabledAudit.target.audit_enabled = false
    const disabledAuditView = mount(IntelligenceStatusCard, {
      props: { item: disabledAudit, canManage: true },
      global: {
        stubs: {
          Icon: { template: '<span class="icon" />' },
          AnimationPreview: { template: '<div class="animation-stub" />' },
        },
      },
    })
    expect(disabledAuditView.findAll('button').some((b) => b.text().includes('admin.intelligence.card.auditRun'))).toBe(false)
  })

  it('shows request_error when five failures and pending audit state', async () => {
    const item = fixture()
    item.probe.state = 'request_error'
    item.audit = {
      baseline_iq_score: null,
      latest: null,
      job: { ...item.audit!.job!, status: 'running', audit_id: '' },
    }
    const view = mount(IntelligenceStatusCard, {
      props: { item, canManage: true },
      global: {
        stubs: {
          Icon: { template: '<span class="icon" />' },
          AnimationPreview: { template: '<div class="animation-stub" />' },
        },
      },
    })
    expect(view.text()).toContain('admin.intelligence.states.request_error')
    expect(view.text()).toContain('admin.intelligence.card.auditPending')
    await view.findAll('button').find((b) => b.text().includes('cog') || b.attributes('aria-label') === 'admin.intelligence.form.edit')!.trigger('click')
    expect(view.emitted('edit')?.[0]?.[0]).toMatchObject({ id: 1 })
    const runButton = view.findAll('button').find((b) => b.text().includes('admin.intelligence.card.auditRun'))!
    await runButton.trigger('click')
    expect(view.emitted('run')?.[0]).toEqual(['audit'])
  })
})

describe('ProbeTrendStrip', () => {
  it('renders one dot per run with outcome colors', () => {
    const runs = fixture().probe.runs
    const view = mount(ProbeTrendStrip, {
      props: { runs },
      global: { plugins: [] },
    })
    const dots = view.findAll('span.inline-block')
    expect(dots).toHaveLength(3)
    expect(dots[0].classes()).toContain('bg-amber-400')
    expect(dots[1].classes()).toContain('bg-emerald-500')
    expect(dots[0].attributes('title')).toContain('探测请求超时')
    expect(dots[1].attributes('title')).toContain('35.0s')
  })

  it('exposes an accessible per-run description instead of a generic image label', () => {
    const runs = fixture().probe.runs
    const view = mount(ProbeTrendStrip, {
      props: { runs },
      global: { plugins: [] },
    })
    expect(view.find('[role="img"]').exists()).toBe(false)
    const items = view.findAll('ul.sr-only li')
    expect(items).toHaveLength(3)
    expect(items[0].text()).toContain('admin.intelligence.outcomes.error')
    expect(items[0].text()).toContain('探测请求超时')
    expect(items[1].text()).toContain('admin.intelligence.outcomes.pass')
    expect(items[1].text()).toContain('35.0s')
    expect(items[2].text()).toContain('4.0s')
  })
})

describe('SpeedTrendSparkline', () => {
  it('renders completed points, yellow slow dots and gaps', () => {
    const baseRuns = fixture().probe.runs
    const runs = [baseRuns[1], baseRuns[0], baseRuns[2]]
    const view = mount(SpeedTrendSparkline, {
      props: { runs, avgFirstTokenMs: 6450, p95DurationMs: 35000 },
    })
    const circles = view.findAll('circle')
    expect(circles).toHaveLength(2)
    expect(circles[0].classes()).toContain('fill-amber-400')
    expect(circles[1].classes()).toContain('fill-blue-500')
    expect(view.findAll('polyline')).toHaveLength(2)
    expect(view.text()).toContain('admin.intelligence.card.firstTokenAvg:{"value":"6.5"}')
    expect(view.text()).toContain('admin.intelligence.card.completionP95:{"value":"35.0"}')
  })

  it('shows placeholder without speed data', () => {
    const view = mount(SpeedTrendSparkline, {
      props: {
        runs: [{ id: 1, outcome: 'error', first_token_ms: null, duration_ms: 0, created_at: '2026-12-26T05:00:00Z' }],
        avgFirstTokenMs: 0,
        p95DurationMs: 0,
      },
    })
    expect(view.text()).toContain('admin.intelligence.card.noSpeedData')
    expect(view.findAll('circle')).toHaveLength(0)
  })
})

describe('AnimationPreview', () => {
  it('loads the artifact and renders it only inside a sandboxed iframe', async () => {
    const meta = {
      id: 8,
      run_id: 9,
      created_at: '2026-12-26T05:10:00Z',
      outcome: 'pass' as const,
      has_svg: true,
      has_animation: true,
    }
    const view = mount(AnimationPreview, {
      props: { meta, model: 'gpt-6.3-astra' },
      global: {
        stubs: {
          BaseDialog: {
            props: ['show', 'title'],
            template: '<div v-if="show" class="dialog-stub"><slot /></div>',
          },
        },
      },
    })
    await flushPromises()
    expect(mocks.artifact).toHaveBeenCalledWith(8)
    const iframe = view.get('iframe')
    expect(iframe.attributes('sandbox')).toBe('allow-scripts')
    expect(iframe.attributes('sandbox')).not.toContain('allow-same-origin')
    expect(iframe.attributes('srcdoc')).toContain('<svg>')

    await view.get('button').trigger('click')
    expect(view.find('.dialog-stub').exists()).toBe(true)
  })

  it('prefers the same-origin render URL over srcdoc', async () => {
    mocks.artifact.mockResolvedValue({
      id: 8,
      run_id: 9,
      target_id: 1,
      html: '<!DOCTYPE html><html><body><svg></svg></body></html>',
      render_url: '/api/v1/intelligence/artifacts/8/render?token=abc',
      html_bytes: 60,
      has_svg: true,
      has_animation: true,
      created_at: '2026-12-26T05:10:00Z',
    })
    const meta = {
      id: 8,
      run_id: 9,
      created_at: '2026-12-26T05:10:00Z',
      outcome: 'pass' as const,
      has_svg: true,
      has_animation: true,
    }
    const view = mount(AnimationPreview, {
      props: { meta, model: 'gpt-6.3-astra' },
      global: {
        stubs: {
          BaseDialog: {
            props: ['show', 'title'],
            template: '<div v-if="show" class="dialog-stub"><slot /></div>',
          },
        },
      },
    })
    await flushPromises()
    const iframe = view.get('iframe')
    expect(iframe.attributes('src')).toBe('/api/v1/intelligence/artifacts/8/render?token=abc')
    expect(iframe.attributes('srcdoc')).toBeUndefined()
    expect(iframe.attributes('sandbox')).toBe('allow-scripts')
    expect(iframe.attributes('referrerpolicy')).toBe('no-referrer')
  })

  it('refreshes the render token when opening the animation dialog', async () => {
    const base = {
      id: 8,
      run_id: 9,
      target_id: 1,
      html: '<!DOCTYPE html><html><body><svg></svg></body></html>',
      html_bytes: 60,
      has_svg: true,
      has_animation: true,
      created_at: '2026-12-26T05:10:00Z',
    }
    mocks.artifact
      .mockResolvedValueOnce({ ...base, render_url: '/api/v1/intelligence/artifacts/8/render?token=old' })
      .mockResolvedValueOnce({ ...base, render_url: '/api/v1/intelligence/artifacts/8/render?token=new' })
    const meta = {
      id: 8,
      run_id: 9,
      created_at: '2026-12-26T05:10:00Z',
      outcome: 'pass' as const,
      has_svg: true,
      has_animation: true,
    }
    const view = mount(AnimationPreview, {
      props: { meta, model: 'gpt-6.3-astra' },
      global: {
        stubs: {
          BaseDialog: {
            props: ['show', 'title'],
            template: '<div v-if="show" class="dialog-stub"><slot /></div>',
          },
        },
      },
    })
    await flushPromises()
    expect(view.get('iframe').attributes('src')).toBe('/api/v1/intelligence/artifacts/8/render?token=old')
    await view.get('button').trigger('click')
    await flushPromises()
    expect(mocks.artifact).toHaveBeenCalledTimes(2)
    expect(view.get('.dialog-stub iframe').attributes('src')).toBe('/api/v1/intelligence/artifacts/8/render?token=new')
  })

  it('refreshes an expired render token and falls back to srcdoc when refresh fails', async () => {
    const base = {
      id: 8,
      run_id: 9,
      target_id: 1,
      html: '<!DOCTYPE html><html><body><svg></svg></body></html>',
      html_bytes: 60,
      has_svg: true,
      has_animation: true,
      created_at: '2026-12-26T05:10:00Z',
    }
    mocks.artifact
      .mockResolvedValueOnce({ ...base, render_url: '/api/v1/intelligence/artifacts/8/render?token=7.1.expired' })
      .mockRejectedValueOnce(new Error('network'))
    const meta = {
      id: 8,
      run_id: 9,
      created_at: '2026-12-26T05:10:00Z',
      outcome: 'pass' as const,
      has_svg: true,
      has_animation: true,
    }
    const view = mount(AnimationPreview, {
      props: { meta, model: 'gpt-6.3-astra' },
      global: {
        stubs: {
          BaseDialog: {
            props: ['show', 'title'],
            template: '<div v-if="show" class="dialog-stub"><slot /></div>',
          },
        },
      },
    })
    await flushPromises()
    await new Promise((resolve) => setTimeout(resolve, 10))
    await flushPromises()
    expect(mocks.artifact).toHaveBeenCalledTimes(2)
    const iframe = view.get('iframe')
    expect(iframe.attributes('src')).toBeUndefined()
    expect(iframe.attributes('srcdoc')).toContain('<svg>')
    view.unmount()
  })

  it('stops auto-refresh and falls back when server time is far ahead of the client clock', async () => {
    const base = {
      id: 8,
      run_id: 9,
      target_id: 1,
      html: '<!DOCTYPE html><html><body><svg></svg></body></html>',
      html_bytes: 60,
      has_svg: true,
      has_animation: true,
      created_at: '2026-12-26T05:10:00Z',
    }
    mocks.artifact
      .mockResolvedValueOnce({ ...base, render_url: '/api/v1/intelligence/artifacts/8/render?token=7.1.first' })
      .mockResolvedValueOnce({ ...base, render_url: '/api/v1/intelligence/artifacts/8/render?token=7.2.second' })
    const meta = {
      id: 8,
      run_id: 9,
      created_at: '2026-12-26T05:10:00Z',
      outcome: 'pass' as const,
      has_svg: true,
      has_animation: true,
    }
    const view = mount(AnimationPreview, {
      props: { meta, model: 'gpt-6.3-astra' },
      global: {
        stubs: {
          BaseDialog: {
            props: ['show', 'title'],
            template: '<div v-if="show" class="dialog-stub"><slot /></div>',
          },
        },
      },
    })
    await flushPromises()
    await new Promise((resolve) => setTimeout(resolve, 10))
    await flushPromises()
    await new Promise((resolve) => setTimeout(resolve, 10))
    await flushPromises()
    expect(mocks.artifact).toHaveBeenCalledTimes(2)
    const iframe = view.get('iframe')
    expect(iframe.attributes('src')).toBeUndefined()
    expect(iframe.attributes('srcdoc')).toContain('<svg>')
    view.unmount()
  })

  it('schedules a refresh at most every 15 minutes for a valid render token', async () => {
    vi.useFakeTimers()
    try {
      const nowSec = Math.floor(Date.now() / 1000)
      const base = {
        id: 8,
        run_id: 9,
        target_id: 1,
        html: '<!DOCTYPE html><html><body><svg></svg></body></html>',
        html_bytes: 60,
        has_svg: true,
        has_animation: true,
        created_at: '2026-12-26T05:10:00Z',
      }
      mocks.artifact
        .mockResolvedValueOnce({ ...base, render_url: `/api/v1/intelligence/artifacts/8/render?token=7.${nowSec + 1800}.first` })
        .mockResolvedValueOnce({ ...base, render_url: `/api/v1/intelligence/artifacts/8/render?token=${nowSec + 1800}.second` })
      const meta = {
        id: 8,
        run_id: 9,
        created_at: '2026-12-26T05:10:00Z',
        outcome: 'pass' as const,
        has_svg: true,
        has_animation: true,
      }
      const view = mount(AnimationPreview, {
        props: { meta, model: 'gpt-6.3-astra' },
        global: {
          stubs: {
            BaseDialog: {
              props: ['show', 'title'],
              template: '<div v-if="show" class="dialog-stub"><slot /></div>',
            },
          },
        },
      })
      await flushPromises()
      expect(mocks.artifact).toHaveBeenCalledTimes(1)
      await vi.advanceTimersByTimeAsync(15 * 60 * 1000)
      await flushPromises()
      expect(mocks.artifact).toHaveBeenCalledTimes(2)
      view.unmount()
    } finally {
      vi.useRealTimers()
    }
  })

  it('retries the artifact request when the render iframe errors', async () => {
    const base = {
      id: 8,
      run_id: 9,
      target_id: 1,
      html: '<!DOCTYPE html><html><body><svg></svg></body></html>',
      html_bytes: 60,
      has_svg: true,
      has_animation: true,
      created_at: '2026-12-26T05:10:00Z',
    }
    mocks.artifact
      .mockResolvedValueOnce({ ...base, render_url: '/api/v1/intelligence/artifacts/8/render?token=old' })
      .mockResolvedValueOnce({ ...base, render_url: '/api/v1/intelligence/artifacts/8/render?token=new' })
    const meta = {
      id: 8,
      run_id: 9,
      created_at: '2026-12-26T05:10:00Z',
      outcome: 'pass' as const,
      has_svg: true,
      has_animation: true,
    }
    const view = mount(AnimationPreview, {
      props: { meta, model: 'gpt-6.3-astra' },
      global: {
        stubs: {
          BaseDialog: {
            props: ['show', 'title'],
            template: '<div v-if="show" class="dialog-stub"><slot /></div>',
          },
        },
      },
    })
    await flushPromises()
    await view.get('iframe').trigger('error')
    await flushPromises()
    expect(mocks.artifact).toHaveBeenCalledTimes(2)
    expect(view.get('iframe').attributes('src')).toBe('/api/v1/intelligence/artifacts/8/render?token=new')
  })

  it('exposes per-run speed data as accessible text', () => {
    const item = fixture()
    const view = mount(SpeedTrendSparkline, {
      props: {
        runs: item.probe.runs,
        avgFirstTokenMs: item.probe.avg_first_token_ms,
        p95DurationMs: item.probe.p95_duration_ms,
      },
    })
    expect(view.get('svg').attributes('aria-hidden')).toBe('true')
    expect(view.findAll('.sr-only li')).toHaveLength(3)
  })

  it('shows a retry action after a load failure without refetching on same meta id updates', async () => {
    mocks.artifact.mockRejectedValueOnce(new Error('network'))
    mocks.artifact.mockResolvedValueOnce({
      id: 8,
      run_id: 9,
      target_id: 1,
      html: '<!DOCTYPE html><html><body><svg></svg></body></html>',
      html_bytes: 60,
      has_svg: true,
      has_animation: true,
      created_at: '2026-12-26T05:10:00Z',
    })
    const meta = {
      id: 8,
      run_id: 9,
      created_at: '2026-12-26T05:10:00Z',
      outcome: 'pass' as const,
      has_svg: true,
      has_animation: true,
    }
    const view = mount(AnimationPreview, {
      props: { meta, model: 'gpt-6.3-astra' },
      global: {
        stubs: {
          BaseDialog: {
            props: ['show', 'title'],
            template: '<div v-if="show" class="dialog-stub"><slot /></div>',
          },
        },
      },
    })
    await flushPromises()
    expect(mocks.artifact).toHaveBeenCalledTimes(1)
    expect(view.text()).toContain('admin.intelligence.card.animationLoadFailed')
    const retryButton = view.get('[data-testid="animation-retry"]')

    await view.setProps({ meta: { ...meta } })
    await flushPromises()
    expect(mocks.artifact).toHaveBeenCalledTimes(1)

    await retryButton.trigger('click')
    await flushPromises()
    expect(mocks.artifact).toHaveBeenCalledTimes(2)
    expect(mocks.artifact).toHaveBeenLastCalledWith(8)
    expect(view.find('[data-testid="animation-retry"]').exists()).toBe(false)
    expect(view.get('iframe').attributes('srcdoc')).toContain('<svg>')
  })

  it('shows a newer animation failure even when an older artifact is still displayed', async () => {
    const meta = {
      id: 8,
      run_id: 9,
      created_at: '2026-12-26T05:00:00Z',
      outcome: 'pass' as const,
      has_svg: true,
      has_animation: true,
    }
    const view = mount(AnimationPreview, {
      props: {
        meta,
        model: 'gpt-6.3-astra',
        lastRun: {
          id: 10,
          outcome: 'error',
          error_kind: 'timeout',
          error_message: '最新动画请求超时',
          first_token_ms: null,
          duration_ms: 240000,
          created_at: '2026-12-26T05:10:00Z',
        },
      },
      global: {
        stubs: {
          BaseDialog: {
            props: ['show', 'title'],
            template: '<div v-if="show" class="dialog-stub"><slot /></div>',
          },
        },
      },
    })
    await flushPromises()
    expect(view.find('iframe').exists()).toBe(true)
    const failure = view.get('[data-testid="animation-latest-failure"]')
    expect(failure.text()).toContain('admin.intelligence.card.animationFailed')
    expect(failure.text()).toContain('最新动画请求超时')

    await view.get('button').trigger('click')
    expect(view.get('[data-testid="animation-dialog-latest-failure"]').text()).toContain('最新动画请求超时')
  })

  it('does not show the stale failure banner when the failure predates the current artifact', async () => {
    const meta = {
      id: 8,
      run_id: 9,
      created_at: '2026-12-26T05:10:00Z',
      outcome: 'pass' as const,
      has_svg: true,
      has_animation: true,
    }
    const view = mount(AnimationPreview, {
      props: {
        meta,
        model: 'gpt-6.3-astra',
        lastRun: {
          id: 10,
          outcome: 'error',
          error_kind: 'timeout',
          error_message: '旧动画请求超时',
          first_token_ms: null,
          duration_ms: 240000,
          created_at: '2026-12-26T05:00:00Z',
        },
      },
      global: {
        stubs: {
          BaseDialog: {
            props: ['show', 'title'],
            template: '<div v-if="show" class="dialog-stub"><slot /></div>',
          },
        },
      },
    })
    await flushPromises()
    expect(view.find('[data-testid="animation-latest-failure"]').exists()).toBe(false)
  })

  it('renders placeholder without a meta record', () => {
    const view = mount(AnimationPreview, {
      props: { meta: null, model: 'gpt-6.3-astra' },
      global: { stubs: { BaseDialog: { template: '<div />' } } },
    })
    expect(view.find('iframe').exists()).toBe(false)
    expect(view.text()).toContain('admin.intelligence.card.animationEmpty')
  })

  it('shows the last animation failure reason instead of a silent empty placeholder', () => {
    const view = mount(AnimationPreview, {
      props: {
        meta: null,
        model: 'gpt-6.3-astra',
        lastRun: {
          id: 9,
          outcome: 'error',
          error_kind: 'timeout',
          error_message: '探测请求超时',
          first_token_ms: null,
          duration_ms: 240000,
          created_at: '2026-12-26T05:10:00Z',
        },
      },
      global: { stubs: { BaseDialog: { template: '<div />' } } },
    })
    expect(view.text()).toContain('admin.intelligence.card.animationFailed')
    expect(view.text()).toContain('探测请求超时')
  })
})
