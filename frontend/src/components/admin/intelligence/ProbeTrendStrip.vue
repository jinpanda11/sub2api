<template>
  <div v-if="runs.length" class="flex flex-wrap items-center gap-[3px]" role="img" :aria-label="ariaLabel">
    <span
      v-for="run in runs"
      :key="run.id"
      class="probe-dot inline-block h-[5px] w-[5px] rounded-full"
      :class="dotClass(run)"
      :title="tooltip(run)"
    />
  </div>
  <span v-else class="text-xs text-gray-400 dark:text-gray-500">{{ t('admin.intelligence.card.noRuns') }}</span>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { IntelligenceProbePoint } from '@/api/admin/intelligence'

defineProps<{
  runs: IntelligenceProbePoint[]
}>()

const { t } = useI18n()

const ariaLabel = computed(() => t('admin.intelligence.card.probeTrend'))

function dotClass(run: IntelligenceProbePoint) {
  if (run.outcome === 'pass') return 'bg-emerald-500'
  if (run.outcome === 'wrong') return 'bg-rose-500'
  return 'bg-amber-400'
}

function tooltip(run: IntelligenceProbePoint) {
  const time = formatTime(run.created_at)
  const outcome = t(`admin.intelligence.outcomes.${run.outcome}`)
  const duration = run.outcome === 'error' && run.duration_ms <= 0 ? '' : ` · ${(run.duration_ms / 1000).toFixed(1)}s`
  const error = run.error_message ? ` · ${run.error_message}` : ''
  return `${time} · ${outcome}${duration}${error}`
}

function formatTime(value: string) {
  const d = new Date(value)
  if (Number.isNaN(d.getTime())) return '—'
  return new Intl.DateTimeFormat('zh-CN', {
    timeZone: 'Asia/Shanghai',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    hour12: false
  }).format(d)
}
</script>
