<template>
  <AppLayout>
    <div class="mx-auto max-w-7xl space-y-4">
      <div class="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 class="text-xl font-semibold text-gray-900 dark:text-white">{{ t('canvas.title') }}</h1>
          <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">{{ t('canvas.subtitle') }}</p>
        </div>
        <div class="flex flex-wrap items-center gap-2">
          <span class="badge" :class="connectedKeyId ? 'badge-success' : iframeReady ? 'badge-info' : 'badge-gray'">
            {{ connectionLabel }}
          </span>
          <button
            v-if="connectedKeyId || selectedKeyId !== null"
            type="button"
            class="btn btn-secondary btn-sm"
            :disabled="!iframeReady"
            @click="clearCanvasConfig"
          >
            {{ t('canvas.clearConfig') }}
          </button>
        </div>
      </div>

      <div
        v-if="!canvasUrl"
        class="rounded-xl border border-amber-200 bg-amber-50 p-5 text-sm text-amber-800 dark:border-amber-500/30 dark:bg-amber-500/10 dark:text-amber-200"
      >
        <p class="font-semibold">{{ t('canvas.disabledTitle') }}</p>
        <p class="mt-1">{{ t('canvas.disabledHint') }}</p>
      </div>

      <template v-else>
        <div class="grid gap-4 lg:grid-cols-[380px_minmax(0,1fr)]">
          <aside class="space-y-3">
            <div class="rounded-xl border border-gray-200 bg-white p-4 shadow-sm dark:border-dark-600 dark:bg-dark-800">
              <div class="flex items-center justify-between gap-3">
                <h2 class="text-sm font-semibold text-gray-900 dark:text-white">{{ t('canvas.keySourceTitle') }}</h2>
                <div class="inline-flex rounded-lg bg-gray-100 p-0.5 dark:bg-dark-700">
                  <button
                    type="button"
                    class="rounded-md px-2.5 py-1 text-xs font-medium transition-colors"
                    :class="mode === 'existing' ? 'bg-white text-primary-600 shadow-sm dark:bg-dark-600 dark:text-primary-300' : 'text-gray-500 dark:text-gray-400'"
                    @click="mode = 'existing'"
                  >
                    {{ t('canvas.existingKey') }}
                  </button>
                  <button
                    type="button"
                    class="rounded-md px-2.5 py-1 text-xs font-medium transition-colors"
                    :class="mode === 'new' ? 'bg-white text-primary-600 shadow-sm dark:bg-dark-600 dark:text-primary-300' : 'text-gray-500 dark:text-gray-400'"
                    @click="mode = 'new'"
                  >
                    {{ t('canvas.newKey') }}
                  </button>
                </div>
              </div>

              <div v-if="mode === 'existing'" class="mt-3 space-y-2">
                <p class="text-xs leading-5 text-gray-500 dark:text-gray-400">{{ t('canvas.existingKeyHint') }}</p>
                <div v-if="loadingKeys" class="px-1 py-4 text-sm text-gray-400">{{ t('canvas.loading') }}</div>
                <div v-else-if="keys.length === 0" class="rounded-lg border border-dashed border-gray-300 px-3 py-4 text-sm text-gray-500 dark:border-dark-600 dark:text-gray-400">
                  {{ t('canvas.keysEmpty') }}
                </div>
                <div v-else class="max-h-72 space-y-2 overflow-y-auto pr-1">
                  <button
                    v-for="key in keys"
                    :key="key.id"
                    type="button"
                    class="flex w-full items-start gap-2 rounded-lg border px-3 py-2 text-left transition-colors"
                    :class="selectedKeyId === key.id
                      ? 'border-primary-500 bg-primary-50/60 dark:border-primary-400 dark:bg-primary-500/10'
                      : 'border-gray-200 hover:border-primary-300 dark:border-dark-600 dark:hover:border-primary-700'"
                    @click="selectedKeyId = key.id"
                  >
                    <span
                      class="mt-0.5 flex h-4 w-4 shrink-0 items-center justify-center rounded-full border"
                      :class="selectedKeyId === key.id ? 'border-primary-500 bg-primary-500' : 'border-gray-300 dark:border-dark-500'"
                      aria-hidden="true"
                    >
                      <span v-if="selectedKeyId === key.id" class="h-1.5 w-1.5 rounded-full bg-white" />
                    </span>
                    <span class="min-w-0 flex-1">
                      <span class="flex items-center gap-2">
                        <span class="truncate text-sm font-medium text-gray-900 dark:text-white">{{ key.name }}</span>
                        <span class="badge badge-gray shrink-0">{{ key.status }}</span>
                      </span>
                      <span class="mt-1 block truncate text-xs text-gray-500 dark:text-gray-400">
                        {{ key.group?.name || t('canvas.noGroup') }} · {{ maskKey(key.key) }}
                      </span>
                    </span>
                  </button>
                </div>
              </div>

              <div v-else class="mt-3 space-y-3">
                <p class="text-xs leading-5 text-gray-500 dark:text-gray-400">{{ t('canvas.newKeyHint') }}</p>
                <div>
                  <label class="input-label" for="canvas-key-name">{{ t('canvas.keyName') }}</label>
                  <input
                    id="canvas-key-name"
                    v-model="newKeyName"
                    type="text"
                    class="input"
                    :placeholder="t('canvas.keyNamePlaceholder')"
                  />
                </div>
                <div>
                  <label class="input-label" for="canvas-key-group">{{ t('canvas.groupLabel') }}</label>
                  <select
                    id="canvas-key-group"
                    v-model="selectedGroupId"
                    class="input"
                    :disabled="loadingGroups || groups.length === 0"
                  >
                    <option :value="null">{{ groups.length === 0 ? t('canvas.groupsEmpty') : t('canvas.selectGroup') }}</option>
                    <option v-for="group in groups" :key="group.id" :value="group.id">
                      {{ group.name }} · {{ group.rate_multiplier }}x · {{ group.platform }}
                    </option>
                  </select>
                </div>
              </div>

              <div class="mt-4 space-y-2">
                <button
                  type="button"
                  class="btn btn-primary w-full"
                  :disabled="saving || (mode === 'existing' && selectedKeyId === null)"
                  @click="handleConnect"
                >
                  {{ mode === 'new' ? t('canvas.createAndConnect') : t('canvas.connect') }}
                </button>
                <p class="text-xs text-gray-500 dark:text-gray-400">{{ t('canvas.iframeHint') }}</p>
              </div>

              <div
                v-if="errorMessage"
                class="mt-3 rounded-lg border border-red-200 bg-red-50 px-3 py-2 text-xs leading-5 text-red-700 dark:border-red-500/30 dark:bg-red-500/10 dark:text-red-300"
              >
                {{ errorMessage }}
              </div>
              <div
                v-else-if="statusMessage"
                class="mt-3 rounded-lg border border-blue-200 bg-blue-50 px-3 py-2 text-xs leading-5 text-blue-700 dark:border-blue-500/30 dark:bg-blue-500/10 dark:text-blue-300"
              >
                {{ statusMessage }}
              </div>
            </div>

            <p class="px-1 text-xs leading-5 text-gray-500 dark:text-gray-400">{{ t('canvas.securityHint') }}</p>
          </aside>

          <section class="min-w-0">
            <div class="overflow-hidden rounded-xl border border-gray-200 bg-white shadow-sm dark:border-dark-600 dark:bg-dark-800">
              <iframe
                ref="iframeRef"
                :src="iframeSrc"
                :title="t('canvas.frameTitle')"
                class="block h-[calc(100vh-230px)] min-h-[680px] w-full border-0 bg-white"
                allow="clipboard-read; clipboard-write; fullscreen"
                @load="onIframeLoad"
              />
            </div>
          </section>
        </div>
      </template>
    </div>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import AppLayout from '@/components/layout/AppLayout.vue'
