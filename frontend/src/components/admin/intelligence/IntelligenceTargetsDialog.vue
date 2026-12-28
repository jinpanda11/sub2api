<template>
  <BaseDialog :show="show" :title="t('admin.intelligence.form.title')" width="wide" @close="handleClose">
    <div class="space-y-4">
      <p class="text-xs text-gray-500 dark:text-gray-400">{{ t('admin.intelligence.form.hint') }}</p>

      <div class="rounded-2xl border border-gray-200 bg-gray-50/60 p-4 dark:border-dark-600 dark:bg-dark-700/40" data-testid="intelligence-audit-settings">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <h4 class="text-xs font-semibold text-gray-900 dark:text-white">{{ t('admin.intelligence.settings.title') }}</h4>
          <span v-if="auditSettings" class="font-mono text-[11px] text-gray-500 dark:text-gray-400">
            {{ t('admin.intelligence.settings.chanshuiService', { url: auditSettings.chanshui_base_url }) }}
          </span>
        </div>
        <p class="mt-1 text-[11px] text-gray-500 dark:text-gray-400">{{ t('admin.intelligence.settings.chanshuiHint') }}</p>
        <div class="mt-3 flex flex-col gap-2 sm:flex-row sm:items-end">
          <label class="intel-field flex-1">
            <span>{{ t('admin.intelligence.settings.auditBaseUrl') }}</span>
            <input
              v-model="auditBaseURL"
              type="url"
              class="intel-input"
              :placeholder="auditBasePlaceholder"
              data-testid="intelligence-settings-audit-base-url"
              @input="settingsDirty = true"
            />
          </label>
          <button
            type="button"
            class="rounded-lg bg-primary-600 px-3 py-2 text-xs font-medium text-white transition-colors hover:bg-primary-700 disabled:opacity-60"
            :disabled="settingsSaving"
            data-testid="intelligence-settings-save"
            @click="saveSettings"
          >
            {{ settingsSaving ? t('admin.intelligence.form.saving') : t('admin.intelligence.settings.save') }}
          </button>
        </div>
        <p class="mt-1.5 text-[11px] text-gray-500 dark:text-gray-400">{{ t('admin.intelligence.settings.auditBaseUrlHint') }}</p>
        <p
          v-if="auditSettings?.audit_base_url_rejected"
          class="mt-1.5 text-[11px] text-amber-700 dark:text-amber-400"
          data-testid="intelligence-settings-audit-base-url-rejected"
        >
          {{ t('admin.intelligence.settings.auditBaseUrlRejected', { reason: auditSettings.audit_base_url_reject_reason || '' }) }}
        </p>
        <p
          v-if="auditSettings?.site_url_rejected"
          class="mt-1.5 text-[11px] text-amber-700 dark:text-amber-400"
          data-testid="intelligence-settings-site-url-rejected"
        >
          {{ t('admin.intelligence.settings.siteUrlRejected', { reason: auditSettings.site_url_reject_reason || '' }) }}
        </p>
        <p v-if="settingsError" class="mt-1.5 text-[11px] text-rose-600 dark:text-rose-400">{{ settingsError }}</p>
      </div>

      <div class="flex flex-wrap items-center justify-between gap-2">
        <div class="text-xs text-gray-500 dark:text-gray-400">
          {{ t('admin.intelligence.card.auditTitle') }} · {{ t('admin.intelligence.title') }}
        </div>
        <button
          type="button"
          class="inline-flex items-center gap-1.5 rounded-lg bg-primary-600 px-3 py-1.5 text-xs font-medium text-white transition-colors hover:bg-primary-700"
          data-testid="intelligence-add-target"
          @click="startCreate"
        >
          <Icon name="plus" size="xs" />
          {{ t('admin.intelligence.addTarget') }}
        </button>
      </div>

      <div v-if="groupsError" class="rounded-lg border border-amber-200 bg-amber-50 px-3 py-2 text-xs text-amber-700 dark:border-amber-800 dark:bg-amber-900/20 dark:text-amber-300">
        {{ groupsError }}
      </div>

      <div v-if="targets.length" class="space-y-2">
        <div
          v-for="target in targets"
          :key="target.id"
          class="rounded-xl border border-gray-200 bg-gray-50/60 px-3 py-2.5 dark:border-dark-600 dark:bg-dark-700/40"
        >
          <div class="flex flex-wrap items-center justify-between gap-2">
            <div class="min-w-0">
              <div class="flex flex-wrap items-center gap-2">
                <span class="font-medium text-gray-900 dark:text-white">{{ target.group_name || `#${target.group_id}` }}</span>
                <code class="font-mono text-xs text-gray-500 dark:text-gray-400">{{ target.model }}</code>
                <span class="rounded-full px-2 py-0.5 text-[10px] font-medium" :class="target.enabled ? 'bg-emerald-50 text-emerald-700 dark:bg-emerald-900/30 dark:text-emerald-300' : 'bg-gray-200 text-gray-600 dark:bg-dark-600 dark:text-gray-300'">
                  {{ target.enabled ? t('common.enabled') : t('common.disabled') }}
                </span>
              </div>
              <p class="mt-0.5 text-[11px] text-gray-500 dark:text-gray-400">
                {{ intervalText(target.interval_seconds) }}
                <template v-if="target.animation_enabled"> · {{ t('admin.intelligence.form.animationEnabled') }} {{ intervalText(target.animation_interval_seconds) }}</template>
                <template v-if="target.audit_enabled"> · {{ t('admin.intelligence.card.auditTitle') }} {{ intervalText(target.audit_interval_seconds) }}</template>
              </p>
            </div>
            <div class="flex flex-wrap items-center gap-1.5">
              <button
                type="button"
                class="intel-action-btn"
                :disabled="busyId === target.id || !canRun(target, 'probe')"
                :title="runDisabledReason(target, 'probe')"
                @click="runTarget(target, 'probe')"
              >
                {{ t('admin.intelligence.form.runProbe') }}
              </button>
              <button
                type="button"
                class="intel-action-btn"
                :disabled="busyId === target.id || !canRun(target, 'animation')"
                :title="runDisabledReason(target, 'animation')"
                @click="runTarget(target, 'animation')"
              >
                {{ t('admin.intelligence.form.runAnimation') }}
              </button>
              <button
                type="button"
                class="intel-action-btn"
                :disabled="busyId === target.id || !canRun(target, 'audit')"
                :title="runDisabledReason(target, 'audit')"
                @click="runTarget(target, 'audit')"
              >
                {{ t('admin.intelligence.form.runAudit') }}
              </button>
              <button type="button" class="intel-action-btn" data-testid="intelligence-edit-target" @click="startEdit(target)">
                {{ t('admin.intelligence.form.edit') }}
              </button>
              <template v-if="confirmDeleteId === target.id">
                <button type="button" class="intel-action-btn border-rose-300 text-rose-600 dark:border-rose-700 dark:text-rose-400" :disabled="busyId === target.id" @click="deleteTarget(target)">
                  {{ t('common.confirm') }}
                </button>
                <button type="button" class="intel-action-btn" @click="confirmDeleteId = null">
                  {{ t('admin.intelligence.form.cancel') }}
                </button>
              </template>
              <button v-else type="button" class="intel-action-btn text-rose-600 dark:text-rose-400" @click="confirmDeleteId = target.id">
                {{ t('admin.intelligence.form.delete') }}
              </button>
            </div>
          </div>
        </div>
      </div>
      <div v-else class="rounded-xl border border-dashed border-gray-200 px-4 py-8 text-center text-sm text-gray-500 dark:border-dark-600 dark:text-gray-400">
        {{ t('admin.intelligence.emptyTitle') }}
      </div>

      <form
        v-if="formOpen"
        class="space-y-3 rounded-2xl border border-primary-200 bg-primary-50/40 p-4 dark:border-primary-800 dark:bg-primary-900/10"
        data-testid="intelligence-target-form"
        @submit.prevent="saveTarget"
      >
        <div class="flex items-center justify-between gap-2">
          <h4 class="text-sm font-semibold text-gray-900 dark:text-white">
            {{ editingId ? t('admin.intelligence.form.edit') : t('admin.intelligence.addTarget') }}
          </h4>
          <button type="button" class="text-xs text-gray-500 hover:text-gray-700 dark:text-gray-400" @click="formOpen = false">
            {{ t('admin.intelligence.form.cancel') }}
          </button>
        </div>

        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <label class="intel-field">
            <span>{{ t('admin.intelligence.form.group') }}</span>
            <select v-model.number="form.group_id" class="intel-input" :disabled="Boolean(editingId)" data-testid="intelligence-form-group">
              <option :value="0">{{ t('admin.intelligence.form.selectGroup') }}</option>
              <option v-for="group in groupOptions" :key="group.id" :value="group.id" :disabled="group.inactive">
                {{ group.name }} ({{ group.platform }}){{ group.inactive ? ` · ${t('common.disabled')}` : '' }}
              </option>
            </select>
          </label>
          <label class="intel-field">
            <span>{{ t('admin.intelligence.form.model') }}</span>
            <input
              v-model="form.model"
              class="intel-input"
              maxlength="160"
              :placeholder="t('admin.intelligence.form.modelPlaceholder')"
              data-testid="intelligence-form-model"
            />
          </label>
          <label class="intel-field">
            <span>{{ t('admin.intelligence.form.probeInterval') }}</span>
            <select v-model.number="form.interval_seconds" class="intel-input" data-testid="intelligence-form-interval">
              <option v-for="opt in probeIntervalOptions" :key="opt" :value="opt">{{ intervalText(opt) }}</option>
            </select>
          </label>
          <div class="flex items-end pb-1">
            <label class="inline-flex items-center gap-2 text-xs font-medium text-gray-700 dark:text-gray-300">
              <input v-model="form.enabled" type="checkbox" class="h-4 w-4 rounded border-gray-300 text-primary-600" />
              {{ t('admin.intelligence.form.enabled') }}
            </label>
          </div>

          <label class="intel-field">
            <span>{{ t('admin.intelligence.form.animationInterval') }}</span>
            <select v-model.number="form.animation_interval_seconds" class="intel-input" :disabled="!form.animation_enabled">
              <option v-for="opt in animationIntervalOptions" :key="opt" :value="opt">{{ intervalText(opt) }}</option>
            </select>
          </label>
          <div class="flex items-end pb-1">
            <label class="inline-flex items-center gap-2 text-xs font-medium text-gray-700 dark:text-gray-300">
              <input v-model="form.animation_enabled" type="checkbox" class="h-4 w-4 rounded border-gray-300 text-primary-600" />
              {{ t('admin.intelligence.form.animationEnabled') }}
            </label>
          </div>

          <label class="intel-field">
            <span>{{ t('admin.intelligence.form.auditInterval') }}</span>
            <select v-model.number="form.audit_interval_seconds" class="intel-input" :disabled="!form.audit_enabled">
              <option v-for="opt in auditIntervalOptions" :key="opt" :value="opt">{{ intervalText(opt) }}</option>
            </select>
          </label>
          <div class="flex items-end pb-1">
            <label class="inline-flex items-center gap-2 text-xs font-medium text-gray-700 dark:text-gray-300">
              <input v-model="form.audit_enabled" type="checkbox" class="h-4 w-4 rounded border-gray-300 text-primary-600" />
              {{ t('admin.intelligence.form.auditEnabled') }}
            </label>
          </div>

          <label class="intel-field">
            <span>{{ t('admin.intelligence.form.auditProtocol') }}</span>
            <select v-model="form.audit_protocol" class="intel-input" :disabled="!form.audit_enabled">
              <option value="auto">{{ t('admin.intelligence.form.protocols.auto') }}</option>
              <option value="chat">{{ t('admin.intelligence.form.protocols.chat') }}</option>
              <option value="anthropic">{{ t('admin.intelligence.form.protocols.anthropic') }}</option>
              <option value="openai">{{ t('admin.intelligence.form.protocols.openai') }}</option>
            </select>
          </label>
          <label class="intel-field">
            <span>{{ t('admin.intelligence.form.auditTimeout') }}</span>
            <input
              v-model.number="form.audit_timeout_seconds"
              type="number"
              min="10"
              max="600"
              class="intel-input"
              :disabled="!form.audit_enabled"
            />
          </label>
        </div>

        <div v-if="form.audit_enabled" class="space-y-1.5">
          <span class="text-xs font-medium text-gray-700 dark:text-gray-300">{{ t('admin.intelligence.form.auditSections') }}</span>
          <div class="flex flex-wrap gap-x-4 gap-y-2">
            <label v-for="section in auditSectionOptions" :key="section" class="inline-flex items-center gap-1.5 text-xs text-gray-600 dark:text-gray-300">
              <input
                type="checkbox"
                class="h-3.5 w-3.5 rounded border-gray-300 text-primary-600"
                :checked="form.audit_sections.includes(section)"
                @change="toggleSection(section)"
              />
              {{ t(`admin.intelligence.form.sections.${section}`) }}
            </label>
          </div>
        </div>

        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <label class="intel-field">
            <span>{{ t('admin.intelligence.form.baselineIQ') }}</span>
            <input
              v-model="form.baseline"
              type="number"
              min="0.1"
              max="100"
              step="0.1"
              class="intel-input"
              :placeholder="t('admin.intelligence.form.baselineHint')"
              data-testid="intelligence-form-baseline"
            />
          </label>
          <div class="flex items-end pb-1">
            <label v-if="editingBaseline !== null" class="inline-flex items-center gap-2 text-xs font-medium text-gray-700 dark:text-gray-300">
              <input v-model="form.clear_baseline" type="checkbox" class="h-4 w-4 rounded border-gray-300 text-primary-600" />
              {{ t('admin.intelligence.form.clearBaseline') }}
            </label>
          </div>
        </div>
        <p class="text-[11px] text-gray-500 dark:text-gray-400">{{ t('admin.intelligence.form.baselineHint') }}</p>

        <p
          v-if="duplicateTarget"
          class="text-[11px] text-amber-700 dark:text-amber-400"
          data-testid="intelligence-form-duplicate-hint"
        >
          {{ t('admin.intelligence.form.duplicateHint') }}
        </p>

        <div class="flex justify-end gap-2 pt-1">
          <button type="button" class="intel-action-btn" :disabled="saving" @click="formOpen = false">
            {{ t('admin.intelligence.form.cancel') }}
          </button>
          <button
            type="submit"
            class="rounded-lg bg-primary-600 px-3 py-1.5 text-xs font-medium text-white transition-colors hover:bg-primary-700 disabled:opacity-50"
            :disabled="saving || form.group_id <= 0 || !form.model.trim() || Boolean(duplicateTarget)"
            data-testid="intelligence-form-submit"
          >
            {{ saving ? t('admin.intelligence.form.saving') : t('admin.intelligence.form.save') }}
          </button>
        </div>
      </form>
    </div>

    <template #footer>
      <div class="flex justify-end">
        <button type="button" class="btn btn-secondary" @click="handleClose">{{ t('common.close') }}</button>
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Icon from '@/components/icons/Icon.vue'
import { useAppStore } from '@/stores/app'
import { groupsAPI } from '@/api/admin/groups'
import {
  intelligenceAPI,
  type IntelligenceProbeTarget,
  type IntelligenceSettings,
  type IntelligenceTargetInput
} from '@/api/admin/intelligence'
import { extractApiErrorMessage } from '@/utils/apiError'
import type { AdminGroup } from '@/types'

