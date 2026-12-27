<template>
  <AppLayout>
    <section class="mx-auto w-full max-w-[1680px] space-y-4 pb-10">
      <!-- Header -->
      <header class="rounded-3xl border border-emerald-100/80 bg-gradient-to-br from-emerald-50 via-teal-50/70 to-sky-50/80 p-5 shadow-sm ring-1 ring-gray-900/5 dark:border-dark-700 dark:from-dark-800 dark:via-dark-800 dark:to-dark-800 dark:ring-dark-700 sm:p-6">
        <div class="flex flex-wrap items-start justify-between gap-4">
          <div class="flex items-start gap-3">
            <span class="inline-flex h-11 w-11 flex-shrink-0 items-center justify-center rounded-2xl bg-emerald-100/80 text-emerald-600 dark:bg-emerald-900/30 dark:text-emerald-300">
              <Icon name="lightbulb" size="lg" />
            </span>
            <div>
              <h1 class="text-xl font-black tracking-tight text-gray-900 dark:text-white">{{ t('admin.intelligence.title') }}</h1>
              <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
                {{ status ? t('admin.intelligence.updatedAt', { time: formatUpdatedAt(status.updated_at) }) : t('common.loading') }}
              </p>
            </div>
          </div>
          <div class="flex flex-wrap items-center gap-2">
            <button
              v-if="isAdmin"
              type="button"
              class="inline-flex items-center gap-1.5 rounded-xl border border-gray-200 bg-white/80 px-3 py-2 text-xs font-medium text-gray-700 transition-colors hover:bg-white dark:border-dark-600 dark:bg-dark-700 dark:text-gray-200"
              data-testid="intelligence-settings-button"
              @click="editTargetId = null; targetsOpen = true"
            >
              <Icon name="cog" size="sm" />
              {{ t('admin.intelligence.config') }}
            </button>
            <button
              type="button"
              class="inline-flex items-center gap-1.5 rounded-xl border border-gray-200 bg-white/80 px-3 py-2 text-xs font-medium text-gray-700 transition-colors hover:bg-white disabled:opacity-60 dark:border-dark-600 dark:bg-dark-700 dark:text-gray-200"
              data-testid="intelligence-refresh-button"
              @click="load(false)"
            >
              <Icon name="refresh" size="sm" :class="{ 'animate-spin motion-reduce:animate-none': loading }" />
              {{ t('admin.intelligence.refresh') }}
            </button>
          </div>
        </div>
        <div
          v-if="isAdmin && status && (status.chanshui_base_url || !status.gateway_configured)"
          class="mt-3 flex flex-wrap items-center gap-x-4 gap-y-1 text-[11px] text-gray-500 dark:text-gray-400"
        >
          <span v-if="status.chanshui_base_url">{{ t('admin.intelligence.chanshuiService', { url: status.chanshui_base_url }) }}</span>
          <span v-if="!status.gateway_configured" class="inline-flex items-center gap-1 rounded-full bg-amber-50 px-2 py-0.5 font-medium text-amber-700 dark:bg-amber-900/30 dark:text-amber-300">
            <Icon name="exclamationTriangle" size="xs" />
            {{ t('admin.intelligence.gatewayNotConfigured') }}
          </span>
        </div>
      </header>

      <!-- Rules -->
      <section class="rounded-3xl border border-gray-200/80 bg-white p-5 shadow-sm dark:border-dark-700 dark:bg-dark-800 sm:p-6">
        <p class="text-[13px] text-gray-600 dark:text-gray-300">{{ t('admin.intelligence.rules.intro') }}</p>
        <div class="mt-4 grid grid-cols-1 gap-x-7 gap-y-4 sm:grid-cols-2 lg:grid-cols-5">
          <div v-for="rule in ruleCards" :key="rule.key">
            <h3 class="text-[13px] font-bold text-gray-900 dark:text-white">{{ rule.title }}</h3>
            <p class="mt-1.5 text-xs leading-relaxed text-gray-500 dark:text-gray-400">{{ rule.desc }}</p>
          </div>
        </div>
        <div class="mt-4 border-t border-gray-100 pt-4 dark:border-dark-700">
          <h3 class="text-[13px] font-bold text-gray-900 dark:text-white">{{ t('admin.intelligence.rules.animationTitle') }}</h3>
          <p class="mt-1 max-w-5xl text-xs leading-relaxed text-gray-500 dark:text-gray-400">{{ t('admin.intelligence.rules.animationDesc') }}</p>
        </div>
      </section>

      <!-- Error banner -->
      <div
        v-if="error"
        class="flex items-center justify-between gap-3 rounded-2xl border border-rose-200 bg-rose-50 px-4 py-3 text-sm text-rose-700 dark:border-rose-800 dark:bg-rose-900/20 dark:text-rose-300"
        role="alert"
      >
        <span>{{ error }}</span>
        <button type="button" class="rounded-lg border border-rose-300 px-2.5 py-1 text-xs font-medium dark:border-rose-700" @click="load(false)">
          {{ t('admin.intelligence.retry') }}
        </button>
      </div>

      <!-- Loading skeleton -->
      <div v-if="loading && !status" class="space-y-4">
        <div v-for="i in 2" :key="i" class="h-56 animate-pulse rounded-3xl border border-gray-200/80 bg-white p-5 motion-reduce:animate-none dark:border-dark-700 dark:bg-dark-800">
          <div class="h-full rounded-2xl bg-gray-100/70 dark:bg-dark-700/50" />
        </div>
      </div>

      <!-- Cards -->
      <div v-else-if="status && status.items.length" class="space-y-4" data-testid="intelligence-card-list">
        <IntelligenceStatusCard
          v-for="item in status.items"
          :key="item.target.id"
          :item="item"
          :can-manage="isAdmin"
          @edit="startEdit"
          @audit-detail="openAuditDetail"
          @run="(kind) => runTarget(item.target, kind)"
          @view-runs="openRuns"
        />
      </div>

      <!-- Empty -->
      <div
        v-else-if="status"
        class="flex flex-col items-center justify-center gap-3 rounded-3xl border border-dashed border-gray-200 bg-white px-6 py-16 text-center dark:border-dark-600 dark:bg-dark-800"
      >
        <span class="inline-flex h-12 w-12 items-center justify-center rounded-2xl bg-emerald-50 text-emerald-600 dark:bg-emerald-900/30 dark:text-emerald-300">
          <Icon name="lightbulb" size="lg" />
        </span>
        <h2 class="text-base font-semibold text-gray-900 dark:text-white">{{ t('admin.intelligence.emptyTitle') }}</h2>
        <p class="max-w-md text-sm text-gray-500 dark:text-gray-400">{{ t('admin.intelligence.emptyHint') }}</p>
        <button
          v-if="isAdmin"
          type="button"
          class="mt-1 inline-flex items-center gap-1.5 rounded-xl bg-primary-600 px-4 py-2 text-sm font-medium text-white transition-colors hover:bg-primary-700"
          @click="editTargetId = null; targetsOpen = true"
        >
          <Icon name="plus" size="sm" />
          {{ t('admin.intelligence.addTarget') }}
        </button>
      </div>

      <IntelligenceTargetsDialog
        v-if="isAdmin"
        :show="targetsOpen"
        :targets="status?.items.map((item) => item.target) ?? []"
        :initial-edit-id="editTargetId"
        @close="closeTargets"
        @refresh="load(true)"
      />

      <ProbeRunsDialog
        :show="Boolean(selectedRunsTarget)"
        :target="selectedRunsTarget"
        @close="selectedRunsTarget = null"
      />

      <!-- Audit detail dialog -->
      <BaseDialog
        :show="Boolean(selectedAudit)"
        :title="t('admin.intelligence.card.auditTitle')"
        width="wide"
        @close="selectedAudit = null"
      >
        <div v-if="selectedAudit" class="space-y-4">
          <div class="rounded-xl bg-gray-50 px-3 py-2.5 text-xs text-gray-600 dark:bg-dark-700/50 dark:text-gray-300">
            <div class="flex flex-wrap items-center gap-2">
              <strong class="text-sm text-gray-900 dark:text-white">{{ selectedAudit.target.group_name }} · {{ selectedAudit.target.model }}</strong>
              <span class="rounded-full px-2 py-0.5 font-medium" :class="decisionClass(selectedAudit.result.decision_status)">
                {{ t(`admin.intelligence.decisions.${normalizeDecision(selectedAudit.result.decision_status)}`) }}
              </span>
              <span v-if="selectedAudit.result.scoring_version" class="font-mono text-[10px] text-gray-400">{{ selectedAudit.result.scoring_version }}</span>
              <span v-if="selectedAudit.result.audit_id" class="font-mono text-[10px] text-gray-400">{{ selectedAudit.result.audit_id }}</span>
            </div>
            <p v-if="selectedAudit.result.decision_reason" class="mt-1.5 text-xs">{{ selectedAudit.result.decision_reason }}</p>
            <p v-if="selectedAudit.result.error_message" class="mt-1.5 text-xs text-rose-600 dark:text-rose-400">{{ selectedAudit.result.error_message }}</p>
          </div>

          <div class="grid grid-cols-2 gap-3 sm:grid-cols-4">
            <div class="rounded-xl border border-gray-200 p-3 dark:border-dark-600">
              <div class="text-[11px] text-gray-500 dark:text-gray-400">IQ</div>
              <div class="mt-1 text-lg font-bold text-gray-900 dark:text-white">
                {{ selectedAudit.result.iq_score ?? '—' }}
                <span v-if="!selectedAudit.result.iq_complete" class="text-[11px] font-normal text-amber-600 dark:text-amber-400">{{ t('admin.intelligence.decisions.incomplete') }}</span>
              </div>
            </div>
            <div class="rounded-xl border border-gray-200 p-3 dark:border-dark-600">
              <div class="text-[11px] text-gray-500 dark:text-gray-400">{{ t('admin.intelligence.card.auditFingerprint') }}</div>
              <div class="mt-1 truncate text-sm font-semibold text-gray-900 dark:text-white" :title="selectedAudit.result.fingerprint_top_model">
                {{ selectedAudit.result.fingerprint_top_model || '—' }}
              </div>
              <div class="text-[11px] text-gray-500 dark:text-gray-400">
                {{ t(`admin.intelligence.fingerprintStates.${selectedAudit.result.fingerprint_state}`) }}
                <template v-if="selectedAudit.result.fingerprint_prob !== null"> · {{ (selectedAudit.result.fingerprint_prob * 100).toFixed(1) }}%</template>
              </div>
            </div>
            <div class="rounded-xl border border-gray-200 p-3 dark:border-dark-600">
              <div class="text-[11px] text-gray-500 dark:text-gray-400">{{ t('admin.intelligence.card.auditIntegrity') }}</div>
              <div class="mt-1 text-lg font-bold text-gray-900 dark:text-white">
                {{ selectedAudit.result.integrity_score === null ? '—' : `${selectedAudit.result.integrity_score}%` }}
              </div>
              <div v-if="selectedAudit.result.integrity_coverage !== null" class="text-[11px] text-gray-500 dark:text-gray-400">
                {{ formatPlainNumber(selectedAudit.result.integrity_coverage) }}%
              </div>
            </div>
            <div class="rounded-xl border border-gray-200 p-3 dark:border-dark-600">
              <div class="text-[11px] text-gray-500 dark:text-gray-400">Total</div>
              <div class="mt-1 text-lg font-bold text-gray-900 dark:text-white">{{ selectedAudit.result.total_score ?? '—' }}</div>
              <div class="text-[11px] text-gray-500 dark:text-gray-400">{{ formatTime(selectedAudit.result.created_at) }}</div>
            </div>
          </div>

          <div v-if="selectedAudit.result.probes.length">
            <h4 class="mb-2 text-xs font-semibold text-gray-700 dark:text-gray-200">{{ t('admin.intelligence.card.probes') }}</h4>
            <div class="overflow-hidden rounded-xl border border-gray-200 dark:border-dark-600">
              <table class="min-w-full text-left text-xs">
                <thead class="bg-gray-50 text-gray-500 dark:bg-dark-700/50 dark:text-gray-400">
                  <tr>
                    <th class="px-3 py-2 font-medium">ID</th>
                    <th class="px-3 py-2 font-medium">{{ t('common.name') }}</th>
                    <th class="px-3 py-2 font-medium">{{ t('common.status') }}</th>
                    <th class="px-3 py-2 font-medium">ms</th>
                    <th class="px-3 py-2 font-medium">{{ t('common.error') }}</th>
                  </tr>
                </thead>
                <tbody class="divide-y divide-gray-100 dark:divide-dark-700">
                  <tr v-for="probe in selectedAudit.result.probes" :key="probe.id">
                    <td class="px-3 py-2 font-mono text-[11px] text-gray-600 dark:text-gray-300">{{ probe.id }}</td>
                    <td class="px-3 py-2 text-gray-700 dark:text-gray-200">{{ probe.name || '—' }}</td>
                    <td class="px-3 py-2">
                      <span class="rounded-full px-2 py-0.5 text-[10px] font-medium" :class="probe.status === 'done' ? 'bg-emerald-50 text-emerald-700 dark:bg-emerald-900/30 dark:text-emerald-300' : probe.status === 'error' || probe.status === 'failed' ? 'bg-rose-50 text-rose-700 dark:bg-rose-900/30 dark:text-rose-300' : 'bg-gray-100 text-gray-600 dark:bg-dark-700 dark:text-gray-300'">
                        {{ probe.status }}
                      </span>
                    </td>
                    <td class="px-3 py-2 tabular-nums text-gray-500 dark:text-gray-400">{{ probe.ms ?? '—' }}</td>
                    <td class="px-3 py-2 text-rose-600 dark:text-rose-400">
                      <div class="max-w-[420px] whitespace-pre-wrap break-words" data-testid="probe-error-text">{{ probe.error || '' }}</div>
                      <div
                        v-if="probeErrorHint(probe.error)"
                        class="mt-1 text-[11px] text-amber-700 dark:text-amber-400"
                        data-testid="probe-error-hint"
                      >
                        {{ probeErrorHint(probe.error) }}
                      </div>
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>
          </div>
        </div>
      </BaseDialog>
    </section>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import AppLayout from '@/components/layout/AppLayout.vue'