import { keysAPI } from '@/api/keys'
import { userGroupsAPI } from '@/api/groups'
import { useAppStore } from '@/stores'
import type { ApiKey, Group } from '@/types'

const { t } = useI18n()
const appStore = useAppStore()

const iframeRef = ref<HTMLIFrameElement | null>(null)
const keys = ref<ApiKey[]>([])
const groups = ref<Group[]>([])
const loadingKeys = ref(false)
const loadingGroups = ref(false)
const saving = ref(false)
const iframeReady = ref(false)
const mode = ref<'existing' | 'new'>('existing')
const selectedKeyId = ref<number | null>(null)
const newKeyName = ref('Canvas Key')
const selectedGroupId = ref<number | null>(null)
const connectedKeyId = ref<number | null>(null)
const connectedKeyName = ref('')
const errorMessage = ref('')
const statusMessage = ref('')
let pendingConfigureKeyId: number | null = null

const rawCanvasUrl = computed(() => (appStore.cachedPublicSettings?.canvas_url || '').trim())
const canvasUrl = computed(() => {
  const raw = rawCanvasUrl.value
  if (!raw) return ''
  try {
    return new URL(raw, window.location.origin).href.replace(/\/+$/, '')
  } catch {
    return ''
  }
})
const iframeSrc = computed(() => (canvasUrl.value ? `${canvasUrl.value}/` : ''))
const canvasOrigin = computed(() => {
  if (!canvasUrl.value) return ''
  try {
    return new URL(canvasUrl.value).origin
  } catch {
    return ''
  }
})
// 内置画布与主站同源，网关地址使用当前页面 origin；外部画布地址保持按自身 origin 反代 /v1。
const canvasGatewayBaseUrl = computed(() => {
  if (!canvasUrl.value) return ''
  return canvasOrigin.value === window.location.origin ? window.location.origin : canvasUrl.value
})
const selectedKey = computed(() => keys.value.find((key) => key.id === selectedKeyId.value) || null)
const connectionLabel = computed(() => {
  if (connectedKeyName.value) return t('canvas.connectedTo', { name: connectedKeyName.value })
  return iframeReady.value ? t('canvas.ready') : t('canvas.loading')
})