const props = defineProps<{
  show: boolean
  targets: IntelligenceProbeTarget[]
  initialEditId?: number | null
}>()

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'refresh'): void
}>()

const { t } = useI18n()
const appStore = useAppStore()

const groups = ref<AdminGroup[]>([])
const groupsError = ref('')
const formOpen = ref(false)
const editingId = ref<number | null>(null)
const editingModel = ref('')
const editingBaseline = ref<number | null>(null)
const saving = ref(false)
const busyId = ref<number | null>(null)
const confirmDeleteId = ref<number | null>(null)
const auditSettings = ref<IntelligenceSettings | null>(null)
const auditBaseURL = ref('')
const settingsSaving = ref(false)
const settingsError = ref('')
const settingsDirty = ref(false)
let settingsLoadSeq = 0

const auditSectionOptions = [
  'iq', 'fingerprint', 'injection', 'cache', 'tools', 'web', 'thinking',
  'tokenizer', 'identity_signals', 'knowledge', 'token_inflation',
  'deepseek_official', 'kimi_kvv', 'gpt_official', 'vision'
]
const probeIntervalBase = [300, 600, 900, 1800, 3600]
const animationIntervalBase = [900, 1800, 3600, 10800, 21600]
const auditIntervalBase = [3600, 21600, 43200, 86400, 604800]

