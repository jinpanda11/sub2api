<template>
  <AppLayout>
    <div class="canvas-page-layout">
      <div class="card flex-1 min-h-0 overflow-hidden">
        <div v-if="loading" class="flex h-full flex-col items-center justify-center gap-3 py-12" data-testid="canvas-loading">
          <div class="h-8 w-8 animate-spin rounded-full border-2 border-primary-500 border-t-transparent motion-reduce:animate-none"></div>
          <p class="text-sm text-gray-500 dark:text-dark-400">{{ t('canvas.preparing') }}</p>
        </div>

        <div
          v-else-if="pendingAction === 'create'"
          class="flex h-full items-center justify-center overflow-auto p-6"
          data-testid="canvas-confirm"
        >
          <div class="w-full max-w-md text-center">
            <div class="canvas-state-icon">
              <Icon name="plus" size="lg" class="text-primary-500" />
            </div>
            <h3 class="text-lg font-semibold text-gray-900 dark:text-white">
              {{ t('canvas.notConfiguredTitle') }}
            </h3>
            <p class="mt-2 text-sm leading-6 text-gray-500 dark:text-dark-400">
              {{ t('canvas.notConfiguredDesc') }}
            </p>
            <div class="mt-6 flex flex-wrap items-center justify-center gap-3">
              <RouterLink to="/dashboard" class="btn btn-secondary">
                {{ t('canvas.backToDashboard') }}
              </RouterLink>
              <button
                type="button"
                class="btn btn-primary"
                data-testid="canvas-confirm-submit"
                :disabled="loading"
                @click="submitCreate"
              >
                <Icon name="plus" size="sm" />
                {{ t('canvas.createAndEnter') }}
              </button>
            </div>
          </div>
        </div>

        <div
          v-else-if="errorCode === 'disabled'"
          class="flex h-full items-center justify-center overflow-auto p-6 text-center"
          data-testid="canvas-disabled"
        >
          <div class="w-full max-w-md">
            <div class="canvas-state-icon">
              <Icon name="exclamationTriangle" size="lg" class="text-amber-500" />
            </div>
            <h3 class="text-lg font-semibold text-gray-900 dark:text-white">{{ t('canvas.disabledTitle') }}</h3>
            <p class="mt-2 text-sm leading-6 text-gray-500 dark:text-dark-400">{{ t('canvas.disabledHint') }}</p>
            <RouterLink to="/dashboard" class="btn btn-primary mt-6">
              {{ t('canvas.backToDashboard') }}
            </RouterLink>
          </div>
        </div>

        <div
          v-else-if="errorCode === 'not-installed'"
          class="flex h-full items-center justify-center overflow-auto p-6 text-center sm:p-10"
          data-testid="canvas-not-installed"
        >
          <div class="w-full max-w-lg">
            <div class="canvas-state-icon">
              <Icon name="exclamationTriangle" size="lg" class="text-amber-500" />
            </div>
            <h3 class="text-lg font-semibold text-gray-900 dark:text-white">{{ t('canvas.notInstalledTitle') }}</h3>
            <p class="mt-2 text-sm leading-6 text-gray-500 dark:text-dark-400">{{ t('canvas.notInstalledDesc') }}</p>
            <div
              v-if="isAdmin"
              class="mt-4 rounded-lg border border-gray-200 bg-gray-50 p-3.5 text-left text-xs leading-relaxed text-gray-600 dark:border-dark-600 dark:bg-dark-900/60 dark:text-dark-300"
              data-testid="canvas-not-installed-admin-hint"
            >
              <p class="font-medium text-gray-900 dark:text-white">{{ t('canvas.notInstalledAdminTitle') }}</p>
              <p class="mt-1.5 break-words">{{ t('canvas.notInstalledAdminHint') }}</p>
            </div>
            <div class="mt-6 flex flex-wrap items-center justify-center gap-3">
              <RouterLink to="/dashboard" class="btn btn-secondary">
                {{ t('canvas.backToDashboard') }}
              </RouterLink>
              <button type="button" class="btn btn-primary" data-testid="canvas-not-installed-retry" @click="prepareSession()">
                {{ t('canvas.retry') }}
              </button>
            </div>
          </div>
        </div>

        <div
          v-else-if="errorMessage"
          class="flex h-full items-center justify-center overflow-auto p-6 text-center"
          data-testid="canvas-error"
        >
          <div class="max-w-md">
            <div class="canvas-state-icon">
              <Icon name="exclamationTriangle" size="lg" class="text-amber-500" />
            </div>
            <h3 class="text-lg font-semibold text-gray-900 dark:text-white">{{ t('canvas.errorTitle') }}</h3>
            <p class="mt-2 text-sm leading-6 text-gray-500 dark:text-dark-400" data-testid="canvas-error-message">
              {{ errorMessage }}
            </p>
            <RouterLink
              v-if="errorCode === 'key-unavailable' || errorCode === 'missing-key'"
              to="/keys"
              class="btn btn-primary mt-6"
            >
              {{ t('canvas.manageKeys') }}
            </RouterLink>
            <button v-else type="button" class="btn btn-primary mt-6" @click="prepareSession()">
              {{ t('canvas.retry') }}
            </button>
          </div>
        </div>

        <div v-else class="canvas-embed-shell">
          <iframe
            v-if="embedUrl"
            ref="iframeRef"
            :src="embedUrl"
            class="canvas-embed-frame"
            allow="clipboard-read; clipboard-write; fullscreen"
            :title="t('canvas.frameTitle')"
            @load="onIframeLoad"
          />
        </div>
      </div>
    </div>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { RouterLink } from 'vue-router'
