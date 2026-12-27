<template>
  <div class="flex w-full flex-col gap-2">
    <div
      v-if="meta"
      class="group relative h-[124px] w-full overflow-hidden rounded-2xl border border-gray-200 bg-gradient-to-br from-sky-50 to-emerald-50 dark:border-dark-600 dark:from-dark-700 dark:to-dark-800"
    >
      <iframe
        v-if="hasContent"
        :src="renderSrc || undefined"
        :srcdoc="renderSrc ? undefined : html"
        @error="handleFrameError"
        sandbox="allow-scripts"
        referrerpolicy="no-referrer"
        class="pointer-events-none h-full w-full border-0"
        :title="t('admin.intelligence.card.animationTitle')"
      />
      <div v-if="loading" class="absolute inset-0 flex items-center justify-center text-xs text-gray-500 dark:text-gray-400">
        {{ t('admin.intelligence.card.animationLoading') }}
      </div>
      <div
        v-else-if="!hasContent"
        class="absolute inset-0 flex items-center justify-center px-3 text-center text-xs"
        :class="loadError
          ? 'text-rose-600 dark:text-rose-300'
          : 'text-gray-500 dark:text-gray-400'"
      >
        {{ loadError || t('admin.intelligence.card.animationArtifactMissing') }}
      </div>
      <button
        v-if="hasContent"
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
        <span class="text-[10px] text-gray-400 dark:text-gray-500">{{ formatTime(lastRun.created_at) }}</span>
      </template>
      <template v-else-if="lastRun && lastRun.outcome === 'pass'">
        {{ t('admin.intelligence.card.animationArtifactMissing') }}
      </template>
      <template v-else>
        {{ t('admin.intelligence.card.animationEmpty') }}
      </template>
    </div>
    <div v-if="meta" class="flex flex-wrap items-center justify-between gap-2 text-[11px] text-gray-500 dark:text-gray-400">
      <span>{{ t('admin.intelligence.card.animationTitle') }} · {{ formatTime(meta.created_at) }}</span>
      <button
        v-if="showRetry"
        type="button"
        class="rounded-md border border-gray-200 px-1.5 py-0.5 text-[10px] font-medium text-gray-600 transition-colors hover:bg-gray-50 dark:border-dark-600 dark:text-gray-300 dark:hover:bg-dark-700"
        data-testid="animation-retry"
        @click="retry"
      >
        {{ t('admin.intelligence.retry') }}
      </button>
    </div>
    <div
      v-if="latestFailure"
      class="flex flex-col gap-0.5 rounded-xl border border-rose-200 bg-rose-50/70 px-2.5 py-1.5 text-[11px] text-rose-600 dark:border-rose-800 dark:bg-rose-900/20 dark:text-rose-300"
      data-testid="animation-latest-failure"
    >
      <span class="line-clamp-2 break-words">
        {{ t('admin.intelligence.card.animationFailed', { error: latestFailure.error_message || latestFailure.error_kind || '—' }) }}
      </span>
      <span class="text-[10px] text-gray-400 dark:text-gray-500">{{ formatTime(latestFailure.created_at) }}</span>
    </div>
    <BaseDialog
      :show="dialogOpen"
      :title="t('admin.intelligence.card.animationDialogTitle', { model })"
      width="wide"
      @close="dialogOpen = false"
    >
      <div class="space-y-2">
        <div
          v-if="latestFailure"
          class="flex flex-col gap-0.5 rounded-xl border border-rose-200 bg-rose-50/70 px-3 py-2 text-xs text-rose-600 dark:border-rose-800 dark:bg-rose-900/20 dark:text-rose-300"
          data-testid="animation-dialog-latest-failure"
        >
          <span class="break-words">
            {{ t('admin.intelligence.card.animationFailed', { error: latestFailure.error_message || latestFailure.error_kind || '—' }) }}
          </span>
          <span class="text-[10px] text-gray-400 dark:text-gray-500">{{ formatTime(latestFailure.created_at) }}</span>
        </div>
        <div class="overflow-hidden rounded-2xl border border-gray-200 bg-white dark:border-dark-600 dark:bg-dark-900">
          <iframe
            v-if="hasContent"
            :src="renderSrc || undefined"
            :srcdoc="renderSrc ? undefined : html"
            @error="handleFrameError"
            sandbox="allow-scripts"
            referrerpolicy="no-referrer"
            class="h-[62vh] max-h-[720px] w-full border-0"
            :title="t('admin.intelligence.card.animationTitle')"
          />
          <div v-else class="flex h-60 items-center justify-center text-sm text-gray-500 dark:text-gray-400">
            {{ loading ? t('admin.intelligence.card.animationLoading') : (loadError || t('admin.intelligence.card.animationEmpty')) }}
          </div>
        </div>
      </div>
    </BaseDialog>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import { intelligenceAPI, type IntelligenceArtifact, type IntelligenceArtifactMeta, type IntelligenceProbePoint } from '@/api/admin/intelligence'