const form = reactive({
  group_id: 0,
  model: '',
  enabled: true,
  interval_seconds: 600,
  animation_enabled: true,
  animation_interval_seconds: 3600,
  audit_enabled: true,
  audit_interval_seconds: 86400,
  audit_sections: ['iq', 'fingerprint'] as string[],
  audit_protocol: 'auto',
  audit_timeout_seconds: 360,
  baseline: '',
  clear_baseline: false
})

interface GroupOption {
  id: number
  name: string
  platform: string
  inactive: boolean
}

const groupOptions = computed<GroupOption[]>(() => {
  const active = groups.value
    .filter((group) => group.status === 'active')
    .map((group) => ({ id: group.id, name: group.name, platform: group.platform, inactive: false }))
  if (!editingId.value || form.group_id <= 0) return active
  if (active.some((group) => group.id === form.group_id)) return active
  const current = groups.value.find((group) => group.id === form.group_id)
  if (current) {
    return [...active, { id: current.id, name: current.name, platform: current.platform, inactive: true }]
  }
  const target = props.targets.find((item) => item.id === editingId.value)
  if (!target) return active
  return [...active, {
    id: form.group_id,
    name: target.group_name || `#${form.group_id}`,
    platform: target.group_platform || '',
    inactive: false
  }]
})

