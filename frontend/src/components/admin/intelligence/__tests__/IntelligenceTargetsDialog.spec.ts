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
  getSettings: vi.fn(),
  updateSettings: vi.fn(),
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
    getSettings: mocks.getSettings,
    updateSettings: mocks.updateSettings,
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
    { id: 7, name: 'Inactive Group', platform: 'openai', status: 'inactive' },
  ])
  mocks.createTarget.mockResolvedValue({ ...target, id: 2 })
  mocks.updateTarget.mockResolvedValue(target)
  mocks.deleteTarget.mockResolvedValue(undefined)
  mocks.runTarget.mockResolvedValue(undefined)
  mocks.getSettings.mockResolvedValue({
    audit_base_url: '',
    effective_audit_base_url: 'https://site.example.com',
    site_url: 'https://site.example.com',
    chanshui_base_url: 'https://chanshui.cc',
  })
  mocks.updateSettings.mockImplementation(async (payload: { audit_base_url: string }) => ({
    audit_base_url: payload.audit_base_url.replace(/\/+$/, ''),
    effective_audit_base_url: payload.audit_base_url || 'https://site.example.com',
    site_url: 'https://site.example.com',
    chanshui_base_url: 'https://chanshui.cc',
  }))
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

  it('clears the old baseline when the model changes', async () => {
    const view = mountDialog()
    await flushPromises()
    const editButton = view.findAll('button').find((b) => b.text() === 'admin.intelligence.form.edit')!
    await editButton.trigger('click')
    await flushPromises()
    await view.get('[data-testid="intelligence-form-model"]').setValue('claude-opus-4-6')
    await view.get('[data-testid="intelligence-target-form"]').trigger('submit')
    await flushPromises()
    const payload = mocks.updateTarget.mock.calls[0]?.[1] as Record<string, unknown>
    expect(payload.model).toBe('claude-opus-4-6')
    expect(payload.clear_baseline).toBe(true)
    expect(payload).not.toHaveProperty('baseline_iq_score')
  })

  it('loads and saves the dedicated audit callback URL without touching the site URL', async () => {
    const view = mountDialog()
    await flushPromises()
    expect(mocks.getSettings).toHaveBeenCalledTimes(1)
    expect(view.get('[data-testid="intelligence-audit-settings"]').text()).toContain('admin.intelligence.settings.chanshuiService')
    const input = view.get('[data-testid="intelligence-settings-audit-base-url"]')
    expect(input.attributes('placeholder')).toBe('https://site.example.com')
    await input.setValue('https://audit.example.com/')
    await view.get('[data-testid="intelligence-settings-save"]').trigger('click')
    await flushPromises()
    expect(mocks.updateSettings).toHaveBeenCalledWith({ audit_base_url: 'https://audit.example.com/' })
    expect(mocks.showSuccess).toHaveBeenCalledWith('admin.intelligence.settings.saved')
    expect(view.emitted('refresh')).toBeTruthy()
  })

  it('clears the audit callback URL when emptied', async () => {
    mocks.getSettings.mockResolvedValueOnce({
      audit_base_url: 'https://site.example.com',
      effective_audit_base_url: 'https://site.example.com',
      site_url: 'https://site.example.com',
      chanshui_base_url: 'https://chanshui.cc',
    })
    const view = mountDialog()
    await flushPromises()
    await view.get('[data-testid="intelligence-settings-audit-base-url"]').setValue('')
    await view.get('[data-testid="intelligence-settings-save"]').trigger('click')
    await flushPromises()
    expect(mocks.updateSettings).toHaveBeenCalledWith({ audit_base_url: '' })
  })

  it('does not overwrite user input when settings finish loading later', async () => {
    let resolveSettings!: (value: Record<string, unknown>) => void
    mocks.getSettings.mockImplementationOnce(() => new Promise((resolve) => {
      resolveSettings = resolve
    }))
    const view = mountDialog()
    await Promise.resolve()
    await view.get('[data-testid="intelligence-settings-audit-base-url"]').setValue('https://site.example.com/audit')
    resolveSettings({
      audit_base_url: 'https://site.example.com',
      effective_audit_base_url: 'https://site.example.com',
      site_url: 'https://site.example.com',
      chanshui_base_url: 'https://chanshui.cc',
    })
    await flushPromises()
    expect((view.get('[data-testid="intelligence-settings-audit-base-url"]').element as HTMLInputElement).value).toBe('https://site.example.com/audit')
  })

  it('does not let a stale settings load overwrite a successful save', async () => {
    let resolveSettings!: (value: Record<string, unknown>) => void
    mocks.getSettings.mockImplementationOnce(() => new Promise((resolve) => {
      resolveSettings = resolve
    }))
    const view = mountDialog()
    await Promise.resolve()
    await view.get('[data-testid="intelligence-settings-audit-base-url"]').setValue('https://site.example.com/audit')
    await view.get('[data-testid="intelligence-settings-save"]').trigger('click')
    await flushPromises()
    expect(mocks.updateSettings).toHaveBeenCalledWith({ audit_base_url: 'https://site.example.com/audit' })
    resolveSettings({
      audit_base_url: '',
      effective_audit_base_url: 'https://site.example.com',
      site_url: 'https://site.example.com',
      chanshui_base_url: 'https://chanshui.cc',
    })
    await flushPromises()
    expect((view.get('[data-testid="intelligence-settings-audit-base-url"]').element as HTMLInputElement).value).toBe('https://site.example.com/audit')
  })

  it('allows setting a new baseline explicitly while changing the model', async () => {
    const view = mountDialog()
    await flushPromises()
    const editButton = view.findAll('button').find((b) => b.text() === 'admin.intelligence.form.edit')!
    await editButton.trigger('click')
    await flushPromises()
    await view.get('[data-testid="intelligence-form-model"]').setValue('claude-opus-4-6')
    await flushPromises()
    expect((view.get('[data-testid="intelligence-form-baseline"]').element as HTMLInputElement).value).toBe('')
    await view.get('[data-testid="intelligence-form-baseline"]').setValue('85')
    await view.get('[data-testid="intelligence-target-form"]').trigger('submit')
    await flushPromises()
    const payload = mocks.updateTarget.mock.calls[0]?.[1] as Record<string, unknown>
    expect(payload.model).toBe('claude-opus-4-6')
    expect(payload.baseline_iq_score).toBe(85)
    expect(payload.clear_baseline).toBeUndefined()
  })

  it('rejects an invalid audit callback URL before saving', async () => {
    const view = mountDialog()
    await flushPromises()
    await view.get('[data-testid="intelligence-settings-audit-base-url"]').setValue('ftp://bad.example')
    await view.get('[data-testid="intelligence-settings-save"]').trigger('click')
    await flushPromises()
    expect(mocks.updateSettings).not.toHaveBeenCalled()
    expect(mocks.showError).toHaveBeenCalledWith('admin.intelligence.settings.invalidUrl')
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

  it('only offers active groups when creating a target', async () => {
    const view = mountDialog()
    await flushPromises()
    await view.get('[data-testid="intelligence-add-target"]').trigger('click')
    const options = view.findAll('[data-testid="intelligence-form-group"] option')
    expect(options.map((option) => option.attributes('value'))).toEqual(['0', '5', '6'])
    expect(view.text()).not.toContain('Inactive Group')
  })

  it('keeps an inactive current group visible when editing without allowing new inactive selections', async () => {
    const inactiveTarget: IntelligenceProbeTarget = {
      ...target,
      id: 2,
      group_id: 7,
      group_name: 'Inactive Group',
    }
    const view = mountDialog({ targets: [inactiveTarget] })
    await flushPromises()
    const editButton = view.findAll('button').find((b) => b.text() === 'admin.intelligence.form.edit')!
    await editButton.trigger('click')
    await flushPromises()
    const select = view.get('[data-testid="intelligence-form-group"]')
    expect(select.attributes('disabled')).toBeDefined()
    const options = view.findAll('[data-testid="intelligence-form-group"] option')
    expect(options.map((option) => option.attributes('value'))).toEqual(['0', '5', '6', '7'])
    const current = options.find((option) => option.attributes('value') === '7')!
    expect(current.text()).toContain('Inactive Group')
    expect(current.text()).toContain('common.disabled')
    expect(current.attributes('disabled')).toBeDefined()
  })

  it('lists every audit section supported by the backend', async () => {
    const view = mountDialog()
    await flushPromises()
    await view.get('[data-testid="intelligence-add-target"]').trigger('click')
    const expected = [
      'iq', 'fingerprint', 'injection', 'cache', 'tools', 'web', 'thinking',
      'tokenizer', 'identity_signals', 'knowledge', 'token_inflation',
      'deepseek_official', 'kimi_kvv', 'gpt_official', 'vision'
    ]
    const text = view.text()
    for (const section of expected) {
      expect(text).toContain(`admin.intelligence.form.sections.${section}`)
    }
    const sectionLabels = view.findAll('label').filter((label) => label.text().startsWith('admin.intelligence.form.sections.'))
    expect(sectionLabels).toHaveLength(expected.length)
  })

  it('disables manual run buttons according to target switches', async () => {
    const view = mountDialog({ targets: [{ ...target, enabled: false }] })
    await flushPromises()
    for (const key of [
      'admin.intelligence.form.runProbe',
      'admin.intelligence.form.runAnimation',
      'admin.intelligence.form.runAudit'
    ]) {
      const button = view.findAll('button').find((b) => b.text() === key)!
      expect(button.attributes('disabled')).toBeDefined()
      expect(button.attributes('title')).toBe('admin.intelligence.form.disabledHint')
    }
    await view.findAll('button').find((b) => b.text() === 'admin.intelligence.form.runProbe')!.trigger('click')
    await flushPromises()
    expect(mocks.runTarget).not.toHaveBeenCalled()

    const animationOff = mountDialog({ targets: [{ ...target, animation_enabled: false }] })
    await flushPromises()
    const animationButton = animationOff.findAll('button').find((b) => b.text() === 'admin.intelligence.form.runAnimation')!
    expect(animationButton.attributes('disabled')).toBeDefined()
    expect(animationButton.attributes('title')).toBe('admin.intelligence.form.animationDisabledHint')
    expect(animationOff.findAll('button').find((b) => b.text() === 'admin.intelligence.form.runProbe')!.attributes('disabled')).toBeUndefined()
    expect(animationOff.findAll('button').find((b) => b.text() === 'admin.intelligence.form.runAudit')!.attributes('disabled')).toBeUndefined()

    const auditOff = mountDialog({ targets: [{ ...target, audit_enabled: false }] })
    await flushPromises()
    const auditButton = auditOff.findAll('button').find((b) => b.text() === 'admin.intelligence.form.runAudit')!
    expect(auditButton.attributes('disabled')).toBeDefined()
    expect(auditButton.attributes('title')).toBe('admin.intelligence.form.auditDisabledHint')
    expect(auditOff.findAll('button').find((b) => b.text() === 'admin.intelligence.form.runProbe')!.attributes('disabled')).toBeUndefined()
  })

  it('validates the optional baseline IQ before submitting', async () => {
    const view = mountDialog()
    await flushPromises()
    await view.get('[data-testid="intelligence-add-target"]').trigger('click')
    const baselineInput = view.get('[data-testid="intelligence-form-baseline"]')
    expect(baselineInput.attributes('min')).toBe('0.1')
    await view.get('[data-testid="intelligence-form-group"]').setValue('6')
    await view.get('[data-testid="intelligence-form-model"]').setValue('claude-opus-4-6')

    for (const invalid of ['0', '100.1', '-1']) {
      mocks.showError.mockClear()
      await baselineInput.setValue(invalid)
      await view.get('[data-testid="intelligence-target-form"]').trigger('submit')
      await flushPromises()
      expect(mocks.createTarget).not.toHaveBeenCalled()
      expect(mocks.showError).toHaveBeenCalledWith('admin.intelligence.form.baselineInvalid')
    }

    await baselineInput.setValue('0.1')
    await view.get('[data-testid="intelligence-target-form"]').trigger('submit')
    await flushPromises()
    expect(mocks.createTarget).toHaveBeenCalledWith(expect.objectContaining({ baseline_iq_score: 0.1 }))
  })
})

