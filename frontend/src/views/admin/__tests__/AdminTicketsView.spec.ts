import { beforeEach, describe, expect, it, vi } from "vitest";
import { defineComponent, h, nextTick } from "vue";
import { flushPromises, mount } from "@vue/test-utils";

import AdminTicketsView from "../AdminTicketsView.vue";
import adminTicketsViewSource from "../AdminTicketsView.vue?raw";
import adminTicketsCssSource from "@/styles/admin-tickets.css?raw";

const mocks = vi.hoisted(() => ({
  refresh: vi.fn(),
  select: vi.fn(),
  proactiveCreate: vi.fn(),
  uploadAttachment: vi.fn(),
  deletePendingAttachment: vi.fn(),
  usersList: vi.fn(),
  showError: vi.fn(),
  showSuccess: vi.fn(),
  upload: {
    images: [] as unknown[],
    dragging: null as any,
    hasUploading: null as any,
    hasErrored: null as any,
    readyIds: null as any,
    uploadFiles: vi.fn(),
    removeImage: vi.fn(),
    discardAll: vi.fn(),
    resetDrag: vi.fn(),
    onPaste: vi.fn(),
    onDragEnter: vi.fn(),
    onDragOver: vi.fn(),
    onDragLeave: vi.fn(),
    onDrop: vi.fn(),
  },
}));

vi.mock("vue-i18n", () => ({
  useI18n: () => ({
    t: (key: string) => key,
  }),
}));

vi.mock("@/stores/app", () => ({
  useAppStore: () => ({
    showError: mocks.showError,
    showSuccess: mocks.showSuccess,
  }),
}));

vi.mock("@/api/admin/users", () => ({
  usersAPI: {
    list: mocks.usersList,
  },
}));

vi.mock("@/api/tickets", () => ({
  ticketsAPI: () => ({
    uploadAttachment: mocks.uploadAttachment,
    deletePendingAttachment: mocks.deletePendingAttachment,
    proactiveCreate: mocks.proactiveCreate,
  }),
}));

vi.mock("@/components/tickets/ticketImages", () => ({
  TICKET_IMAGE_MAX_COUNT: 4,
}));

vi.mock("@/components/tickets/TicketImagePicker.vue", async () => {
  const { defineComponent: define, h: createElement } = await import("vue");
  return {
    default: define({
      name: "TicketImagePicker",
      props: {
        items: { type: Array, default: () => [] },
        disabled: { type: Boolean, default: false },
      },
      emits: ["select", "remove"],
      setup() {
        return () =>
          createElement("div", { "data-testid": "ticket-image-picker-stub" });
      },
    }),
  };
});

vi.mock("@/composables/useTicketImageUpload", async () => {
  const { reactive, ref } = await import("vue");
  mocks.upload.images = reactive([]);
  mocks.upload.dragging = ref(false);
  mocks.upload.hasUploading = ref(false);
  mocks.upload.hasErrored = ref(false);
  mocks.upload.readyIds = ref<number[]>([]);
  mocks.upload.discardAll.mockImplementation(() => {
    mocks.upload.images.splice(0, mocks.upload.images.length);
    mocks.upload.readyIds.value = [];
  });
  return {
    useTicketImageUpload: () => mocks.upload,
  };
});

vi.mock("@/views/TicketsView.vue", async () => {
  const { defineComponent: define, h: createElement } = await import("vue");
  return {
    default: define({
      name: "TicketsView",
      setup(_props, { slots, expose }) {
        expose({
          refresh: mocks.refresh,
          reloadList: vi.fn(),
          select: mocks.select,
          back: vi.fn(),
          focusReplyInput: vi.fn(),
        });
        return () =>
          createElement("div", { "data-testid": "tickets-view-stub" }, [
            slots["header-actions"]?.(),
            slots.dialogs?.(),
          ]);
      },
    }),
  };
});

