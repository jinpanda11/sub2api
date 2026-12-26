<template>
  <TicketsView ref="workspaceRef" :admin="true" :allow-recall="true">
    <template #header-actions>
      <button
        class="ticket-button ticket-button-primary"
        type="button"
        data-testid="admin-tickets-proactive-open"
        @click="openProactive"
      >
        <Icon name="plus" size="sm" />{{ t('tickets.proactiveNew') }}
      </button>
    </template>

    <template #dialogs>
      <BaseDialog
        :show="proactiveOpen"
        :title="t('tickets.proactiveTitle')"
        width="normal"
        :close-on-escape="!proactiveSending"
        :show-close-button="!proactiveSending"
        @close="closeProactive"
      >
        <p class="admin-tickets-proactive-hint" data-testid="admin-tickets-proactive-hint">
          {{ t('tickets.proactiveHint') }}
        </p>
        <form
          id="proactive-ticket-form"
          class="ticket-create-form"
          :class="{ 'drag-over': proactiveUpload.dragging.value }"
          @submit.prevent="submitProactiveTicket"
          @dragenter="proactiveUpload.onDragEnter"
          @dragover="proactiveUpload.onDragOver"
          @dragleave="proactiveUpload.onDragLeave"
          @drop="proactiveUpload.onDrop"
        >
          <div v-if="proactiveUpload.dragging.value" class="ticket-composer-drop-hint">{{ t('tickets.imageDropHint') }}</div>
          <label for="proactive-user">
            {{ t('tickets.proactiveUser') }}
            <input
              id="proactive-user"
              v-model="proactiveUserSearch"
              class="input"
              maxlength="120"
              :placeholder="t('tickets.proactiveUserPlaceholder')"
              :disabled="proactiveSending"
              autocomplete="off"
              @input="onProactiveSearchInput"
            />
          </label>
          <div v-if="proactiveSearching" class="admin-tickets-user-status" data-testid="admin-tickets-proactive-searching">
            {{ t('tickets.proactiveSearching') }}
          </div>
          <div v-else-if="proactiveUsers.length" class="admin-tickets-user-list" role="listbox">
            <button
              v-for="candidate in proactiveUsers"
              :key="candidate.id"
              type="button"
              role="option"
              class="admin-tickets-user-option"
              data-testid="admin-tickets-proactive-candidate"
              @click="pickProactiveUser(candidate)"
            >
              <span class="admin-tickets-user-option-main">
                <strong class="admin-tickets-user-option-name">{{ candidate.username || '#' + candidate.id }}</strong>
                <span class="admin-tickets-user-option-email">{{ candidate.email }}</span>
              </span>
              <span class="admin-tickets-user-option-id">#{{ candidate.id }}</span>
            </button>
          </div>
          <p
            v-else-if="proactiveSearched && proactiveUserSearch.trim()"
            class="admin-tickets-user-status"
            data-testid="admin-tickets-proactive-no-users"
          >
            {{ t('tickets.proactiveNoUsers') }}
          </p>
          <p v-if="proactiveUser" class="admin-tickets-selected" data-testid="admin-tickets-proactive-selected">
            {{ t('tickets.proactiveSelected', { user: proactiveUser.username || '#' + proactiveUser.id, email: proactiveUser.email }) }}
          </p>
          <label for="proactive-subject">
            {{ t('tickets.proactiveSubject') }}
            <input
              id="proactive-subject"
              v-model="proactiveSubject"
              class="input"
              maxlength="160"
              :placeholder="t('tickets.proactiveSubjectPlaceholder')"
              :disabled="proactiveSending"
            />
          </label>
          <label for="proactive-content">
            {{ t('tickets.proactiveContent') }}
            <textarea
              id="proactive-content"
              v-model="proactiveContent"
              class="input"
              rows="6"
              maxlength="10000"
              :required="proactiveUpload.images.length === 0"
              :placeholder="t('tickets.proactiveContentPlaceholder')"
              :disabled="proactiveSending"
              @paste="proactiveUpload.onPaste"
            ></textarea>
          </label>
          <div class="ticket-modal-attachments">
            <span class="ticket-modal-attachments-label">{{ t('tickets.imagesLabel', { max: TICKET_IMAGE_MAX_COUNT }) }}</span>
            <TicketImagePicker
              :items="proactiveUpload.images"
              :disabled="proactiveSending"
              @select="proactiveUpload.uploadFiles"
              @remove="proactiveUpload.removeImage"
            />
          </div>
          <span class="ticket-character-count">{{ proactiveContent.length }} / 10000</span>
        </form>
        <template #footer>
          <button
            class="btn btn-secondary"
            type="button"
            data-testid="admin-tickets-proactive-cancel"
            :disabled="proactiveSending"
            @click="closeProactive"
          >
            {{ t('tickets.cancel') }}
          </button>
          <button
            class="btn btn-primary"
            type="submit"
            form="proactive-ticket-form"
            data-testid="admin-tickets-proactive-submit"
            :disabled="proactiveSending || !canSubmitProactive"
          >
            <Icon
              :name="proactiveSending ? 'refresh' : 'arrowUp'"
              size="sm"
              :class="{ 'animate-spin motion-reduce:animate-none': proactiveSending }"
            />{{ t('tickets.proactiveSend') }}
          </button>
        </template>
      </BaseDialog>
    </template>
  </TicketsView>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'