describe('IntelligenceTargetsDialog duplicate guard', () => {
  const secondTarget: IntelligenceProbeTarget = {
    ...target,
    id: 2,
    model: 'claude-opus-4-6',
  }

  it('blocks creating a duplicate group+model client-side before hitting the backend 409', async () => {
    const view = mountDialog()
    await flushPromises()
    await view.get('[data-testid="intelligence-add-target"]').trigger('click')
    await view.get('[data-testid="intelligence-form-group"]').setValue('5')
    await view.get('[data-testid="intelligence-form-model"]').setValue(' gpt-6.3-astra ')
    expect(view.find('[data-testid="intelligence-form-duplicate-hint"]').exists()).toBe(true)
    expect(view.get('[data-testid="intelligence-form-submit"]').attributes('disabled')).toBeDefined()
    await view.get('[data-testid="intelligence-target-form"]').trigger('submit')
    await flushPromises()
    expect(mocks.createTarget).not.toHaveBeenCalled()
  })

  it('surfaces the Chinese i18n mapping for INTELLIGENCE_TARGET_EXISTS rejections', async () => {
    mocks.createTarget.mockRejectedValueOnce({
      reason: 'INTELLIGENCE_TARGET_EXISTS',
      message: 'intelligence target already exists for this group and model',
    })
    const view = mountDialog()
    await flushPromises()
    await view.get('[data-testid="intelligence-add-target"]').trigger('click')
    await view.get('[data-testid="intelligence-form-group"]').setValue('6')
    await view.get('[data-testid="intelligence-form-model"]').setValue('claude-opus-4-6')
    await view.get('[data-testid="intelligence-target-form"]').trigger('submit')
    await flushPromises()
    expect(mocks.createTarget).toHaveBeenCalled()
    expect(mocks.showError).toHaveBeenCalledWith('admin.intelligence.form.targetExists')
  })

  it('flags duplicates only when the edited model collides with another target in the same group', async () => {
    const view = mountDialog({ targets: [target, secondTarget] })
    await flushPromises()
    const editButtons = view.findAll('[data-testid="intelligence-edit-target"]')
    expect(editButtons.length).toBe(2)
    await editButtons[0].trigger('click')
    await flushPromises()
    // unchanged model (itself excluded): no hint
    expect(view.find('[data-testid="intelligence-form-duplicate-hint"]').exists()).toBe(false)
    expect(view.get('[data-testid="intelligence-form-submit"]').attributes('disabled')).toBeUndefined()
    // collide with the sibling target in the same group: hint + disabled
    await view.get('[data-testid="intelligence-form-model"]').setValue(' claude-opus-4-6 ')
    expect(view.find('[data-testid="intelligence-form-duplicate-hint"]').exists()).toBe(true)
    expect(view.get('[data-testid="intelligence-form-submit"]').attributes('disabled')).toBeDefined()
    // different case must NOT count as duplicate (DB match is case-sensitive)
    await view.get('[data-testid="intelligence-form-model"]').setValue('Claude-Opus-4-6')
    expect(view.find('[data-testid="intelligence-form-duplicate-hint"]').exists()).toBe(false)
  })
})