import { buildApiUrl } from '@/api/url'
import { formatIntelligenceTime } from '@/utils/intelligenceFormat'

const props = defineProps<{
  meta: IntelligenceArtifactMeta | null
  model: string
  lastRun?: IntelligenceProbePoint | null
}>()

const { t, locale } = useI18n()
const html = ref('')
const renderUrl = ref('')
const loading = ref(false)
const loadError = ref('')
const dialogOpen = ref(false)

let loadSeq = 0
let frameRetryCount = 0
let tokenTimer: ReturnType<typeof setTimeout> | undefined
let tokenRefreshAttempts = 0
let lastAutoRefreshAt = 0
let disposed = false
const TOKEN_REFRESH_MIN_INTERVAL_MS = 30 * 1000

const hasContent = computed(() => Boolean(renderUrl.value || html.value))
const renderSrc = computed(() => (renderUrl.value ? buildApiUrl(renderUrl.value) : ''))

function clearTokenTimer() {
  if (tokenTimer !== undefined) {
    clearTimeout(tokenTimer)
    tokenTimer = undefined
  }
}

function renderTokenExpiryMs(url: string): number | null {
  if (!url) return null
  try {
    const parsed = new URL(url, typeof window !== 'undefined' ? window.location.origin : 'http://localhost')
    const token = parsed.searchParams.get('token') || ''
    // Server token format: "<userID>.<exp>.<sig>" (userID 0 = admin/unbound).
    // Legacy/simple tokens ("<exp>.<sig>") are tolerated by falling back to [0].
    const parts = token.split('.')
    const exp = Number(parts.length >= 3 ? parts[1] : parts[0])
    return Number.isFinite(exp) && exp > 0 ? exp * 1000 : null
  } catch {
    return null
  }
}

function fallbackToSrcdoc() {
  if (renderUrl.value) {
    renderUrl.value = ''
  }
  clearTokenTimer()
}

function scheduleTokenRefresh(id: number, url: string) {
  clearTokenTimer()
  if (disposed) return
  const expiry = renderTokenExpiryMs(url)
  if (!expiry) return
  // Refresh at least 5 minutes before expiry, and at least every 15 minutes,
  // so client clock skew cannot let the server-side token expire unnoticed.
  const delay = Math.min(
    Math.max(0, expiry - 5 * 60 * 1000 - Date.now()),
    15 * 60 * 1000
  )
  const trigger = () => {
    if (disposed) return
    if (tokenRefreshAttempts >= 1 || (lastAutoRefreshAt > 0 && Date.now() - lastAutoRefreshAt < TOKEN_REFRESH_MIN_INTERVAL_MS)) {
      fallbackToSrcdoc()
      return
    }
    tokenRefreshAttempts += 1
    lastAutoRefreshAt = Date.now()
    void refreshArtifact(id).then((ok) => {
      if (!ok) fallbackToSrcdoc()
    })
  }
  tokenTimer = setTimeout(trigger, Math.max(0, delay))
}