import Icon from '@/components/icons/Icon.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import IntelligenceStatusCard from '@/components/admin/intelligence/IntelligenceStatusCard.vue'
import IntelligenceTargetsDialog from '@/components/admin/intelligence/IntelligenceTargetsDialog.vue'
import ProbeRunsDialog from '@/components/admin/intelligence/ProbeRunsDialog.vue'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import {
  intelligenceAPI,
  type IntelligenceAuditResult,
  type IntelligenceProbeTarget,
  type IntelligenceStatusResponse
} from '@/api/admin/intelligence'
import { extractApiErrorMessage } from '@/utils/apiError'
import { formatIntelligenceTime, probeErrorHintKey } from '@/utils/intelligenceFormat'

const { t, locale } = useI18n()
const appStore = useAppStore()
const authStore = useAuthStore()
const isAdmin = computed(() => Boolean(authStore.isAdmin))

const status = ref<IntelligenceStatusResponse | null>(null)
const loading = ref(false)
const error = ref('')
const targetsOpen = ref(false)
const editTargetId = ref<number | null>(null)
const selectedAudit = ref<{ target: IntelligenceProbeTarget; result: IntelligenceAuditResult } | null>(null)
const selectedRunsTarget = ref<IntelligenceProbeTarget | null>(null)
let pollTimer: number | undefined
let loadPending = false
let pendingQuiet = true