const maskKey = (key: string) => {
  if (!key) return ''
  if (key.length <= 12) return key
  return `${key.slice(0, 8)}...${key.slice(-4)}`
}

const loadKeys = async () => {
  loadingKeys.value = true
  try {
    const response = await keysAPI.list(1, 100)
    keys.value = response.items || []
    if (selectedKeyId.value === null && keys.value.length > 0) {
      selectedKeyId.value = keys.value[0]!.id
    }
  } catch {
    errorMessage.value = t('canvas.loadFailed')
  } finally {
    loadingKeys.value = false
  }
}

const loadGroups = async () => {
  loadingGroups.value = true
  try {
    groups.value = await userGroupsAPI.getAvailable()
    if (selectedGroupId.value === null && groups.value.length > 0) {
      selectedGroupId.value = groups.value[0]!.id
    }
  } catch {
    errorMessage.value = t('canvas.loadFailed')
  } finally {
    loadingGroups.value = false
  }
}

const sendConfigure = (key: ApiKey) => {
  if (!iframeReady.value || !canvasOrigin.value || !iframeRef.value?.contentWindow) {
    pendingConfigureKeyId = key.id
    statusMessage.value = t('canvas.waitingIframe')
    return false
  }
  pendingConfigureKeyId = null
  connectedKeyId.value = key.id
  connectedKeyName.value = key.name
  errorMessage.value = ''
  statusMessage.value = t('canvas.configureSent')
  iframeRef.value.contentWindow.postMessage(
    {
      type: 'sub2api:configure',
      baseUrl: canvasGatewayBaseUrl.value,
      apiKey: key.key,
      keyId: key.id,
      keyName: key.name
    },
    canvasOrigin.value
  )
  return true
}