function applyArtifact(artifact: IntelligenceArtifact, id: number) {
  if (disposed) return
  const previousRenderUrl = renderUrl.value
  if (artifact.html) html.value = artifact.html
  if (artifact.render_url) {
    renderUrl.value = artifact.render_url
    if (artifact.render_url !== previousRenderUrl) tokenRefreshAttempts = 0
    scheduleTokenRefresh(id, artifact.render_url)
  } else {
    renderUrl.value = ''
    clearTokenTimer()
  }
}

const showRetry = computed(() => Boolean(props.meta) && !loading.value && !hasContent.value)

const latestFailure = computed(() => {
  const run = props.lastRun
  const meta = props.meta
  if (!run || !meta || run.outcome !== 'error') return null
  const runAt = Date.parse(run.created_at)
  const metaAt = Date.parse(meta.created_at)
  if (Number.isNaN(runAt) || Number.isNaN(metaAt)) return null
  return runAt > metaAt ? run : null
})

async function loadArtifact(id: number) {
  const seq = ++loadSeq
  loading.value = true
  loadError.value = ''
  html.value = ''
  renderUrl.value = ''
  try {
    const artifact = await intelligenceAPI.artifact(id)
    if (seq !== loadSeq || disposed) return
    applyArtifact(artifact, id)
  } catch {
    if (seq !== loadSeq || disposed) return
    loadError.value = t('admin.intelligence.card.animationLoadFailed')
  } finally {
    if (seq === loadSeq) loading.value = false
  }
}

function retry() {
  const id = props.meta?.id ?? 0
  if (id > 0) {
    frameRetryCount = 0
    tokenRefreshAttempts = 0
    lastAutoRefreshAt = 0
    void loadArtifact(id)
  }
}

async function refreshArtifact(id: number): Promise<boolean> {
  if (!id || loading.value || disposed) return false
  try {
    const artifact = await intelligenceAPI.artifact(id)
    if ((props.meta?.id ?? 0) !== id || disposed) return false
    applyArtifact(artifact, id)
    loadError.value = ''
    return true
  } catch {
    return false
  }
}

function handleFrameError() {
  const id = props.meta?.id ?? 0
  if (!id || loading.value || disposed || frameRetryCount >= 1) return
  frameRetryCount += 1
  void refreshArtifact(id).then((refreshed) => {
    if (!refreshed) {
      // Fall back to the inline artifact when the token refresh fails.
      fallbackToSrcdoc()
    }
  })
}

watch(
  () => props.meta?.id ?? 0,
  (id) => {
    frameRetryCount = 0
    tokenRefreshAttempts = 0
    lastAutoRefreshAt = 0
    clearTokenTimer()
    if (id > 0) {
      void loadArtifact(id)
    } else {
      loadSeq += 1
      html.value = ''
      renderUrl.value = ''
      loading.value = false
      loadError.value = ''
      dialogOpen.value = false
    }
  },
  { immediate: true }
)

function openDialog() {
  if (!hasContent.value) return
  dialogOpen.value = true
  frameRetryCount = 0
  tokenRefreshAttempts = 0
  lastAutoRefreshAt = 0
  const id = props.meta?.id ?? 0
  if (id > 0) {
    void refreshArtifact(id)
  }
}

function handleVisibilityChange() {
  if (document.visibilityState !== 'visible') return
  const id = props.meta?.id ?? 0
  if (id > 0 && renderUrl.value) {
    scheduleTokenRefresh(id, renderUrl.value)
  }
}

onMounted(() => {
  document.addEventListener('visibilitychange', handleVisibilityChange)
})

onBeforeUnmount(() => {
  disposed = true
  loadSeq += 1
  document.removeEventListener('visibilitychange', handleVisibilityChange)
  clearTokenTimer()
})

function formatTime(value: string) {
  return formatIntelligenceTime(value, locale?.value)
}
</script>
