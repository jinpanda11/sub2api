<template>
  <BaseDialog :show="show" :title="dialogTitle" width="wide" @close="emit('close')">
    <div class="space-y-3">
      <p class="text-xs text-gray-500 dark:text-gray-400">{{ t('admin.intelligence.runs.hint') }}</p>

      <div v-if="loading" class="flex h-36 items-center justify-center text-sm text-gray-500 dark:text-gray-400">
        {{ t('common.loading') }}
      </div>
      <div v-else-if="error" class="rounded-xl border border-rose-200 bg-rose-50 p-3 text-xs text-rose-700 dark:border-rose-800 dark:bg-rose-900/20 dark:text-rose-300">
        <div class="flex items-center justify-between gap-3">
          <span>{{ error }}</span>
          <button type="button" class="rounded-lg border border-rose-300 px-2 py-1 dark:border-rose-700" @click="load">
            {{ t('admin.intelligence.retry') }}
          </button>
        </div>
      </div>
      <div v-else-if="!detections.length && !runs.length" class="rounded-xl border border-dashed border-gray-200 p-8 text-center text-sm text-gray-500 dark:border-dark-600 dark:text-gray-400">
        {{ t('admin.intelligence.runs.empty') }}
      </div>

      <!-- Detection rounds: one card per round with the answered X/N tally. -->
      <div v-else-if="detections.length" class="max-h-[65vh] space-y-2 overflow-y-auto pr-1">
        <article
          v-for="detection in detections"
          :key="detection.id"
          class="rounded-xl border border-gray-200 bg-gray-50/50 p-3 dark:border-dark-600 dark:bg-dark-700/30"
          data-testid="detection-card"
        >
          <header class="flex flex-wrap items-center gap-x-3 gap-y-1">
            <span class="text-sm font-semibold text-gray-900 dark:text-white" data-testid="detection-tally">
              {{ t('admin.intelligence.runs.detectionTally', { correct: detection.correct_count, total: detection.question_count }) }}
            </span>
            <span class="text-[11px] text-gray-500 dark:text-gray-400">{{ formatTime(detection.created_at) }}</span>
            <span class="text-[11px] text-gray-400 dark:text-gray-500">
              {{ t('admin.intelligence.runs.detectionDuration', { duration: secondsLabel(detection.duration_ms) }) }}
            </span>
            <span v-if="detection.error_count > 0" class="text-[11px] text-amber-600 dark:text-amber-400">
              {{ t('admin.intelligence.runs.detectionErrors', { count: detection.error_count }) }}
            </span>
            <button
              type="button"
              class="ml-auto rounded-lg border border-gray-300 px-2 py-1 text-[11px] text-gray-600 hover:bg-gray-100 dark:border-dark-600 dark:text-gray-300 dark:hover:bg-dark-700"
              data-testid="detection-toggle"
              @click="toggleDetection(detection.id)"
            >
              {{ expandedId === detection.id ? t('admin.intelligence.runs.collapseQuestions') : t('admin.intelligence.runs.expandQuestions') }}
            </button>
          </header>

          <div v-if="expandedId === detection.id" class="mt-2 space-y-2" data-testid="detection-details">
            <div v-if="detailsLoading" class="text-xs text-gray-500 dark:text-gray-400">{{ t('common.loading') }}</div>
            <article
              v-for="run in expandedRuns"
              :key="run.id"
              class="rounded-lg border border-gray-200 bg-white/60 p-2 dark:border-dark-600 dark:bg-dark-800/40"
            >
              <header class="flex flex-wrap items-center gap-x-2 gap-y-1">
                <span class="rounded-full px-2 py-0.5 text-[11px] font-medium" :class="outcomeClass(run.outcome)">
                  {{ t(`admin.intelligence.outcomes.${run.outcome}`) }}
                </span>
                <span class="text-[11px] text-gray-500 dark:text-gray-400">{{ formatTime(run.created_at) }}</span>
                <span class="text-[11px] text-gray-400 dark:text-gray-500">
                  {{ t('admin.intelligence.runs.duration', { duration: secondsLabel(run.duration_ms) }) }}
                </span>
              </header>
              <dl class="mt-1.5 space-y-1 text-xs">
                <div class="flex gap-1.5">
                  <dt class="flex-shrink-0 font-medium text-gray-500 dark:text-gray-400">{{ t('admin.intelligence.runs.question') }}：</dt>
                  <dd class="min-w-0 whitespace-pre-wrap break-words text-gray-800 dark:text-gray-100">{{ run.question_prompt || '—' }}</dd>
                </div>
                <div class="flex flex-wrap gap-x-5 gap-y-1">
                  <div class="flex gap-1.5">
                    <dt class="flex-shrink-0 font-medium text-gray-500 dark:text-gray-400">{{ t('admin.intelligence.runs.expected') }}：</dt>
                    <dd class="font-semibold text-emerald-700 dark:text-emerald-300">{{ run.expected_answer || '—' }}</dd>
                  </div>
                  <div class="flex gap-1.5">
                    <dt class="flex-shrink-0 font-medium text-gray-500 dark:text-gray-400">{{ t('admin.intelligence.runs.answer') }}：</dt>
                    <dd class="font-semibold text-gray-800 dark:text-gray-100">{{ run.answer_text || '—' }}</dd>
                  </div>
                </div>
                <div v-if="run.error_message" class="text-rose-600 dark:text-rose-400">
                  {{ t('admin.intelligence.runs.error') }}：{{ run.error_message }}
                </div>
                <details v-if="run.raw_response" class="text-[11px] text-gray-500 dark:text-gray-400">
                  <summary class="cursor-pointer select-none">{{ t('admin.intelligence.runs.raw') }}</summary>
                  <pre class="mt-1 max-h-44 overflow-auto whitespace-pre-wrap break-all rounded-lg bg-gray-100 p-2 font-mono text-[10px] text-gray-600 dark:bg-dark-900 dark:text-gray-300">{{ run.raw_response }}</pre>
                </details>
              </dl>
            </article>
          </div>
        </article>
      </div>

      <!-- Legacy fallback: single-question records from before the detection table. -->
      <div v-else class="max-h-[65vh] space-y-2 overflow-y-auto pr-1">
        <article
          v-for="run in runs"
          :key="run.id"
          class="rounded-xl border border-gray-200 bg-gray-50/50 p-3 dark:border-dark-600 dark:bg-dark-700/30"
        >
          <header class="flex flex-wrap items-center gap-x-2 gap-y-1">
            <span class="rounded-full px-2 py-0.5 text-[11px] font-medium" :class="outcomeClass(run.outcome)">
              {{ t(`admin.intelligence.outcomes.${run.outcome}`) }}
            </span>
            <span class="text-[11px] text-gray-500 dark:text-gray-400">{{ formatTime(run.created_at) }}</span>
            <span class="text-[11px] text-gray-400 dark:text-gray-500">
              {{ t('admin.intelligence.runs.duration', { duration: secondsLabel(run.duration_ms) }) }}
            </span>
          </header>
          <dl class="mt-2 space-y-1.5 text-xs">
            <div class="flex gap-1.5">
              <dt class="flex-shrink-0 font-medium text-gray-500 dark:text-gray-400">{{ t('admin.intelligence.runs.question') }}：</dt>
              <dd class="min-w-0 whitespace-pre-wrap text-gray-800 dark:text-gray-100">{{ run.question_prompt || '—' }}</dd>
            </div>
            <div class="flex flex-wrap gap-x-5 gap-y-1">
              <div class="flex gap-1.5">
                <dt class="flex-shrink-0 font-medium text-gray-500 dark:text-gray-400">{{ t('admin.intelligence.runs.expected') }}：</dt>
                <dd class="font-semibold text-emerald-700 dark:text-emerald-300">{{ run.expected_answer || '—' }}</dd>
              </div>
              <div class="flex gap-1.5">
                <dt class="flex-shrink-0 font-medium text-gray-500 dark:text-gray-400">{{ t('admin.intelligence.runs.answer') }}：</dt>
                <dd class="font-semibold text-gray-800 dark:text-gray-100">{{ run.answer_text || '—' }}</dd>
              </div>
            </div>
            <div v-if="run.error_message" class="text-rose-600 dark:text-rose-400">
              {{ t('admin.intelligence.runs.error') }}：{{ run.error_message }}
            </div>
            <details v-if="run.raw_response" class="text-[11px] text-gray-500 dark:text-gray-400">
              <summary class="cursor-pointer select-none">{{ t('admin.intelligence.runs.raw') }}</summary>
              <pre class="mt-1 max-h-44 overflow-auto whitespace-pre-wrap break-all rounded-lg bg-gray-100 p-2 font-mono text-[10px] text-gray-600 dark:bg-dark-900 dark:text-gray-300">{{ run.raw_response }}</pre>
            </details>
          </dl>
        </article>
      </div>
    </div>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import {
  intelligenceAPI,
  type IntelligenceDetection,
  type IntelligenceProbeRunDetail,
  type IntelligenceProbeTarget
} from '@/api/admin/intelligence'
import { extractApiErrorMessage } from '@/utils/apiError'
import { formatIntelligenceTime } from '@/utils/intelligenceFormat'