const ruleCards = computed(() => [
  { key: 'how', title: t('admin.intelligence.rules.howTitle'), desc: t('admin.intelligence.rules.howDesc') },
  { key: 'pass', title: t('admin.intelligence.rules.passTitle'), desc: t('admin.intelligence.rules.passDesc') },
  { key: 'speed', title: t('admin.intelligence.rules.speedTitle'), desc: t('admin.intelligence.rules.speedDesc') },
  { key: 'score', title: t('admin.intelligence.rules.scoreTitle'), desc: t('admin.intelligence.rules.scoreDesc') },
  { key: 'state', title: t('admin.intelligence.rules.stateTitle'), desc: t('admin.intelligence.rules.stateDesc') }
])

async function load(quiet = false) {
  if (loading.value) {
    loadPending = true
    pendingQuiet = pendingQuiet && quiet
    return
  }
  loading.value = true
  if (!quiet) error.value = ''
  try {
    status.value = await intelligenceAPI.status()
    error.value = ''
  } catch (err) {
    error.value = extractApiErrorMessage(err, t('admin.intelligence.loadFailed'))
  } finally {
    loading.value = false
    if (loadPending) {
      const nextQuiet = pendingQuiet
      loadPending = false
      pendingQuiet = true
      void load(nextQuiet)
    }
  }
}

