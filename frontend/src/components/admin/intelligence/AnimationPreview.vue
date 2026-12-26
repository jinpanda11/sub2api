<template>
  <div class="flex w-full flex-col gap-2">
    <div
      v-if="meta"
      class="group relative h-[124px] w-full overflow-hidden rounded-2xl border border-gray-200 bg-gradient-to-br from-sky-50 to-emerald-50 dark:border-dark-600 dark:from-dark-700 dark:to-dark-800"
    >
      <iframe
        v-if="html"
        :srcdoc="html"
        sandbox="allow-scripts"
        referrerpolicy="no-referrer"
        loading="lazy"
        class="pointer-events-none h-full w-full border-0"
        :title="t('admin.intelligence.card.animationTitle')"
      />
      <div v-if="loading" class="absolute inset-0 flex items-center justify-center text-xs text-gray-500 dark:text-gray-400">
        {{ t('admin.intelligence.card.animationLoading') }}
      </div>
      <button
        type="button"
        class="absolute inset-0 flex items-end justify-end bg-gradient-to-t from-black/30 via-transparent to-transparent p-2 opacity-0 transition-opacity focus-visible:opacity-100 group-hover:opacity-100"
        :aria-label="t('admin.intelligence.card.animationOpen')"
        :title="t('admin.intelligence.card.animationOpen')"
        @click="openDialog"
      >
        <span class="rounded-md bg-white/90 px-2 py-1 text-[11px] font-medium text-gray-700 shadow-sm">
          {{ t('admin.intelligence.card.animationOpen') }}
        </span>
      </button>
    </div>
    <div
      v-else
      class="flex h-[124px] w-full flex-col items-center justify-center gap-1 rounded-2xl border border-dashed px-3 text-center text-xs"
      :class="lastRun && lastRun.outcome === 'error'
        ? 'border-rose-200 bg-rose-50/70 text-rose-600 dark:border-rose-800 dark:bg-rose-900/20 dark:text-rose-300'
        : 'border-gray-200 bg-gray-50 text-gray-400 dark:border-dark-600 dark:bg-dark-800/50 dark:text-gray-500'"
      :data-testid="`animation-status-${model}`"
    >
      <template v-if="lastRun && lastRun.outcome === 'error'">
        <span class="line-clamp-3 break-words">
          {{ t('admin.intelligence.card.animationFailed', { error: lastRun.error_message || lastRun.error_kind || '—' }) }}
        </span>
        <span class="text-[10px] text-gray-400 dark:text-gray-500">{{ shortDate(lastRun.created_at) }}</span>
      </template>
      <template v-else-if="lastRun && lastRun.outcome === 'pass'">
        {{ t('admin.intelligence.card.animationArtifactMissing') }}
      </template>
      <template v-else>
        {{ t('admin.intelligence.card.animationEmpty') }}
      </template>
    </div>
    <div v-if="meta" class="flex items-center justify-between gap-2 text-[11px] text-gray-500 dark:text-gray-400">
      <span>{{ t('admin.intelligence.card.animationTitle') }} · {{ shortDate(meta.created_at) }}</span>
      <span v-if="loadError" class="text-rose-500">{{ loadError }}</span>
    </div>
    <BaseDialog
      :show="dialogOpen"
      :title="t('admin.intelligence.card.animationDialogTitle', { model })"
      width="wide"
      @close="dialogOpen = false"
    >
      <div class="overflow-hidden rounded-2xl border border-gray-200 bg-white dark:border-dark-600 dark:bg-dark-900">
        <iframe
          v-if="html"
          :srcdoc="html"
          sandbox="allow-scripts"
          referrerpolicy="no-referrer"
          class="h-[62vh] max-h-[720px] w-full border-0"
          :title="t('admin.intelligence.card.animationTitle')"
        />
        <div v-else class="flex h-60 items-center justify-center text-sm text-gray-500 dark:text-gray-400">
          {{ loading ? t('admin.intelligence.card.animationLoading') : t('admin.intelligence.card.animationEmpty') }}
        </div>
      </div>
    </BaseDialog>
  </div>
</template>

<script setup lang="ts">
import { ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import { intelligenceAPI, type IntelligenceArtifactMeta, type IntelligenceProbePoint } from '@/api/admin/intelligence'

const props = defineProps<{
  meta: IntelligenceArtifactMeta | null
  model: string
  lastRun?: IntelligenceProbePoint | null
}>()

const { t } = useI18n()
const html = ref('')
const loading = ref(false)
const loadError = ref('')
const dialogOpen = ref(false)

let loadSeq = 0

async function loadArtifact(id: number) {
  const seq = ++loadSeq
  loading.value = true
  loadError.value = ''
  html.value = ''
  try {
    const artifact = await intelligenceAPI.artifact(id)
    if (seq !== loadSeq) return
    html.value = artifact.html || ''
  } catch {
    if (seq !== loadSeq) return
    loadError.value = '—'
  } finally {
    if (seq === loadSeq) loading.value = false
  }
}

watch(
  () => props.meta?.id ?? 0,
  (id) => {
    if (id > 0) {
      void loadArtifact(id)
    } else {
      loadSeq += 1
      html.value = ''
      loading.value = false
      loadError.value = ''
    }
  },
  { immediate: true }
)

function openDialog() {
  if (!html.value) return
  dialogOpen.value = true
}

function shortDate(value: string) {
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
