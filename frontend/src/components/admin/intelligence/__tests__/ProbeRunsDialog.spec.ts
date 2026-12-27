import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import ProbeRunsDialog from '../ProbeRunsDialog.vue'
import type { IntelligenceProbeTarget } from '@/api/admin/intelligence'

const mocks = vi.hoisted(() => ({
  detections: vi.fn(),
  runs: vi.fn(),
}))

vi.mock('@/api/admin/intelligence', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/api/admin/intelligence')>()),
  intelligenceAPI: {
    detections: mocks.detections,
    runs: mocks.runs,
  },
}))

vi.mock('vue-i18n', async (importOriginal) => ({
  ...(await importOriginal<typeof import('vue-i18n')>()),
  useI18n: () => ({
    t: (key: string) => key,
    locale: { value: 'zh' },
  }),
}))

const target: IntelligenceProbeTarget = {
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
  last_probe_at: null,
  last_animation_at: null,
  last_audit_at: null,
}

function mountDialog() {
  return mount(ProbeRunsDialog, {
    props: { show: true, target },
    global: {
      stubs: {
        BaseDialog: {
          props: ['show', 'title'],
          template: '<div v-if="show" class="base-dialog"><slot /></div>',
        },
      },
    },
  })
}

beforeEach(() => {
  vi.resetAllMocks()
  mocks.detections.mockResolvedValue([
    {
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
  ])
  mocks.runs.mockResolvedValue([])
})

describe('ProbeRunsDialog', () => {
  it('lists detection rounds with the answered tally and expands per-question details', async () => {
    mocks.runs.mockImplementation((_targetID: number, _kind?: string, _limit?: number, detectionId?: number) =>
      Promise.resolve(
        detectionId === 12
          ? [
              {
                id: 101,
                target_id: 1,
                kind: 'reasoning',
                question_id: '12:1:Q1',
                question_prompt: '题目一',
                outcome: 'pass',
                error_kind: '',
                error_message: '',
                expected_answer: '17',
                answer_text: '17',
                raw_response: '最终答案：17',
                first_token_ms: 900,
                duration_ms: 4200,
                detection_id: 12,
                created_at: '2026-12-26T05:10:05Z',
              },
              {
                id: 102,
                target_id: 1,
                kind: 'reasoning',
                question_id: '12:2:Q2',
                question_prompt: '题目二',
                outcome: 'error',
                error_kind: 'timeout',
                error_message: '探测请求超时',
                expected_answer: '7.5',
                answer_text: '',
                raw_response: '',
                first_token_ms: null,
                duration_ms: 120000,
                detection_id: 12,
                created_at: '2026-12-26T05:11:05Z',
              },
            ]
          : []
      )
    )
    const view = mountDialog()
    await flushPromises()

    const cards = view.findAll('[data-testid="detection-card"]')
    expect(cards.length).toBe(1)
    expect(view.get('[data-testid="detection-tally"]').text()).toContain('admin.intelligence.runs.detectionTally')
    // Details are lazy: only fetched after expanding.
    expect(mocks.runs).not.toHaveBeenCalledWith(1, 'reasoning', 50, 12)

    await view.get('[data-testid="detection-toggle"]').trigger('click')
    await flushPromises()
    expect(mocks.runs).toHaveBeenCalledWith(1, 'reasoning', 50, 12)
    expect(view.get('[data-testid="detection-details"]').text()).toContain('题目一')
    expect(view.get('[data-testid="detection-details"]').text()).toContain('admin.intelligence.outcomes.error')

    // Collapsing again clears the detail payload.
    await view.get('[data-testid="detection-toggle"]').trigger('click')
    await flushPromises()
    expect(view.find('[data-testid="detection-details"]').exists()).toBe(false)
  })

  it('falls back to the legacy flat list when no detection rounds exist', async () => {
    mocks.detections.mockResolvedValue([])
    mocks.runs.mockResolvedValue([
      {
        id: 1,
        target_id: 1,
        kind: 'reasoning',
        question_id: '1:q01',
        question_prompt: '小明有 3 个盒子',
        outcome: 'pass',
        error_kind: '',
        error_message: '',
        expected_answer: '17',
        answer_text: '17',
        raw_response: '',
        first_token_ms: 900,
        duration_ms: 4200,
        created_at: '2026-12-26T05:17:00Z',
      },
    ])
    const view = mountDialog()
    await flushPromises()
    expect(view.findAll('[data-testid="detection-card"]').length).toBe(0)
    expect(view.text()).toContain('小明有 3 个盒子')
  })
})