vi.mock("@/utils/apiError", () => ({
  extractI18nErrorMessage: (
    error: unknown,
    _t: unknown,
    _namespace: string,
    fallback: string,
  ) => {
    if (error && typeof error === "object" && "message" in error) {
      const message = (error as { message?: unknown }).message;
      return typeof message === "string" && message ? message : fallback;
    }
    return fallback;
  },
}));

const BaseDialogStub = defineComponent({
  name: "BaseDialog",
  props: {
    show: { type: Boolean, default: false },
    title: { type: String, default: "" },
    width: { type: String, default: "normal" },
    closeOnEscape: { type: Boolean, default: true },
    showCloseButton: { type: Boolean, default: true },
  },
  emits: ["close"],
  setup(props, { slots, emit }) {
    return () => {
      if (!props.show) return null;
      return h(
        "div",
        { "data-testid": "admin-tickets-proactive-dialog" },
        [
          h(
            "div",
            { "data-testid": "admin-tickets-proactive-dialog-title" },
            props.title,
          ),
          h("button", {
            type: "button",
            "data-testid": "admin-tickets-proactive-dialog-close",
            disabled: !props.showCloseButton,
            onClick: () => emit("close"),
          }),
          slots.default?.(),
          h(
            "div",
            { "data-testid": "admin-tickets-proactive-dialog-footer" },
            slots.footer?.(),
          ),
        ],
      );
    };
  },
});

function mountView() {
  return mount(AdminTicketsView, {
    global: {
      stubs: {
        BaseDialog: BaseDialogStub,
        Icon: true,
      },
    },
  });
}

