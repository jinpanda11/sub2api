import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import TicketsView from '../TicketsView.vue'
import type { TicketDetail, TicketStatus, TicketStats } from '@/api/tickets'
import zhTickets from '@/i18n/locales/zh/tickets'

const mocks = vi.hoisted(() => ({
  list: vi.fn(),
  stats: vi.fn(),
  detail: vi.fn(),
  read: vi.fn(),
  reply: vi.fn(),
  update: vi.fn(),
  create: vi.fn(),
  uploadAttachment: vi.fn(),
  deletePendingAttachment: vi.fn(),
  fetchAttachmentBlob: vi.fn(),
  showError: vi.fn(),
  showSuccess: vi.fn(),
}))

vi.mock('@/api/tickets', async (importOriginal) => ({
  ...await importOriginal<typeof import('@/api/tickets')>(),
  ticketsAPI: () => mocks,
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError: mocks.showError,
    showSuccess: mocks.showSuccess,
    cachedPublicSettings: { payment_enabled: true, crypto_enabled: false },
  }),
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({
    user: { id: 9, role: 'user', balance: 50 },
    isAdmin: false,
    isSimpleMode: false,
  }),
}))

let wrapper: VueWrapper | undefined

function detailFixture(status: TicketStatus = 'open'): TicketDetail {
  const ts = '2026-12-26T04:00:00Z'
  return {
    ticket: {
      id: 1,
      user_id: 9,
      subject: 'Close button test',
      contact: '',
      category: 'api',
      priority: 'normal',
      status,
      assignee_id: null,
      assignee_name: '',
      user_name: 'Tester',
      created_at: ts,
      updated_at: ts,
      last_message_at: ts,
      last_message_preview: 'Hello',
      last_message_id: 10,
      unread_count: 0,
    },
    messages: [{
      id: 10,
      ticket_id: 1,
      author_id: 9,
      author_role: 'user',
      author_name: 'Tester',
      content: 'Hello',
      kind: 'reply',
      created_at: ts,
    }],
    has_more: false,
  }
}

function statsFixture(): TicketStats {
  return {
    total: 1,
    open: 1,
    in_progress: 0,
    waiting_user: 0,
    resolved: 0,
    closed: 0,
    unread: 0,
    can_create: true,
    next_create_at: null,
  }
}

async function mountTickets(admin: boolean) {
  const i18n = createI18n({
    legacy: false,
    locale: 'zh',
    messages: { zh: { ...zhTickets, common: { email: '邮箱' } } },
  })
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:scope(admin/)?tickets/:id?', component: { template: '<div />' } },
      { path: '/purchase', component: { template: '<div />' } },
    ],
  })
  await router.push(admin ? '/admin/tickets/1' : '/tickets/1')
  await router.isReady()
  wrapper = mount(TicketsView, {
    props: { admin },
    global: {
      plugins: [router, i18n],
      stubs: {
        AppLayout: { template: '<div><slot /></div>' },
        Select: { props: ['options', 'modelValue', 'disabled'], template: '<div class="stub-select" />' },
        BaseDialog: {
          props: ['show'],
          template: '<div v-if="show" class="stub-dialog"><slot /><slot name="footer" /></div>',
        },
        ConfirmDialog: {
          props: ['show', 'title', 'message', 'confirmText'],
          emits: ['confirm', 'cancel'],
          template: `<div v-if="show" class="stub-confirm-dialog">
            <span class="stub-confirm-title">{{ title }}</span>
            <span class="stub-confirm-message">{{ message }}</span>
            <button type="button" class="stub-confirm-ok" @click="$emit('confirm')">{{ confirmText }}</button>
          </div>`,
        },
        TicketTimeline: {
          template: '<div class="stub-timeline" />',
          methods: { scrollToBottom: vi.fn(), capturePosition: vi.fn(), restorePosition: vi.fn() },
        },
      },
    },
  })
  await flushPromises()
  return wrapper
}

beforeEach(() => {
  vi.resetAllMocks()
  const openDetail = detailFixture()
  mocks.list.mockResolvedValue({ items: [openDetail.ticket], total: 1, page: 1, page_size: 20, pages: 1 })
  mocks.stats.mockResolvedValue(statsFixture())
  mocks.detail.mockResolvedValue(openDetail)
  mocks.read.mockResolvedValue(undefined)
  mocks.update.mockResolvedValue(detailFixture('closed'))
  mocks.deletePendingAttachment.mockResolvedValue(undefined)
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
})

describe('TicketsView close ticket action', () => {
  it('shows a labeled close-ticket button in the admin reply bar and closes after confirmation', async () => {
    const view = await mountTickets(true)

    const closeButtons = view.findAll(`button[aria-label="${zhTickets.tickets.close}"]`)
    expect(closeButtons).toHaveLength(1)
    const closeButton = view.get('[data-testid="ticket-close-button"]')
    expect(closeButton.text()).toContain(zhTickets.tickets.close)
    expect(closeButton.classes()).toContain('ticket-button')

    await closeButton.trigger('click')
    const dialog = view.get('.stub-confirm-dialog')
    expect(dialog.get('.stub-confirm-title').text()).toBe(zhTickets.tickets.closeTitle)
    expect(dialog.get('.stub-confirm-message').text()).toBe(zhTickets.tickets.closeMessage)
    expect(mocks.update).not.toHaveBeenCalled()

    await dialog.get('.stub-confirm-ok').trigger('click')
    await flushPromises()

    expect(mocks.update).toHaveBeenCalledWith(1, { status: 'closed' })
    expect(mocks.showSuccess).toHaveBeenCalledWith(zhTickets.tickets.updated)
    expect(view.find('[data-testid="ticket-close-button"]').exists()).toBe(false)
    expect(view.get('.ticket-closed-bar').text()).toContain(zhTickets.tickets.reopen)
  })

  it('shows the same labeled close-ticket button on the user tickets page', async () => {
    const view = await mountTickets(false)

    expect(view.get('[data-testid="ticket-close-button"]').text()).toContain(zhTickets.tickets.close)
  })
})
