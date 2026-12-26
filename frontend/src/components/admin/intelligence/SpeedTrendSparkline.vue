<template>
  <div>
    <div v-if="hasSpeedRuns" class="intel-speed-chart">
      <svg :viewBox="`0 0 ${width} ${height}`" class="h-14 w-full overflow-visible" role="img" :aria-label="t('admin.intelligence.card.speedTrend')">
        <line :x1="0" :y1="height - pad" :x2="width" :y2="height - pad" class="stroke-gray-200 dark:stroke-dark-600" stroke-width="1" />
        <polyline
          v-for="(segment, idx) in segments"
          :key="idx"
          :points="segment"
          fill="none"
          class="stroke-blue-500"
          stroke-width="1.6"
          stroke-linejoin="round"
          stroke-linecap="round"
        />
        <template v-for="point in points" :key="point.index">
          <circle
            v-if="point.value !== null"
            :cx="point.x"
            :cy="point.y"
            :r="point.slow ? 3 : 2"
            :class="point.slow ? 'fill-amber-400' : 'fill-blue-500'"
          >
            <title>{{ point.tooltip }}</title>
          </circle>
        </template>
      </svg>
    </div>
    <span v-else class="text-xs text-gray-400 dark:text-gray-500">{{ t('admin.intelligence.card.noSpeedData') }}</span>
    <div v-if="hasSpeedRuns" class="mt-1 flex flex-wrap items-center gap-x-2 text-[11px] text-gray-500 dark:text-gray-400">
      <span>{{ t('admin.intelligence.card.firstTokenAvg', { value: secondsLabel(avgFirstTokenMs) }) }}</span>
      <span aria-hidden="true">·</span>
      <span>{{ t('admin.intelligence.card.completionP95', { value: secondsLabel(p95DurationMs) }) }}</span>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { IntelligenceProbePoint } from '@/api/admin/intelligence'

const props = defineProps<{
  runs: IntelligenceProbePoint[]
  avgFirstTokenMs: number
  p95DurationMs: number
}>()

const { t } = useI18n()

const width = 220
const height = 56
const pad = 4

interface ChartPoint {
  index: number
  x: number
  y: number
  value: number | null
  slow: boolean
  tooltip: string
}

const hasSpeedRuns = computed(() => props.runs.some((run) => run.outcome !== 'error' && run.duration_ms > 0))

const points = computed<ChartPoint[]>(() => {
  const runs = props.runs
  if (!runs.length) return []
  const values = runs.map((run) => (run.outcome !== 'error' && run.duration_ms > 0 ? run.duration_ms : null))
  const valid = values.filter((v): v is number => v !== null)
  const min = valid.length ? Math.min(...valid) : 0
  const max = valid.length ? Math.max(...valid) : 1
  const span = max - min
  const stepX = runs.length > 1 ? width / (runs.length - 1) : 0
  return runs.map((run, index) => {
    const value = values[index]
    const x = runs.length > 1 ? index * stepX : width / 2
    let y = height / 2
    if (value !== null) {
      const ratio = span > 0 ? (value - min) / span : 0.5
      // Larger duration is slower and must sit lower in the chart.
      y = pad + ratio * (height - pad * 2)
    }
    const time = formatTime(run.created_at)
    const duration = value === null ? '—' : `${(value / 1000).toFixed(1)}s`
    return {
      index,
      x,
      y,
      value,
      slow: value !== null && value > 30000,
      tooltip: `${time} · ${duration}`
    }
  })
})

const segments = computed(() => {
  const result: string[] = []
  let current: string[] = []
  for (const point of points.value) {
    if (point.value === null) {
      if (current.length > 0) {
        result.push(current.join(' '))
        current = []
      }
      continue
    }
    current.push(`${point.x.toFixed(1)},${point.y.toFixed(1)}`)
  }
  if (current.length > 0) result.push(current.join(' '))
  return result
})

function secondsLabel(ms: number) {
  return (Math.max(0, ms) / 1000).toFixed(1)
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