// probeErrorHint maps known upstream rejection texts to a friendly Chinese hint.
// Keeps the raw error visible above; only adds guidance.
function probeErrorHint(error?: string): string {
  const key = probeErrorHintKey(error)
  return key ? t(`admin.intelligence.auditErrorHints.${key}`) : ''
}

function startEdit(target: IntelligenceProbeTarget) {
  editTargetId.value = target.id
  targetsOpen.value = true
}

function closeTargets() {
  targetsOpen.value = false
  editTargetId.value = null
}

async function runTarget(target: IntelligenceProbeTarget, kind: 'probe' | 'animation' | 'audit') {
  try {
    await intelligenceAPI.runTarget(target.id, kind)
    appStore.showSuccess(t('admin.intelligence.form.runQueued'))
    window.setTimeout(() => { void load(true) }, 3000)
  } catch (err) {
    appStore.showError(extractApiErrorMessage(err, t('admin.intelligence.form.runFailed')))
  }
}

function openRuns(target: IntelligenceProbeTarget) {
  selectedRunsTarget.value = target
}

function openAuditDetail(payload: { target: IntelligenceProbeTarget; result: IntelligenceAuditResult }) {
  selectedAudit.value = payload
}

function formatUpdatedAt(value: string) {
  return formatIntelligenceTime(value, locale?.value, { year: 'numeric' })
}