const handleConnect = async () => {
  errorMessage.value = ''
  if (mode.value === 'new') {
    const name = newKeyName.value.trim()
    if (!name) {
      errorMessage.value = t('canvas.nameRequired')
      return
    }
    if (selectedGroupId.value === null) {
      errorMessage.value = t('canvas.groupRequired')
      return
    }
    saving.value = true
    try {
      const created = await keysAPI.create(name, selectedGroupId.value)
      keys.value = [created, ...keys.value.filter((key) => key.id !== created.id)]
      selectedKeyId.value = created.id
      newKeyName.value = 'Canvas Key'
      statusMessage.value = t('canvas.createSuccess')
      mode.value = 'existing'
      sendConfigure(created)
    } catch (error: any) {
      errorMessage.value = error?.response?.data?.detail || error?.response?.data?.message || t('canvas.createFailed')
    } finally {
      saving.value = false
    }
    return
  }
  if (!selectedKey.value) {
    errorMessage.value = t('canvas.keyRequired')
    return
  }
  sendConfigure(selectedKey.value)
}

const clearCanvasConfig = () => {
  if (!iframeReady.value || !canvasOrigin.value || !iframeRef.value?.contentWindow) return
  iframeRef.value.contentWindow.postMessage({ type: 'sub2api:clear' }, canvasOrigin.value)
  connectedKeyId.value = null
  connectedKeyName.value = ''
  pendingConfigureKeyId = null
  errorMessage.value = ''
  statusMessage.value = t('canvas.cleared')
}

const onIframeLoad = () => {
  iframeReady.value = false
  statusMessage.value = t('canvas.loading')
  if (canvasOrigin.value && iframeRef.value?.contentWindow) {
    iframeRef.value.contentWindow.postMessage({ type: 'sub2api:hello' }, canvasOrigin.value)
  }
}

const onMessage = (event: MessageEvent) => {
  if (!canvasOrigin.value || event.origin !== canvasOrigin.value) return
  if (iframeRef.value?.contentWindow && event.source !== iframeRef.value.contentWindow) return
  const data = event.data
  if (!data || typeof data !== 'object' || typeof data.type !== 'string') return
  if (data.type === 'sub2api:ready') {
    iframeReady.value = true
    const target = keys.value.find((key) => key.id === (pendingConfigureKeyId ?? selectedKeyId.value))
    if (target) {
      sendConfigure(target)
    } else {
      statusMessage.value = t('canvas.ready')
    }
    return
  }
  if (data.type === 'sub2api:configured') {
    const key = keys.value.find((item) => item.id === data.keyId) || selectedKey.value
    if (key) {
      connectedKeyId.value = key.id
      connectedKeyName.value = key.name
    }
    errorMessage.value = ''
    statusMessage.value = t('canvas.connected', { name: connectedKeyName.value || data.keyName || '' })
    return
  }
  if (data.type === 'sub2api:cleared') {
    connectedKeyId.value = null
    connectedKeyName.value = ''
    statusMessage.value = t('canvas.cleared')
    return
  }
  if (data.type === 'sub2api:error') {
    connectedKeyId.value = null
    connectedKeyName.value = ''
    errorMessage.value = typeof data.message === 'string' && data.message ? data.message : t('canvas.configureError')
  }
}

onMounted(async () => {
  window.addEventListener('message', onMessage)
  if (!appStore.publicSettingsLoaded) {
    try {
      await appStore.fetchPublicSettings()
    } catch {
      // Public settings load failure is surfaced by the page/store.
    }
  }
  await Promise.all([loadKeys(), loadGroups()])
})

onBeforeUnmount(() => {
  window.removeEventListener('message', onMessage)
})
</script>
