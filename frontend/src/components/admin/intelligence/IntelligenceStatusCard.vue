<template>
  <article
    class="rounded-3xl border border-gray-200/80 bg-white p-5 shadow-sm shadow-gray-900/[0.03] transition-shadow hover:shadow-md dark:border-dark-700 dark:bg-dark-800"
    :data-testid="`intelligence-card-${item.target.id}`"
  >
    <div class="grid grid-cols-1 gap-x-6 gap-y-5 xl:grid-cols-[minmax(210px,1.15fr)_minmax(110px,0.62fr)_minmax(170px,0.95fr)_minmax(200px,1.05fr)_minmax(130px,0.75fr)_200px] xl:items-center">
      <!-- Identity -->
      <div class="flex min-w-0 items-start gap-3">
        <span class="mt-0.5 inline-flex h-10 w-10 flex-shrink-0 items-center justify-center rounded-2xl bg-emerald-50 text-emerald-600 dark:bg-emerald-900/30 dark:text-emerald-300">
          <Icon name="lightbulb" size="md" />
        </span>
        <div class="min-w-0">
          <div class="flex flex-wrap items-center gap-2">
            <h3 class="truncate text-[15px] font-bold text-gray-900 dark:text-white">{{ item.target.group_name || `#${item.target.group_id}` }}</h3>
            <span
              v-if="!item.target.enabled"
              class="rounded-full bg-gray-100 px-2 py-0.5 text-[10px] font-medium text-gray-500 dark:bg-dark-700 dark:text-gray-400"
            >{{ t('common.disabled') }}</span>
          </div>
          <code class="mt-0.5 block truncate font-mono text-xs text-gray-500 dark:text-gray-400">{{ item.target.model }}</code>
          <p class="mt-1.5 text-[11px] text-gray-400 dark:text-gray-500">
            {{ t('admin.intelligence.card.interval', { label: intervalLabel(item.target.interval_seconds) }) }}
            <span v-if="item.target.last_probe_at"> · {{ formatTime(item.target.last_probe_at) }}</span>
          </p>
        </div>
      </div>

      <!-- Pass rate -->
      <div class="min-w-0">
        <div class="text-[11px] font-medium text-gray-500 dark:text-gray-400">{{ t('admin.intelligence.card.passRate') }}</div>
        <div class="mt-1 flex items-baseline gap-1.5">
          <span class="text-[28px] font-extrabold leading-none tracking-tight text-gray-900 dark:text-white" data-testid="intelligence-recent-rate">
            {{ formatPercent(item.probe.recent_rate) }}
          </span>
        </div>
        <p class="mt-1.5 text-[11px] text-gray-500 dark:text-gray-400">
          {{ t('admin.intelligence.card.recentPassed', { total: item.probe.total, passed: item.probe.passed }) }}
        </p>
        <p
          v-if="item.probe.latest_detection"
          class="mt-0.5 text-[11px] text-gray-500 dark:text-gray-400"
          data-testid="intelligence-latest-detection"
        >
          {{
            t('admin.intelligence.card.latestDetection', {
              correct: item.probe.latest_detection.correct_count,
              total: item.probe.latest_detection.question_count
            })
          }}
        </p>
        <p class="mt-0.5 text-[11px] text-gray-400 dark:text-gray-500">
          {{ t('admin.intelligence.card.dayRate', { rate: formatPercent(item.probe.day_rate, true) }) }}
        </p>
        <button
          type="button"
          class="mt-1.5 inline-flex items-center gap-1 text-[11px] font-medium text-primary-600 transition-colors hover:text-primary-700 hover:underline dark:text-primary-400 dark:hover:text-primary-300"
          data-testid="intelligence-view-runs"
          @click="emit('view-runs', item.target)"
        >
          {{ t('admin.intelligence.card.viewQuestions') }}
        </button>
        <p
          v-if="item.probe.latest_question"
          class="mt-1 line-clamp-2 text-[10px] leading-relaxed text-gray-400 dark:text-gray-500"
          :title="item.probe.latest_question"
        >
          {{ t('admin.intelligence.card.latestQuestion', { question: item.probe.latest_question }) }}
        </p>
      </div>

      <!-- Probe trend -->
      <div class="min-w-0">
        <div class="mb-2 flex items-baseline justify-between gap-2">
          <span class="text-[11px] font-medium text-gray-500 dark:text-gray-400">{{ t('admin.intelligence.card.probeTrend') }}</span>
          <span class="text-[10px] text-gray-400 dark:text-gray-500">{{ t('admin.intelligence.card.recentRuns', { count: item.probe.runs.length }) }}</span>
        </div>
        <ProbeTrendStrip :runs="item.probe.runs" />
      </div>

      <!-- Speed trend -->
      <div class="min-w-0">
        <div class="mb-1 flex items-baseline justify-between gap-2">
          <span class="text-[11px] font-medium text-gray-500 dark:text-gray-400">{{ t('admin.intelligence.card.speedTrend') }}</span>
          <span class="text-[10px] text-gray-400 dark:text-gray-500">{{ t('admin.intelligence.card.recentRuns', { count: item.probe.runs.length }) }}</span>
        </div>
        <SpeedTrendSparkline
          :runs="item.probe.runs"
          :avg-first-token-ms="item.probe.avg_first_token_ms"
          :p95-duration-ms="item.probe.p95_duration_ms"
        />
      </div>

      <!-- Score -->
      <div class="min-w-0">
        <div class="text-[11px] font-medium text-gray-500 dark:text-gray-400">{{ t('admin.intelligence.card.score') }}</div>
        <div class="mt-1 flex items-baseline justify-between gap-2">
          <span class="text-[24px] font-extrabold leading-none tracking-tight text-gray-900 dark:text-white" data-testid="intelligence-score">
            {{ item.probe.score === null ? '—' : item.probe.score.toFixed(1) }}
          </span>
          <span class="inline-flex items-center gap-1.5 whitespace-nowrap text-[11px] font-medium" :class="stateTextClass(item.probe.state)">
            <span class="h-1.5 w-1.5 rounded-full" :class="stateDotClass(item.probe.state)" />
            {{ t(`admin.intelligence.states.${item.probe.state}`) }}
          </span>
        </div>
        <div class="mt-2 h-1.5 w-full overflow-hidden rounded-full bg-gray-100 dark:bg-dark-700">
          <div
            class="h-full rounded-full transition-all"
            :class="stateBarClass(item.probe.state)"
            :style="{ width: `${scoreBarWidth}%` }"
          />
        </div>
        <p class="mt-1.5 truncate text-[10px] text-gray-400 dark:text-gray-500" :title="cacheHint">
          {{ cacheHint }}
        </p>
      </div>

      <!-- Animation -->
      <div class="min-w-0">
        <AnimationPreview :meta="item.animation" :model="item.target.model" :last-run="item.animation_run" />
      </div>
    </div>

    <!-- Standard audit footer -->
    <div class="mt-4 flex flex-col gap-2 border-t border-gray-100 pt-3 dark:border-dark-700 lg:flex-row lg:items-center lg:justify-between">
      <div class="flex min-w-0 flex-wrap items-center gap-2 text-[11px] text-gray-500 dark:text-gray-400">
        <span class="font-medium text-gray-600 dark:text-gray-300">{{ t('admin.intelligence.card.auditTitle') }}</span>
        <template v-if="!item.target.audit_enabled">
          <span class="rounded-full bg-gray-100 px-2 py-0.5 text-gray-500 dark:bg-dark-700 dark:text-gray-400">{{ t('admin.intelligence.card.auditDisabled') }}</span>
        </template>
        <template v-else>
          <span v-if="jobPending" class="inline-flex items-center gap-1 rounded-full bg-sky-50 px-2 py-0.5 font-medium text-sky-700 dark:bg-sky-900/30 dark:text-sky-300">
            <Icon name="refresh" size="xs" class="animate-spin motion-reduce:animate-none" />
            {{ t('admin.intelligence.card.auditPending') }}
          </span>
          <template v-if="latest">
            <span class="rounded-full px-2 py-0.5 font-medium" :class="decisionBadgeClass(latest.decision_status)">
              {{ t(`admin.intelligence.decisions.${normalizeDecision(latest.decision_status)}`) }}
            </span>
            <span v-if="latest.iq_score !== null && latest.iq_complete" class="font-semibold text-gray-700 dark:text-gray-200">
              {{ t('admin.intelligence.card.auditIQ', { score: latest.iq_score }) }}
            </span>
            <span v-else-if="latest.iq_score !== null" class="text-gray-500 dark:text-gray-400">IQ —</span>
            <span v-if="baselineIQ !== null" class="text-gray-400 dark:text-gray-500">
              {{ t('admin.intelligence.card.auditBaseline', { score: formatScoreNumber(baselineIQ) }) }}
            </span>
            <span
              v-if="latest.fingerprint_state !== 'unknown'"
              class="rounded-full px-2 py-0.5 font-medium"
              :class="fingerprintBadgeClass(latest.fingerprint_state)"
              :title="latest.fingerprint_top_model || undefined"
            >
              {{ t('admin.intelligence.card.auditFingerprint') }} · {{ t(`admin.intelligence.fingerprintStates.${latest.fingerprint_state}`) }}
            </span>
            <span v-if="latest.integrity_score !== null" class="text-gray-500 dark:text-gray-400">
              {{ t('admin.intelligence.card.auditIntegrity') }}
              {{ latest.integrity_coverage !== null
                ? t('admin.intelligence.card.auditIntegrityValue', { score: latest.integrity_score, coverage: formatPlainNumber(latest.integrity_coverage) })
                : `${latest.integrity_score}%` }}
            </span>
            <span v-if="latest.scoring_version" class="font-mono text-[10px] text-gray-400 dark:text-gray-500">{{ latest.scoring_version }}</span>
            <span class="text-gray-400 dark:text-gray-500">{{ t('admin.intelligence.card.auditTime', { time: formatTime(latest.created_at) }) }}</span>
          </template>
          <template v-else-if="!jobPending">
            <span v-if="latestJob && latestJob.status === 'error' && latestJob.error_message" class="text-rose-500 dark:text-rose-400">
              {{ t('admin.intelligence.card.auditError') }}：{{ latestJob.error_message }}
            </span>
            <span v-else>{{ t('admin.intelligence.card.noAuditYet') }}</span>
          </template>
        </template>
      </div>
      <div class="flex flex-shrink-0 flex-wrap items-center gap-1.5">
        <button
          v-if="latest"
          type="button"
          class="rounded-lg border border-gray-200 px-2.5 py-1 text-[11px] font-medium text-gray-600 transition-colors hover:bg-gray-50 dark:border-dark-600 dark:text-gray-300 dark:hover:bg-dark-700"
          @click="emit('audit-detail', { target: item.target, result: latest })"
        >
          {{ t('admin.intelligence.card.auditDetail') }}
        </button>
        <button
          v-if="canManage && item.target.enabled && item.target.audit_enabled"
          type="button"
          class="rounded-lg border border-gray-200 px-2.5 py-1 text-[11px] font-medium text-gray-600 transition-colors hover:bg-gray-50 disabled:opacity-50 dark:border-dark-600 dark:text-gray-300 dark:hover:bg-dark-700"
          :disabled="running"
          @click="run('audit')"
        >
          {{ t('admin.intelligence.card.auditRun') }}
        </button>
        <button
          v-if="canManage"
          type="button"
          class="inline-flex h-7 w-7 items-center justify-center rounded-lg border border-gray-200 text-gray-500 transition-colors hover:bg-gray-50 hover:text-gray-700 dark:border-dark-600 dark:text-gray-400 dark:hover:bg-dark-700 dark:hover:text-gray-200"
          :title="t('admin.intelligence.form.edit')"
          :aria-label="t('admin.intelligence.form.edit')"
          @click="emit('edit', item.target)"
        >
          <Icon name="cog" size="xs" />
        </button>
      </div>
    </div>
  </article>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'