const props = defineProps<{
  show: boolean
  target: IntelligenceProbeTarget | null
}>()

const emit = defineEmits<{
  (e: 'close'): void
}>()

const { t, locale } = useI18n()
const runs = ref<IntelligenceProbeRunDetail[]>([])
const detections = ref<IntelligenceDetection[]>([])
const loading = ref(false)
const error = ref('')
const expandedId = ref<number | null>(null)
const expandedRuns = ref<IntelligenceProbeRunDetail[]>([])
const detailsLoading = ref(false)
let loadSeq = 0
let detailSeq = 0

const dialogTitle = computed(() => t('admin.intelligence.runs.title', {
  group: props.target?.group_name || `#${props.target?.group_id ?? ''}`,
  model: props.target?.model || ''
}))

async function load() {
  const target = props.target
  if (!target) return
  const seq = ++loadSeq
  loading.value = true
  error.value = ''
  expandedId.value = null
  expandedRuns.value = []
  try {
    const [detectionItems, runItems] = await Promise.all([
      intelligenceAPI.detections(target.id, 20),
      intelligenceAPI.runs(target.id, 'reasoning', 50)
    ])
    if (seq !== loadSeq) return
    detections.value = detectionItems
    runs.value = runItems
  } catch (err) {
    if (seq !== loadSeq) return
    detections.value = []
    runs.value = []
    error.value = extractApiErrorMessage(err, t('admin.intelligence.runs.loadFailed'))
  } finally {
    if (seq === loadSeq) loading.value = false
  }
}

