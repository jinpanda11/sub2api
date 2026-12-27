import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import AnimationPreview from '../AnimationPreview.vue'
import IntelligenceTargetsDialog from '../IntelligenceTargetsDialog.vue'
import type { IntelligenceProbeTarget } from '@/api/admin/intelligence'

const mocks = vi.hoisted(() => ({
  artifact: vi.fn(),
  getSettings: vi.fn(),
  updateSettings: vi.fn(),
  createTarget: vi.fn(),
  updateTarget: vi.fn(),
  deleteTarget: vi.fn(),
  runTarget: vi.fn(),
  groupsList: vi.fn(),
  showSuccess: vi.fn(),
  showError: vi.fn(),
}))

vi.mock('@/api/admin/intelligence', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/api/admin/intelligence')>()),
  intelligenceAPI: {
    artifact: mocks.artifact,
    getSettings: mocks.getSettings,
    updateSettings: mocks.updateSettings,
    createTarget: mocks.createTarget,
    updateTarget: mocks.updateTarget,
    deleteTarget: mocks.deleteTarget,
    runTarget: mocks.runTarget,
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

vi.mock('vue-i18n', async (importOriginal) => ({
  ...(await importOriginal<typeof import('vue-i18n')>()),
  useI18n: () => ({
    t: (key: string, params?: Record<string, unknown>) => (params ? `${key}:${JSON.stringify(params)}` : key),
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

beforeEach(() => {
  vi.resetAllMocks()
  mocks.groupsList.mockResolvedValue([
    { id: 5, name: 'Codex - 0.08', platform: 'openai', status: 'active' },
  ])
  mocks.getSettings.mockResolvedValue({
    audit_base_url: '',
    effective_audit_base_url: 'https://site.example.com',
    site_url: 'https://site.example.com',
    chanshui_base_url: 'https://chanshui.cc',
  })
})

describe('intelligence review regressions', () => {
  // Server tokens are now "<userID>.<exp>.<sig>"; the component still parses
  // token.split('.')[0] as the expiry, so a token bound to user 7 looks
  // expired immediately and triggers an immediate refresh -> srcdoc fallback.
  // EXPECTED TO FAIL until renderTokenExpiryMs reads parts[1].
  it('keeps the render URL for a valid user-bound 3-segment token', async () => {
    vi.useFakeTimers()
    try {
      const nowSec = Math.floor(Date.now() / 1000)
      const renderUrl = `/api/v1/intelligence/artifacts/8/render?token=7.${nowSec + 1800}.sig`
      const artifact = {
        id: 8,
        run_id: 9,
        target_id: 1,
        html: '<!DOCTYPE html><html><body><svg></svg></body></html>',
        html_bytes: 60,
        has_svg: true,
        has_animation: true,
        created_at: '2026-12-26T05:10:00Z',
        render_url: renderUrl,
      }
      mocks.artifact.mockResolvedValue(artifact)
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
      await vi.advanceTimersByTimeAsync(0)
      await flushPromises()
      await vi.advanceTimersByTimeAsync(0)
      await flushPromises()

      const iframe = view.get('iframe')
      expect(iframe.attributes('src')).toBe(renderUrl)
      expect(iframe.attributes('srcdoc')).toBeUndefined()
      expect(mocks.artifact).toHaveBeenCalledTimes(1)
      view.unmount()
    } finally {
      vi.useRealTimers()
    }
  })

  it('shows the rejected audit callback URL hint with the reason', async () => {
    mocks.getSettings.mockResolvedValue({
      audit_base_url: 'http://bad.example',
      effective_audit_base_url: 'https://site.example.com',
      site_url: 'https://site.example.com',
      chanshui_base_url: 'https://chanshui.cc',
      audit_base_url_rejected: true,
      audit_base_url_reject_reason: '审计回调地址需使用 HTTPS',
    })
    const view = mount(IntelligenceTargetsDialog, {
      props: { show: true, targets: [target] },
      global: {
        stubs: {
          BaseDialog: {
            props: ['show', 'title'],
            template: '<div v-if="show" class="dialog-stub"><slot /><slot name="footer" /></div>',
          },
          Icon: { template: '<span class="icon" />' },
        },
      },
    })
    await flushPromises()
    const hint = view.get('[data-testid="intelligence-settings-audit-base-url-rejected"]')
    expect(hint.text()).toContain('admin.intelligence.settings.auditBaseUrlRejected')
    expect(hint.text()).toContain('审计回调地址需使用 HTTPS')
    view.unmount()
  })
})