import ProbeTrendStrip from './ProbeTrendStrip.vue'
import SpeedTrendSparkline from './SpeedTrendSparkline.vue'
import AnimationPreview from './AnimationPreview.vue'
import { formatIntelligenceTime } from '@/utils/intelligenceFormat'
import type { IntelligenceAuditResult, IntelligenceProbeState, IntelligenceProbeTarget, IntelligenceStatusItem } from '@/api/admin/intelligence'

const props = withDefaults(defineProps<{
  item: IntelligenceStatusItem
  canManage?: boolean
}>(), {
  canManage: false
})

const emit = defineEmits<{
  (e: 'edit', target: IntelligenceProbeTarget): void
  (e: 'audit-detail', payload: { target: IntelligenceProbeTarget; result: IntelligenceAuditResult }): void
  (e: 'run', kind: 'probe' | 'animation' | 'audit'): void
  (e: 'view-runs', target: IntelligenceProbeTarget): void
}>()

const { t, locale } = useI18n()
const running = ref(false)

async function run(kind: 'probe' | 'animation' | 'audit') {
  if (running.value) return
  running.value = true
  try {
    emit('run', kind)
    await Promise.resolve()
  } finally {
    setTimeout(() => { running.value = false }, 800)
  }
}

const latest = computed(() => props.item.audit?.latest ?? null)
const latestJob = computed(() => props.item.audit?.job ?? null)
const baselineIQ = computed(() => props.item.audit?.baseline_iq_score ?? props.item.target.baseline_iq_score ?? null)
const jobPending = computed(() => {
  const status = latestJob.value?.status
  return status === 'submitting' || status === 'queued' || status === 'running'
})