const modelChanged = computed(() => Boolean(editingId.value) && form.model.trim() !== editingModel.value)

// duplicateTarget：props.targets 中与当前表单「分组 + trim 后模型」精确匹配（区分大小写，
// 与数据库唯一约束 intelligence_probe_targets_group_model_unique 一致）的其它目标。
// 仅作客户端提示与提交拦截；后端唯一约束仍是最终权威（status 列表为空时用户仍可盲加并由后端 409 兜底）。
const duplicateTarget = computed(() => {
  const groupId = form.group_id
  const model = form.model.trim()
  if (groupId <= 0 || !model) return null
  return (
    props.targets.find(
      (item) => item.group_id === groupId && item.model === model && item.id !== editingId.value
    ) || null
  )
})
const auditBasePlaceholder = computed(() => auditSettings.value?.site_url || t('admin.intelligence.settings.auditBaseUrlPlaceholder'))

watch(
  () => form.model,
  (model) => {
    if (!editingId.value) return
    if (model.trim() !== editingModel.value) {
      form.baseline = ''
    } else {
      form.baseline = editingBaseline.value === null ? '' : String(editingBaseline.value)
    }
  }
)

const probeIntervalOptions = computed(() => withCurrent(probeIntervalBase, form.interval_seconds))
const animationIntervalOptions = computed(() => withCurrent(animationIntervalBase, form.animation_interval_seconds))
const auditIntervalOptions = computed(() => withCurrent(auditIntervalBase, form.audit_interval_seconds))