import { useI18n } from 'vue-i18n'
import AppLayout from '@/components/layout/AppLayout.vue'
import Icon from '@/components/icons/Icon.vue'
import { useAppStore, useAuthStore } from '@/stores'
import { probeInfiniteCanvasAvailability, resolveCanvasBaseUrl, resolveCanvasGatewayBaseUrl } from '@/utils/infiniteCanvas'
import { InfiniteCanvasSetupError, ensureInfiniteCanvasApiKey, type InfiniteCanvasSession } from '@/utils/infiniteCanvasSession'

type PendingAction = 'create'
type CanvasViewErrorCode = InfiniteCanvasSetupError['code'] | 'disabled' | 'not-installed' | 'configure-failed'

const { t } = useI18n()
const appStore = useAppStore()
const authStore = useAuthStore()
const isAdmin = computed(() => Boolean(authStore.isAdmin))

const iframeRef = ref<HTMLIFrameElement | null>(null)
const loading = ref(true)
const pendingAction = ref<PendingAction | null>(null)
const errorCode = ref<CanvasViewErrorCode | null>(null)
const errorDetail = ref('')
const embedUrl = ref('')
const iframeReady = ref(false)
let activeSession: InfiniteCanvasSession | null = null
let configureSentKeyId: number | null = null
let disposed = false

const rawCanvasUrl = computed(() => (appStore.cachedPublicSettings?.canvas_url || '').trim())
const canvasBaseUrl = computed(() => resolveCanvasBaseUrl(rawCanvasUrl.value, window.location.origin))
const canvasOrigin = computed(() => {
  if (!canvasBaseUrl.value) return ''
  try {
    return new URL(canvasBaseUrl.value).origin
  } catch {
    return ''
  }
})
// 内置画布与主站同源，网关地址使用当前页面 origin；外部画布地址保持按自身 origin 反代 /v1。
const canvasGatewayBaseUrl = computed(() =>
  resolveCanvasGatewayBaseUrl(canvasBaseUrl.value, window.location.origin)
)

const errorMessage = computed(() => {
  switch (errorCode.value) {
    case 'key-unavailable':
      return t('canvas.keyUnavailable')
    case 'missing-key':
      return t('canvas.missingKey')
    case 'no-groups':
      return t('canvas.noGroups')
    case 'request-failed':
      return t('canvas.requestFailed')
    case 'configure-failed':
      return errorDetail.value
        ? t('canvas.configureFailed', { message: errorDetail.value })
        : t('canvas.configureError')
    default:
      return ''
  }
})