const scoreBarWidth = computed(() => {
  const score = props.item.probe.score
  if (score === null) return 0
  return Math.max(0, Math.min(100, score))
})

const cacheHint = computed(() => {
  const rate = props.item.probe.cache_rate_24h
  if (rate === null) return t('admin.intelligence.card.cacheOmitted')
  return t('admin.intelligence.card.cacheIncluded', { rate: formatPercent(rate, true) })
})

function formatPercent(value: number, withDecimal = false) {
  const pct = Math.max(0, Math.min(100, value * 100))
  if (!withDecimal && Math.abs(pct - Math.round(pct)) < 0.05) return `${Math.round(pct)}%`
  return `${pct.toFixed(1)}%`
}

function formatScoreNumber(value: number) {
  return Number.isInteger(value) ? String(value) : value.toFixed(1)
}

function formatPlainNumber(value: number) {
  return Number.isInteger(value) ? String(value) : value.toFixed(1)
}

function formatTime(value: string) {
  return formatIntelligenceTime(value, locale?.value)
}

function intervalLabel(seconds: number) {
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

function normalizeState(state: string): IntelligenceProbeState | string {
  return state || 'observing'
}

function stateTextClass(state: string) {
  switch (normalizeState(state)) {
    case 'stable': return 'text-emerald-600 dark:text-emerald-400'
    case 'fluctuating': return 'text-amber-600 dark:text-amber-400'
    case 'risky':
    case 'request_error': return 'text-rose-600 dark:text-rose-400'
    default: return 'text-gray-500 dark:text-gray-400'
  }
}

function stateDotClass(state: string) {
  switch (normalizeState(state)) {
    case 'stable': return 'bg-emerald-500'
    case 'fluctuating': return 'bg-amber-400'
    case 'risky':
    case 'request_error': return 'bg-rose-500'
    default: return 'bg-gray-400'
  }
}

function stateBarClass(state: string) {
  switch (normalizeState(state)) {
    case 'stable': return 'bg-emerald-500'
    case 'fluctuating': return 'bg-amber-400'
    case 'risky':
    case 'request_error': return 'bg-rose-500'
    default: return 'bg-gray-300 dark:bg-dark-600'
  }
}

function normalizeDecision(status: string) {
  switch (status) {
    case 'normal':
    case 'observing':
    case 'degraded':
    case 'watered':
    case 'incomplete':
    case 'error':
      return status
    default:
      return 'incomplete'
  }
}

function decisionBadgeClass(status: string) {
  switch (normalizeDecision(status)) {
    case 'normal': return 'bg-emerald-50 text-emerald-700 dark:bg-emerald-900/30 dark:text-emerald-300'
    case 'degraded': return 'bg-rose-50 text-rose-700 dark:bg-rose-900/30 dark:text-rose-300'
    case 'watered': return 'bg-orange-50 text-orange-700 dark:bg-orange-900/30 dark:text-orange-300'
    case 'observing':
    case 'incomplete': return 'bg-amber-50 text-amber-700 dark:bg-amber-900/30 dark:text-amber-300'
    case 'error': return 'bg-rose-50 text-rose-700 dark:bg-rose-900/30 dark:text-rose-300'
    default: return 'bg-gray-100 text-gray-600 dark:bg-dark-700 dark:text-gray-300'
  }
}

function fingerprintBadgeClass(state: string) {
  switch (state) {
    case 'match': return 'bg-emerald-50 text-emerald-700 dark:bg-emerald-900/30 dark:text-emerald-300'
    case 'mismatch': return 'bg-rose-50 text-rose-700 dark:bg-rose-900/30 dark:text-rose-300'
    case 'inconclusive': return 'bg-amber-50 text-amber-700 dark:bg-amber-900/30 dark:text-amber-300'
    default: return 'bg-gray-100 text-gray-600 dark:bg-dark-700 dark:text-gray-300'
  }
}
</script>