function wait(ms: number) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (reason?: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

const alice = { id: 7, username: "alice", email: "alice@example.com" };

async function openProactive(wrapper: ReturnType<typeof mountView>) {
  await wrapper
    .get('[data-testid="admin-tickets-proactive-open"]')
    .trigger("click");
}

async function pickAlice(wrapper: ReturnType<typeof mountView>) {
  mocks.usersList.mockResolvedValue({
    items: [alice],
    total: 1,
    page: 1,
    page_size: 10,
    pages: 1,
  });
  await wrapper.get("#proactive-user").setValue("ali");
  await wait(320);
  await flushPromises();
  await wrapper
    .get('[data-testid="admin-tickets-proactive-candidate"]')
    .trigger("click");
  await nextTick();
}

describe("admin AdminTicketsView", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mocks.refresh.mockResolvedValue(undefined);
    mocks.select.mockResolvedValue(undefined);
    mocks.usersList.mockResolvedValue({
      items: [],
      total: 0,
      page: 1,
      page_size: 10,
      pages: 0,
    });
    mocks.proactiveCreate.mockResolvedValue({
      ticket: { id: 101 },
      messages: [],
    });
  });

  it("renders the proactive entry and dialog without any legacy scope or subsite UI", async () => {
    expect(adminTicketsViewSource.toLowerCase()).not.toContain("subsite");
    expect(adminTicketsCssSource.toLowerCase()).not.toContain("subsite");

    const wrapper = mountView();
    expect(wrapper.find('[data-testid="tickets-view-stub"]').exists()).toBe(true);
    expect(
      wrapper.find('[data-testid="admin-tickets-proactive-open"]').exists(),
    ).toBe(true);
    expect(
      wrapper.find('[data-testid="admin-tickets-proactive-dialog"]').exists(),
    ).toBe(false);

    await openProactive(wrapper);

    const dialog = wrapper.get('[data-testid="admin-tickets-proactive-dialog"]');
    expect(dialog.exists()).toBe(true);
    expect(dialog.find('[data-testid="admin-tickets-proactive-hint"]').exists()).toBe(true);
    expect(dialog.find("#proactive-user").exists()).toBe(true);
    expect(dialog.find("#proactive-subject").exists()).toBe(true);
    expect(dialog.find("#proactive-content").exists()).toBe(true);
    expect(dialog.find('[data-testid="ticket-image-picker-stub"]').exists()).toBe(true);
    expect(
      wrapper.find('[data-testid="admin-tickets-proactive-submit"]').attributes("disabled"),
    ).toBeDefined();

    const html = wrapper.html();
    expect(html).not.toContain("tickets-scope-bar");
    expect(html).not.toContain("ticket-subsite");
    expect(html.toLowerCase()).not.toContain("subsite");
  });

  it("debounces user search, drops stale responses, and selects a candidate", async () => {
    const staleUser = { id: 8, username: "stale", email: "stale@example.com" };
    const firstRequest = deferred<{ items: typeof staleUser[] }>();
    mocks.usersList
      .mockImplementationOnce(() => firstRequest.promise)
      .mockImplementationOnce(async () => ({
        items: [alice],
        total: 1,
        page: 1,
        page_size: 10,
        pages: 1,
      }));

    const wrapper = mountView();
    await openProactive(wrapper);

    const input = wrapper.get("#proactive-user");
    await input.setValue("stale");
    expect(mocks.usersList).not.toHaveBeenCalled();
    await wait(330);
    expect(mocks.usersList).toHaveBeenCalledTimes(1);
    expect(mocks.usersList).toHaveBeenNthCalledWith(1, 1, 10, { search: "stale" });

    await input.setValue("ali");
    await wait(330);
    expect(mocks.usersList).toHaveBeenCalledTimes(2);
    expect(mocks.usersList).toHaveBeenNthCalledWith(2, 1, 10, { search: "ali" });
    await flushPromises();

    firstRequest.resolve({ items: [staleUser] });
    await flushPromises();

    const candidates = wrapper.findAll(
      '[data-testid="admin-tickets-proactive-candidate"]',
    );
    expect(candidates).toHaveLength(1);
    expect(candidates[0].text()).toContain("alice");
    expect(candidates[0].text()).not.toContain("stale");

    await candidates[0].trigger("click");
    await nextTick();
    expect(
      wrapper.find('[data-testid="admin-tickets-proactive-candidate"]').exists(),
    ).toBe(false);
    expect(
      wrapper.get('[data-testid="admin-tickets-proactive-selected"]').text(),
    ).toContain("tickets.proactiveSelected");
    expect((wrapper.get("#proactive-user").element as HTMLInputElement).value).toBe(
      "alice · alice@example.com",
    );
  });

  it("creates a proactive ticket with attachments, refreshes/selects it, and resets the draft", async () => {
    mocks.proactiveCreate.mockResolvedValue({
      ticket: { id: 321 },
      messages: [],
    });
    const wrapper = mountView();
    await openProactive(wrapper);
    await pickAlice(wrapper);

    await wrapper.get("#proactive-subject").setValue("  Hello  ");
    await wrapper.get("#proactive-content").setValue("  Body  ");
    mocks.upload.readyIds.value = [11, 12];
    await nextTick();

    const submit = wrapper.get('[data-testid="admin-tickets-proactive-submit"]');
    expect((submit.element as HTMLButtonElement).disabled).toBe(false);

    await wrapper.get("#proactive-ticket-form").trigger("submit");
    await flushPromises();

    expect(mocks.proactiveCreate).toHaveBeenCalledWith({
      user_id: 7,
      subject: "Hello",
      content: "Body",
      attachment_ids: [11, 12],
    });
    expect(mocks.refresh).toHaveBeenCalledWith(true);
    expect(mocks.select).toHaveBeenCalledWith(321);
    expect(mocks.showSuccess).toHaveBeenCalledWith("tickets.proactiveCreated");
    expect(
      wrapper.find('[data-testid="admin-tickets-proactive-dialog"]').exists(),
    ).toBe(false);
    expect(mocks.upload.discardAll).toHaveBeenCalledWith(false);

    await openProactive(wrapper);
    expect((wrapper.get("#proactive-user").element as HTMLInputElement).value).toBe("");
    expect((wrapper.get("#proactive-subject").element as HTMLInputElement).value).toBe("");
    expect((wrapper.get("#proactive-content").element as HTMLTextAreaElement).value).toBe("");
  });

  it("keeps the draft across cancel and enforces the user/content/upload guards", async () => {
    const wrapper = mountView();
    await openProactive(wrapper);

    await wrapper.get("#proactive-subject").setValue("Draft subject");
    await wrapper.get("#proactive-content").setValue("Draft content");
    await wrapper
      .get('[data-testid="admin-tickets-proactive-cancel"]')
      .trigger("click");
    await nextTick();
    expect(
      wrapper.find('[data-testid="admin-tickets-proactive-dialog"]').exists(),
    ).toBe(false);
    expect(mocks.proactiveCreate).not.toHaveBeenCalled();

    await openProactive(wrapper);
    expect((wrapper.get("#proactive-subject").element as HTMLInputElement).value).toBe(
      "Draft subject",
    );
    expect((wrapper.get("#proactive-content").element as HTMLTextAreaElement).value).toBe(
      "Draft content",
    );

    const form = wrapper.get("#proactive-ticket-form");
    await form.trigger("submit");
    await nextTick();
    expect(mocks.showError).toHaveBeenLastCalledWith("tickets.proactiveSelectUser");
    expect(mocks.proactiveCreate).not.toHaveBeenCalled();

    await pickAlice(wrapper);

    mocks.upload.hasUploading.value = true;
    await nextTick();
    await form.trigger("submit");
    await nextTick();
    expect(mocks.showError).toHaveBeenLastCalledWith("tickets.imageUploadingWait");

    mocks.upload.hasUploading.value = false;
    mocks.upload.hasErrored.value = true;
    await nextTick();
    await form.trigger("submit");
    await nextTick();
    expect(mocks.showError).toHaveBeenLastCalledWith("tickets.imageRemoveFailedFirst");

    mocks.upload.hasErrored.value = false;
    await nextTick();
    await wrapper.get("#proactive-content").setValue("");
    await form.trigger("submit");
    await nextTick();
    expect(mocks.showError).toHaveBeenLastCalledWith("tickets.proactiveContentRequired");
    expect(mocks.proactiveCreate).not.toHaveBeenCalled();
  });

  it("shows API errors, keeps the dialog open, and disables closing while sending", async () => {
    const pending = deferred<never>();
    mocks.proactiveCreate.mockImplementationOnce(() => pending.promise);
    const wrapper = mountView();
    await openProactive(wrapper);
    await pickAlice(wrapper);
    await wrapper.get("#proactive-content").setValue("Body");

    await wrapper.get("#proactive-ticket-form").trigger("submit");
    await nextTick();

    const cancel = wrapper.get('[data-testid="admin-tickets-proactive-cancel"]');
    expect((cancel.element as HTMLButtonElement).disabled).toBe(true);
    expect(
      wrapper
        .get('[data-testid="admin-tickets-proactive-submit"]')
        .attributes("disabled"),
    ).toBeDefined();

    pending.reject(new Error("server exploded"));
    await flushPromises();
    await nextTick();

    expect(mocks.showError).toHaveBeenCalledWith("server exploded");
    expect(
      wrapper.find('[data-testid="admin-tickets-proactive-dialog"]').exists(),
    ).toBe(true);
    expect((wrapper.get("#proactive-content").element as HTMLTextAreaElement).value).toBe(
      "Body",
    );
    expect(mocks.refresh).not.toHaveBeenCalled();
    expect(mocks.select).not.toHaveBeenCalled();
    expect(
      (
        wrapper.get('[data-testid="admin-tickets-proactive-cancel"]')
          .element as HTMLButtonElement
      ).disabled,
    ).toBe(false);
  });
});