function sendConfigure(session: InfiniteCanvasSession | null) {
  if (!session || !iframeReady.value || !canvasOrigin.value || !iframeRef.value?.contentWindow) return
  if (configureSentKeyId === session.keyId) return
  configureSentKeyId = session.keyId
  iframeRef.value.contentWindow.postMessage(
    {
      type: 'sub2api:configure',
      baseUrl: canvasGatewayBaseUrl.value,
      apiKey: session.apiKey,
      keyId: session.keyId,
      keyName: session.keyName
    },
    canvasOrigin.value
  )
}

async function prepareSession(createIfMissing = false): Promise<void> {
  loading.value = true
  pendingAction.value = null
  errorCode.value = null
  errorDetail.value = ''
  embedUrl.value = ''
  iframeReady.value = false
  activeSession = null
  configureSentKeyId = null

  try {
    if (!appStore.publicSettingsLoaded) {
      await appStore.fetchPublicSettings()
    }
    if (disposed) return
    if (!rawCanvasUrl.value || !canvasBaseUrl.value) {
      errorCode.value = 'disabled'
      return
    }
    if (!createIfMissing) {
      const availability = await probeInfiniteCanvasAvailability(canvasBaseUrl.value)
      if (disposed) return
      if (availability === 'not-installed') {
        errorCode.value = 'not-installed'
        return
      }
    }
    const session = await ensureInfiniteCanvasApiKey(undefined, { createIfMissing })
    if (disposed) return
    activeSession = session
    embedUrl.value = `${canvasBaseUrl.value}/`
    if (session.created) {
      appStore.showSuccess(t('canvas.keyCreated'))
    }
  } catch (error) {
    if (disposed) return
    if (error instanceof InfiniteCanvasSetupError) {
      if (error.code === 'not-configured') {
        pendingAction.value = 'create'
      } else {
        errorCode.value = error.code
      }
    } else {
      errorCode.value = 'request-failed'
    }
  } finally {
    loading.value = false
  }
}

async function submitCreate() {
  if (pendingAction.value !== 'create' || loading.value) return
  await prepareSession(true)
}

function onIframeLoad() {
  iframeReady.value = false
  if (canvasOrigin.value && iframeRef.value?.contentWindow) {
    iframeRef.value.contentWindow.postMessage({ type: 'sub2api:hello' }, canvasOrigin.value)
  }
}

function onMessage(event: MessageEvent) {
  if (!canvasOrigin.value || event.origin !== canvasOrigin.value) return
  if (iframeRef.value?.contentWindow && event.source !== iframeRef.value.contentWindow) return
  const data = event.data
  if (!data || typeof data !== 'object' || typeof data.type !== 'string') return
  if (data.type === 'sub2api:ready') {
    iframeReady.value = true
    sendConfigure(activeSession)
    return
  }
  if (data.type === 'sub2api:error') {
    errorCode.value = 'configure-failed'
    errorDetail.value = typeof data.message === 'string' ? data.message : ''
    embedUrl.value = ''
    iframeReady.value = false
    configureSentKeyId = null
  }
}

onMounted(() => {
  window.addEventListener('message', onMessage)
  void prepareSession()
})

onBeforeUnmount(() => {
  disposed = true
  window.removeEventListener('message', onMessage)
})
</script>

<style scoped>
.canvas-page-layout {
  @apply flex flex-col;
  height: calc(100vh - 64px - 4rem);
}

.canvas-state-icon {
  @apply mx-auto mb-4 flex h-12 w-12 items-center justify-center rounded-full bg-gray-100 dark:bg-dark-700;
}

.canvas-embed-shell {
  @apply relative h-full min-h-0 overflow-hidden bg-gray-100 dark:bg-dark-900;
}

.canvas-embed-frame {
  @apply h-full w-full border-0 bg-white dark:bg-dark-900;
}
</style>