function withCurrent(options: number[], current: number) {
  if (current > 0 && !options.includes(current)) {
    return [...options, current].sort((a, b) => a - b)
  }
  return options
}

async function loadSettings() {
  const seq = ++settingsLoadSeq
  settingsError.value = ''
  try {
    const data = await intelligenceAPI.getSettings()
    if (seq !== settingsLoadSeq || settingsDirty.value) return
    auditSettings.value = data
    auditBaseURL.value = data.audit_base_url || ''
  } catch (error) {
    if (seq !== settingsLoadSeq || settingsDirty.value) return
    settingsError.value = extractApiErrorMessage(error, t('admin.intelligence.settings.loadFailed'))
  }
}

async function saveSettings() {
  if (settingsSaving.value) return
  const raw = auditBaseURL.value.trim()
  if (raw) {
    try {
      const parsed = new URL(raw)
      if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') throw new Error('invalid protocol')
    } catch {
      appStore.showError(t('admin.intelligence.settings.invalidUrl'))
      return
    }
  }
  settingsSaving.value = true
  settingsError.value = ''
  settingsLoadSeq += 1
  try {
    const data = await intelligenceAPI.updateSettings({ audit_base_url: raw })
    auditSettings.value = data
    auditBaseURL.value = data.audit_base_url || ''
    settingsDirty.value = false
    appStore.showSuccess(t('admin.intelligence.settings.saved'))
    emit('refresh')
  } catch (error) {
    settingsError.value = extractApiErrorMessage(error, t('admin.intelligence.form.saveFailed'))
  } finally {
    settingsSaving.value = false
  }
}

async function loadGroups() {
  groupsError.value = ''
  try {
    groups.value = await groupsAPI.getAllIncludingInactive()
  } catch (error) {
    groups.value = []
    groupsError.value = extractApiErrorMessage(error, t('admin.intelligence.form.loadGroupsFailed'))
  }
  if (props.show && props.initialEditId) {
    const target = props.targets.find((item) => item.id === props.initialEditId)
    if (target) startEdit(target)
  }
}