function formatTime(value: string) {
  return formatIntelligenceTime(value, locale?.value)
}

function formatPlainNumber(value: number) {
  return Number.isInteger(value) ? String(value) : value.toFixed(1)
}

function normalizeDecision(statusValue: string) {
  switch (statusValue) {
    case 'normal':
    case 'observing':
    case 'degraded':
    case 'watered':
    case 'incomplete':
    case 'error':
      return statusValue
    default:
      return 'incomplete'
  }
}

function decisionClass(statusValue: string) {
  switch (normalizeDecision(statusValue)) {
    case 'normal': return 'bg-emerald-50 text-emerald-700 dark:bg-emerald-900/30 dark:text-emerald-300'
    case 'degraded': return 'bg-rose-50 text-rose-700 dark:bg-rose-900/30 dark:text-rose-300'
    case 'watered': return 'bg-orange-50 text-orange-700 dark:bg-orange-900/30 dark:text-orange-300'
    case 'observing':
    case 'incomplete': return 'bg-amber-50 text-amber-700 dark:bg-amber-900/30 dark:text-amber-300'
    case 'error': return 'bg-rose-50 text-rose-700 dark:bg-rose-900/30 dark:text-rose-300'
    default: return 'bg-gray-100 text-gray-600 dark:bg-dark-700 dark:text-gray-300'
  }
}

onMounted(() => {
  void load(true)
  pollTimer = window.setInterval(() => {
    if (!document.hidden) void load(true)
  }, 15000)
})

onBeforeUnmount(() => {
  if (pollTimer) window.clearInterval(pollTimer)
})
</script>

<style scoped>
.intel-speed-chart :deep(svg) {
  overflow: visible;
}
</style>
