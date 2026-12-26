import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import IntelligenceTargetsDialog from '../IntelligenceTargetsDialog.vue'
import type { IntelligenceProbeTarget } from '@/api/admin/intelligence'

const mocks = vi.hoisted(() => ({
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
    t: (key: string) => key,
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

function mountDialog(overrides: Record<string, unknown> = {}) {
  return mount(IntelligenceTargetsDialog, {
    props: {
      show: true,
      targets: [target],
      ...overrides,
    },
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
}

beforeEach(() => {
  vi.resetAllMocks()
  mocks.groupsList.mockResolvedValue([
    { id: 5, name: 'Codex - 0.08', platform: 'openai', status: 'active' },
    { id: 6, name: 'Claude Group', platform: 'anthropic', status: 'active' },
  ])
  mocks.createTarget.mockResolvedValue({ ...target, id: 2 })
  mocks.updateTarget.mockResolvedValue(target)
  mocks.deleteTarget.mockResolvedValue(undefined)
  mocks.runTarget.mockResolvedValue(undefined)
})

describe('IntelligenceTargetsDialog', () => {
  it('loads groups and creates a target with defaults', async () => {
    const view = mountDialog()
    await flushPromises()
    expect(mocks.groupsList).toHaveBeenCalledTimes(1)

    await view.get('[data-testid="intelligence-add-target"]').trigger('click')
    await view.get('[data-testid="intelligence-form-group"]').setValue('6')
    await view.get('[data-testid="intelligence-form-model"]').setValue(' claude-opus-4-6 ')
    await view.get('[data-testid="intelligence-form-baseline"]').setValue('88.5')
    await view.get('[data-testid="intelligence-target-form"]').trigger('submit')
    await flushPromises()

    expect(mocks.createTarget).toHaveBeenCalledWith(expect.objectContaining({
      group_id: 6,
      model: 'claude-opus-4-6',
      enabled: true,
      interval_seconds: 600,
      animation_enabled: true,
      animation_interval_seconds: 3600,
      audit_enabled: true,
      audit_interval_seconds: 86400,
      audit_sections: ['iq', 'fingerprint'],
      audit_protocol: 'auto',
      audit_timeout_seconds: 360,
      baseline_iq_score: 88.5
    }))
    expect(view.emitted('refresh')).toBeTruthy()
    expect(mocks.showSuccess).toHaveBeenCalledWith('admin.intelligence.form.created')
  })

  it('edits an existing target and clears the baseline when emptied', async () => {
    const view = mountDialog()
    await flushPromises()
    const editButton = view.findAll('button').find((b) => b.text() === 'admin.intelligence.form.edit')!
    await editButton.trigger('click')
    await flushPromises()
    expect((view.get('[data-testid="intelligence-form-model"]').element as HTMLInputElement).value).toBe('gpt-6.3-astra')
    expect((view.get('[data-testid="intelligence-form-baseline"]').element as HTMLInputElement).value).toBe('90')
    await view.get('[data-testid="intelligence-form-baseline"]').setValue('')
    await view.get('[data-testid="intelligence-target-form"]').trigger('submit')
    await flushPromises()
    expect(mocks.updateTarget).toHaveBeenCalledWith(1, expect.objectContaining({
      model: 'gpt-6.3-astra',
      clear_baseline: true
    }))
    expect(view.emitted('refresh')).toBeTruthy()
  })

  it('queues manual probe, animation and audit runs', async () => {
    const view = mountDialog()
    await flushPromises()
    for (const [labelKey, kind] of [
      ['admin.intelligence.form.runProbe', 'probe'],
      ['admin.intelligence.form.runAnimation', 'animation'],
      ['admin.intelligence.form.runAudit', 'audit']
    ] as const) {
      const btn = view.findAll('button').find((b) => b.text() === labelKey)!
      await btn.trigger('click')
      await flushPromises()
      expect(mocks.runTarget).toHaveBeenLastCalledWith(1, kind)
    }
    expect(mocks.showSuccess).toHaveBeenCalledWith('admin.intelligence.form.runQueued')
  })

  it('requires a second click to delete a target', async () => {
    const view = mountDialog()
    await flushPromises()
    const deleteButton = view.findAll('button').find((b) => b.text() === 'admin.intelligence.form.delete')!
    await deleteButton.trigger('click')
    expect(mocks.deleteTarget).not.toHaveBeenCalled()
    const confirmButton = view.findAll('button').find((b) => b.text() === 'common.confirm')!
    await confirmButton.trigger('click')
    await flushPromises()
    expect(mocks.deleteTarget).toHaveBeenCalledWith(1)
    expect(view.emitted('refresh')).toBeTruthy()
  })
})