watch(
  () => props.show,
  (visible) => {
    if (visible) {
      confirmDeleteId.value = null
      formOpen.value = false
      editingId.value = null
      if (props.initialEditId) {
        const target = props.targets.find((item) => item.id === props.initialEditId)
        if (target) startEdit(target)
      }
      settingsDirty.value = false
      void loadGroups()
      void loadSettings()
    } else {
      formOpen.value = false
      editingId.value = null
      editingModel.value = ''
      editingBaseline.value = null
      settingsLoadSeq += 1
      settingsDirty.value = false
      auditSettings.value = null
      auditBaseURL.value = ''
      settingsError.value = ''
    }
  },
  { immediate: true }
)

function resetForm() {
  Object.assign(form, {
    group_id: 0,
    model: '',
    enabled: true,
    interval_seconds: 600,
    animation_enabled: true,
    animation_interval_seconds: 3600,
    audit_enabled: true,
    audit_interval_seconds: 86400,
    audit_sections: ['iq', 'fingerprint'],
    audit_protocol: 'auto',
    audit_timeout_seconds: 360,
    baseline: '',
    clear_baseline: false
  })
}

function startCreate() {
  resetForm()
  editingId.value = null
  editingModel.value = ''
  editingBaseline.value = null
  formOpen.value = true
}

function startEdit(target: IntelligenceProbeTarget) {
  resetForm()
  editingId.value = target.id
  editingModel.value = target.model
  editingBaseline.value = target.baseline_iq_score
  Object.assign(form, {
    group_id: target.group_id,
    model: target.model,
    enabled: target.enabled,
    interval_seconds: target.interval_seconds,
    animation_enabled: target.animation_enabled,
    animation_interval_seconds: target.animation_interval_seconds,
    audit_enabled: target.audit_enabled,
    audit_interval_seconds: target.audit_interval_seconds,
    audit_sections: [...target.audit_sections],
    audit_protocol: target.audit_protocol || 'auto',
    audit_timeout_seconds: target.audit_timeout_seconds,
    baseline: target.baseline_iq_score === null ? '' : String(target.baseline_iq_score),
    clear_baseline: false
  })
  formOpen.value = true
}

function toggleSection(section: string) {
  const idx = form.audit_sections.indexOf(section)
  if (idx >= 0) {
    form.audit_sections.splice(idx, 1)
  } else {
    form.audit_sections.push(section)
  }
}

function intervalText(seconds: number) {
  if (seconds >= 86400 && seconds % 86400 === 0) {
    return t('admin.intelligence.card.everyDays', { n: seconds / 86400 })
  }
  if (seconds >= 3600 && seconds % 3600 === 0) {
    return t('admin.intelligence.card.everyHours', { n: seconds / 3600 })
  }
  if (seconds >= 60 && seconds % 60 === 0) {
    return t('admin.intelligence.card.everyMinutes', { n: seconds / 60 })
  }
  return `${seconds}s`
}

function baselineValue(): { valid: boolean; value: number | null } {
  const raw = String(form.baseline ?? '').trim()
  if (raw === '') return { valid: true, value: null }
  const value = Number(raw)
  if (!Number.isFinite(value) || value <= 0 || value > 100) return { valid: false, value: null }
  return { valid: true, value }
}