import TicketsView from '@/views/TicketsView.vue'
import Icon from '@/components/icons/Icon.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import TicketImagePicker from '@/components/tickets/TicketImagePicker.vue'
import { TICKET_IMAGE_MAX_COUNT } from '@/components/tickets/ticketImages'
import { useTicketImageUpload } from '@/composables/useTicketImageUpload'
import { ticketsAPI } from '@/api/tickets'
import { usersAPI } from '@/api/admin/users'
import type { AdminUser } from '@/types'
import { extractI18nErrorMessage } from '@/utils/apiError'
import '@/styles/admin-tickets.css'

const { t } = useI18n()
const app = useAppStore()

// Structural view of TicketsView's exposed methods so the admin wrapper stays
// loosely coupled to the shared workspace implementation.
interface TicketWorkspaceExpose {
  refresh?: (quiet?: boolean) => unknown
  reloadList?: (quiet?: boolean) => unknown
  select?: (id: number) => unknown
  back?: () => unknown
  focusReplyInput?: () => void
}

const workspaceRef = ref<TicketWorkspaceExpose | null>(null)

// ===== Proactive Contact Dialog =====
const adminTicketsAPI = ticketsAPI(true)
const proactiveOpen = ref(false)
const proactiveUserSearch = ref('')
const proactiveUsers = ref<AdminUser[]>([])
const proactiveSearched = ref(false)
const proactiveSearching = ref(false)
const proactiveUser = ref<AdminUser | null>(null)
const proactiveSubject = ref('')
const proactiveContent = ref('')
const proactiveSending = ref(false)
let proactiveSearchTimer: number | undefined
let proactiveSearchSeq = 0

const proactiveUpload = useTicketImageUpload({
  upload: (file: File, signal: AbortSignal) => adminTicketsAPI.uploadAttachment(file, signal),
  deletePending: (id: number) => adminTicketsAPI.deletePendingAttachment?.(id) ?? Promise.resolve(),
  t: (key: string, params?: Record<string, unknown>) => (params ? t(key, params) : t(key)),
  onError: (message: string) => app.showError(message),
  formatError: (error: unknown, fallback: string) => extractI18nErrorMessage(error, t, 'tickets.errors', fallback),
  isDisabled: () => proactiveSending.value,
})

const canSubmitProactive = computed(
  () =>
    !proactiveUpload.hasUploading.value &&
    !proactiveUpload.hasErrored.value &&
    Boolean(proactiveUser.value) &&
    (Boolean(proactiveContent.value.trim()) || proactiveUpload.readyIds.value.length > 0),
)

