<template>
  <span
    v-if="state !== 'unknown'"
    :class="['inline-block h-1.5 w-1.5 shrink-0 rounded-full', dotClass]"
    role="img"
    :aria-label="label"
    :title="label"
    :data-health="state"
    data-test="group-health-dot"
  />
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { GroupHealthState } from '@/utils/groupMonitorHealth'

const props = withDefaults(defineProps<{ state?: GroupHealthState }>(), {
  state: 'unknown'
})

const { t } = useI18n()

const dotClass = computed(() => {
  switch (props.state) {
    case 'healthy':
      return 'bg-emerald-500'
    case 'degraded':
      return 'bg-amber-500'
    case 'failed':
      return 'bg-red-500'
    default:
      return 'bg-gray-300 dark:bg-dark-500'
  }
})

const label = computed(() => t(`keys.groupHealth.${props.state}`))
</script>