async function saveTarget() {
  if (saving.value) return
  if (form.group_id <= 0 || !form.model.trim()) return
  if (duplicateTarget.value) return
  const baselineResult = baselineValue()
  if (!baselineResult.valid) {
    appStore.showError(t('admin.intelligence.form.baselineInvalid'))
    return
  }
  saving.value = true
  try {
    const baseline = baselineResult.value
    const payload: IntelligenceTargetInput = {
      group_id: form.group_id,
      model: form.model.trim(),
      enabled: form.enabled,
      interval_seconds: form.interval_seconds,
      animation_enabled: form.animation_enabled,
      animation_interval_seconds: form.animation_interval_seconds,
      audit_enabled: form.audit_enabled,
      audit_interval_seconds: form.audit_interval_seconds,
      audit_sections: [...form.audit_sections],
      audit_protocol: form.audit_protocol,
      audit_timeout_seconds: form.audit_timeout_seconds,
      ...(baseline !== null ? { baseline_iq_score: baseline } : {}),
      ...(form.clear_baseline || (baseline === null && (modelChanged.value || editingBaseline.value !== null)) ? { clear_baseline: true } : {})
    }
    if (editingId.value) {
      await intelligenceAPI.updateTarget(editingId.value, payload)
      appStore.showSuccess(t('admin.intelligence.form.updated'))
    } else {
      await intelligenceAPI.createTarget(payload)
      appStore.showSuccess(t('admin.intelligence.form.created'))
    }
    formOpen.value = false
    editingId.value = null
    editingModel.value = ''
    editingBaseline.value = null
    emit('refresh')
  } catch (error) {
    appStore.showError(
      extractApiErrorMessage(error, t('admin.intelligence.form.saveFailed'), {
        INTELLIGENCE_TARGET_EXISTS: t('admin.intelligence.form.targetExists')
      })
    )
  } finally {
    saving.value = false
  }
}

async function deleteTarget(target: IntelligenceProbeTarget) {
  if (busyId.value === target.id) return
  busyId.value = target.id
  try {
    await intelligenceAPI.deleteTarget(target.id)
    confirmDeleteId.value = null
    if (editingId.value === target.id) {
      formOpen.value = false
      editingId.value = null
    }
    appStore.showSuccess(t('admin.intelligence.form.deleted'))
    emit('refresh')
  } catch (error) {
    appStore.showError(extractApiErrorMessage(error, t('common.error')))
  } finally {
    busyId.value = null
  }
}

function canRun(target: IntelligenceProbeTarget, kind: 'probe' | 'animation' | 'audit') {
  if (!target.enabled) return false
  if (kind === 'animation' && !target.animation_enabled) return false
  if (kind === 'audit' && !target.audit_enabled) return false
  return true
}

function runDisabledReason(target: IntelligenceProbeTarget, kind: 'probe' | 'animation' | 'audit') {
  if (!target.enabled) return t('admin.intelligence.form.disabledHint')
  if (kind === 'animation' && !target.animation_enabled) return t('admin.intelligence.form.animationDisabledHint')
  if (kind === 'audit' && !target.audit_enabled) return t('admin.intelligence.form.auditDisabledHint')
  return undefined
}

async function runTarget(target: IntelligenceProbeTarget, kind: 'probe' | 'animation' | 'audit') {
  if (busyId.value === target.id || !canRun(target, kind)) return
  busyId.value = target.id
  try {
    await intelligenceAPI.runTarget(target.id, kind)
    appStore.showSuccess(t('admin.intelligence.form.runQueued'))
    emit('refresh')
  } catch (error) {
    appStore.showError(extractApiErrorMessage(error, t('admin.intelligence.form.runFailed')))
  } finally {
    busyId.value = null
  }
}

function handleClose() {
  emit('close')
}
</script>

<style scoped>
.intel-field {
  display: flex;
  flex-direction: column;
  gap: 0.25rem;
  font-size: 0.75rem;
  font-weight: 500;
  color: rgb(55 65 81);
}
:global(.dark) .intel-field {
  color: rgb(209 213 219);
}
.intel-input {
  width: 100%;
  min-height: 34px;
  border-radius: 0.5rem;
  border: 1px solid rgb(209 213 219);
  background: white;
  padding: 0.35rem 0.6rem;
  font-size: 0.75rem;
  color: rgb(17 24 39);
}
:global(.dark) .intel-input {
  border-color: rgb(75 85 99);
  background: rgb(31 41 55);
  color: rgb(243 244 246);
}
.intel-input:disabled {
  opacity: 0.6;
}
.intel-action-btn {
  border-radius: 0.5rem;
  border: 1px solid rgb(209 213 219);
  padding: 0.25rem 0.55rem;
  font-size: 0.6875rem;
  font-weight: 500;
  color: rgb(75 85 99);
  transition: background-color 120ms;
}
.intel-action-btn:hover:not(:disabled) {
  background: rgba(0, 0, 0, 0.04);
}
.intel-action-btn:disabled {
  opacity: 0.5;
}
:global(.dark) .intel-action-btn {
  border-color: rgb(75 85 99);
  color: rgb(209 213 219);
}
:global(.dark) .intel-action-btn:hover:not(:disabled) {
  background: rgba(255, 255, 255, 0.08);
}
</style>