function openProactive() {
  window.clearTimeout(proactiveSearchTimer)
  proactiveSearchSeq += 1
  proactiveOpen.value = true
  proactiveUsers.value = []
  proactiveSearched.value = false
  proactiveSearching.value = false
}

function closeProactive() {
  if (!proactiveSending.value) {
    window.clearTimeout(proactiveSearchTimer)
    proactiveSearchSeq += 1
    proactiveOpen.value = false
    proactiveSearching.value = false
    proactiveUpload.resetDrag()
  }
}

function onProactiveSearchInput() {
  proactiveUser.value = null
  window.clearTimeout(proactiveSearchTimer)
  proactiveSearchSeq += 1
  proactiveSearching.value = false
  proactiveSearchTimer = window.setTimeout(() => void searchProactiveUsers(), 300)
}

async function searchProactiveUsers() {
  const seq = ++proactiveSearchSeq
  const query = proactiveUserSearch.value.trim()
  proactiveSearched.value = false
  if (!query) {
    proactiveUsers.value = []
    proactiveSearching.value = false
    return
  }
  proactiveSearching.value = true
  try {
    const result = await usersAPI.list(1, 10, { search: query })
    if (seq !== proactiveSearchSeq || !proactiveOpen.value) return
    proactiveUsers.value = result.items || []
    proactiveSearched.value = true
  } catch {
    if (seq !== proactiveSearchSeq || !proactiveOpen.value) return
    proactiveUsers.value = []
  } finally {
    if (seq === proactiveSearchSeq) {
      proactiveSearching.value = false
    }
  }
}

function pickProactiveUser(user: AdminUser) {
  window.clearTimeout(proactiveSearchTimer)
  proactiveSearchSeq += 1
  proactiveUser.value = user
  proactiveUserSearch.value = `${user.username || '#' + user.id}${user.email ? ' · ' + user.email : ''}`
  proactiveUsers.value = []
  proactiveSearched.value = false
  proactiveSearching.value = false
}

function resetProactiveForm() {
  window.clearTimeout(proactiveSearchTimer)
  proactiveSearchSeq += 1
  proactiveUser.value = null
  proactiveUserSearch.value = ''
  proactiveUsers.value = []
  proactiveSearched.value = false
  proactiveSearching.value = false
  proactiveSubject.value = ''
  proactiveContent.value = ''
  proactiveUpload.discardAll(false)
  proactiveUpload.resetDrag()
}

async function submitProactiveTicket() {
  if (!proactiveUser.value) {
    app.showError(t('tickets.proactiveSelectUser'))
    return
  }
  if (proactiveUpload.hasUploading.value) {
    app.showError(t('tickets.imageUploadingWait'))
    return
  }
  if (proactiveUpload.hasErrored.value) {
    app.showError(t('tickets.imageRemoveFailedFirst'))
    return
  }
  const attachmentIDs = proactiveUpload.readyIds.value
  if (!proactiveContent.value.trim() && attachmentIDs.length === 0) {
    app.showError(t('tickets.proactiveContentRequired'))
    return
  }
  proactiveSending.value = true
  try {
    const created = await adminTicketsAPI.proactiveCreate({
      user_id: proactiveUser.value.id,
      subject: proactiveSubject.value.trim(),
      content: proactiveContent.value.trim(),
      ...(attachmentIDs.length ? { attachment_ids: attachmentIDs } : {}),
    })
    proactiveOpen.value = false
    resetProactiveForm()

    await workspaceRef.value?.refresh?.(true)
    const createdID = created?.ticket?.id
    if (createdID) {
      await workspaceRef.value?.select?.(createdID)
    }
    app.showSuccess(t('tickets.proactiveCreated'))
  } catch (error) {
    app.showError(extractI18nErrorMessage(error, t, 'tickets.errors', t('tickets.failed')))
  } finally {
    proactiveSending.value = false
  }
}

onBeforeUnmount(() => {
  proactiveSearchSeq += 1
  window.clearTimeout(proactiveSearchTimer)
})
</script>
