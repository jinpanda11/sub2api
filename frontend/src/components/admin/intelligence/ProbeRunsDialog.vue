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
      <div v-else-if="!runs.length" class="rounded-xl border border-dashed border-gray-200 p-8 text-center text-sm text-gray-500 dark:border-dark-600 dark:text-gray-400">
        {{ t('admin.intelligence.runs.empty') }}
      </div>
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
            <span v-if="run.first_token_ms !== null" class="text-[11px] text-gray-400 dark:text-gray-500">
              {{ t('admin.intelligence.runs.firstToken', { duration: secondsLabel(run.first_token_ms) }) }}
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
import { intelligenceAPI, type IntelligenceProbeRunDetail, type IntelligenceProbeTarget } from '@/api/admin/intelligence'
import { extractApiErrorMessage } from '@/utils/apiError'

const props = defineProps<{
  show: boolean
  target: IntelligenceProbeTarget | null
}>()

const emit = defineEmits<{
  (e: 'close'): void
}>()

const { t } = useI18n()
const runs = ref<IntelligenceProbeRunDetail[]>([])
const loading = ref(false)
const error = ref('')
let loadSeq = 0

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
  try {
    const items = await intelligenceAPI.runs(target.id, 'reasoning', 50)
    if (seq !== loadSeq) return
    runs.value = items
  } catch (err) {
    if (seq !== loadSeq) return
    runs.value = []
    error.value = extractApiErrorMessage(err, t('admin.intelligence.runs.loadFailed'))
  } finally {
    if (seq === loadSeq) loading.value = false
  }
}

watch(
  () => [props.show, props.target?.id] as const,
  ([visible]) => {
    if (visible && props.target) {
      void load()
    } else {
      loadSeq += 1
      runs.value = []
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
  const d = new Date(value)
  if (Number.isNaN(d.getTime())) return '—'
  return new Intl.DateTimeFormat('zh-CN', {
    timeZone: 'Asia/Shanghai',
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
    hour12: false
  }).format(d)
}
</script>