async function toggleDetection(detectionID: number) {
  if (expandedId.value === detectionID) {
    expandedId.value = null
    expandedRuns.value = []
    return
  }
  expandedId.value = detectionID
  const seq = ++detailSeq
  detailsLoading.value = true
  expandedRuns.value = []
  try {
    const items = await intelligenceAPI.runs(props.target?.id ?? 0, 'reasoning', 50, detectionID)
    if (seq !== detailSeq) return
    expandedRuns.value = items
  } catch {
    if (seq !== detailSeq) return
    expandedRuns.value = []
  } finally {
    if (seq === detailSeq) detailsLoading.value = false
  }
}

watch(
  () => [props.show, props.target?.id] as const,
  ([visible]) => {
    if (visible && props.target) {
      void load()
    } else {
      loadSeq += 1
      detailSeq += 1
      detections.value = []
      runs.value = []
      expandedId.value = null
      expandedRuns.value = []
      error.value = ''
      loading.value = false
    }
  },
  { immediate: true }
)

function outcomeClass(outcome: string) {
  if (outcome === 'pass') return 'bg-emerald-50 text-emerald-700 dark:bg-emerald-900/30 dark:text-emerald-300'
  if (outcome === 'wrong') return 'bg-rose-50 text-rose-700 dark:bg-rose-900/30 dark:text-rose-300'
  return 'bg-amber-50 text-amber-700 dark:bg-amber-900/30 dark:text-amber-300'
}

function secondsLabel(ms: number) {
  return `${(Math.max(0, ms) / 1000).toFixed(1)}s`
}

function formatTime(value: string) {
  return formatIntelligenceTime(value, locale?.value, { year: 'numeric', second: '2-digit' })
}
</script>
