import { create } from "zustand";
import {
  fetchCatalog,
  fetchDashboardState,
  fetchRunDetail as apiFetchRunDetail,
  invokePluginCommand,
  runApprovalAction,
  saveApprovalDraft,
  saveDashboardConfig,
  submitWebhook as apiSubmitWebhook,
  updateEventRule,
  type WebhookPayload,
} from "../api/client";
import type {
  ApprovalActionSpec,
  ApprovalConfirmationSnapshot,
  ApprovalRecord,
  BlazoRunDetail,
  CommandSpec,
  DashboardState,
  EventRule,
  PageId,
  PluginManifest,
  RuntimeSettings,
  ToastItem,
  Tone,
} from "../api/types";
import { buildSendPreview, defaultDraftForRecord, FALLBACK_CATALOG, isJobBusy } from "../lib/format";

const PAGES: PageId[] = ["overview", "inbox", "stream", "jobs", "rules", "connectors"];

function pageFromHash(): PageId {
  const raw = (typeof window !== "undefined" ? window.location.hash.slice(1) : "") as PageId;
  return PAGES.includes(raw) ? raw : "overview";
}

export interface RunDetailEntry {
  loading: boolean;
  data?: BlazoRunDetail;
  error?: string;
  fetchedAt?: number;
}

interface DashboardStore {
  // Backend state (synced via SSE)
  state: DashboardState;
  catalog: PluginManifest[];
  sseState: "connecting" | "ok" | "err";

  // UI & Navigation state
  currentPage: PageId;
  drawerOpen: boolean;
  inboxStatusFilter: "PENDING_APPROVAL" | "processed" | "all";
  selectedInboxJobId: string | null;
  selectedCorrelationId: string | null;
  selectedRunId: string | null;
  selectedRuleGroup: string | null;
  selectedConnectorId: string;
  connectorSubTab: "config" | "specs";

  // Local edits & transient states (isolated from SSE refreshes)
  draftEdits: Record<string, string>;
  busyActions: Record<string, string>;
  busyCommands: Record<string, boolean>;
  actionErrors: Record<string, string>;
  runDetails: Record<string, RunDetailEntry>;
  toasts: ToastItem[];
  approvalConfirmation: ApprovalConfirmationSnapshot | null;
  approvalError: string;
  webhookModalOpen: boolean;
  commandPaletteOpen: boolean;

  // Actions
  init: () => () => void;
  setPage: (page: PageId) => void;
  setDrawerOpen: (open: boolean) => void;
  setInboxStatusFilter: (filter: "PENDING_APPROVAL" | "processed" | "all") => void;
  setSelectedInboxJobId: (id: string | null) => void;
  setSelectedCorrelationId: (id: string | null) => void;
  setSelectedRunId: (id: string | null) => void;
  setSelectedRuleGroup: (group: string | null) => void;
  setSelectedConnectorId: (id: string) => void;
  setConnectorSubTab: (tab: "config" | "specs") => void;
  setDraftEdit: (jobId: string, text: string) => void;
  clearDraftEdit: (jobId: string) => void;
  addToast: (message: string, tone?: Tone) => void;
  removeToast: (id: string) => void;
  setWebhookModalOpen: (open: boolean) => void;
  setCommandPaletteOpen: (open: boolean) => void;

  // Navigation shortcuts
  openApprovalInInbox: (jobId: string) => void;
  openJobInTrace: (runId: string) => void;
  openConnectorDetail: (connId: string) => void;
  openCorrelationInStream: (corrId: string) => void;

  // Async API actions
  refreshState: () => Promise<void>;
  loadRunDetail: (runId: string) => Promise<void>;
  saveConfig: (nextCfg: Partial<RuntimeSettings>) => Promise<boolean>;
  toggleRule: (rule: EventRule) => Promise<void>;
  invokeCommand: (pluginId: string, command: CommandSpec | string, payload?: Record<string, unknown>) => Promise<void>;
  submitWebhook: (payload: WebhookPayload) => Promise<void>;
  saveDraft: (jobId: string) => Promise<boolean>;
  triggerApprovalAction: (jobId: string, action: ApprovalActionSpec | string) => Promise<void>;
  confirmApprovalSend: () => Promise<void>;
  closeApprovalModal: () => void;
}

const initialState: DashboardState = {
  config: {},
  pipelines: [],
  active_jobs: [],
  approvals: [],
  ingestors: {},
  blazo_online: false,
  blazo_runs: [],
  event_rules: [],
  event_stream: [],
  correlation_contexts: [],
};

export const useDashboardStore = create<DashboardStore>((set, get) => ({
  state: initialState,
  catalog: FALLBACK_CATALOG,
  sseState: "connecting",

  currentPage: pageFromHash(),
  drawerOpen: false,
  inboxStatusFilter: "PENDING_APPROVAL",
  selectedInboxJobId: null,
  selectedCorrelationId: null,
  selectedRunId: null,
  selectedRuleGroup: null,
  selectedConnectorId: "mezon_shadow_bot",
  connectorSubTab: "config",

  draftEdits: {},
  busyActions: {},
  busyCommands: {},
  actionErrors: {},
  runDetails: {},
  toasts: [],
  approvalConfirmation: null,
  approvalError: "",
  webhookModalOpen: false,
  commandPaletteOpen: false,

  init: () => {
    void fetchCatalog()
      .then((list) => {
        if (list.length > 0) set({ catalog: list });
      })
      .catch(() => {
        // Keep FALLBACK_CATALOG on offline error
      });

    void get().refreshState();

    const onHashChange = () => {
      set({ currentPage: pageFromHash(), drawerOpen: false });
    };
    window.addEventListener("hashchange", onHashChange);

    let closed = false;
    let stream: EventSource | null = null;
    let retryTimer: number | null = null;

    const connect = () => {
      if (closed) return;
      stream = new EventSource("/api/v1/dashboard/stream");
      stream.addEventListener("state", (event: MessageEvent) => {
        try {
          const patch = JSON.parse(event.data) as Partial<DashboardState>;
          set((prev) => ({
            sseState: "ok",
            state: { ...prev.state, ...patch },
          }));
        } catch {
          set({ sseState: "err" });
        }
      });
      stream.onerror = () => {
        set({ sseState: "err" });
        if (stream) {
          stream.close();
          stream = null;
        }
        if (!closed && retryTimer == null) {
          retryTimer = window.setTimeout(() => {
            retryTimer = null;
            connect();
          }, 2500);
        }
      };
    };

    connect();

    const onPageHide = () => {
      closed = true;
      stream?.close();
    };
    window.addEventListener("pagehide", onPageHide);

    return () => {
      closed = true;
      window.removeEventListener("hashchange", onHashChange);
      window.removeEventListener("pagehide", onPageHide);
      if (retryTimer != null) window.clearTimeout(retryTimer);
      stream?.close();
    };
  },

  setPage: (page) => {
    if (window.location.hash.slice(1) !== page) {
      window.location.hash = page;
    }
    set({ currentPage: page, drawerOpen: false });
  },
  setDrawerOpen: (open) => set({ drawerOpen: open }),
  setInboxStatusFilter: (filter) => set({ inboxStatusFilter: filter }),
  setSelectedInboxJobId: (id) => set({ selectedInboxJobId: id }),
  setSelectedCorrelationId: (id) => set({ selectedCorrelationId: id }),
  setSelectedRunId: (id) => set({ selectedRunId: id }),
  setSelectedRuleGroup: (group) => set({ selectedRuleGroup: group }),
  setSelectedConnectorId: (id) => set({ selectedConnectorId: id }),
  setConnectorSubTab: (tab) => set({ connectorSubTab: tab }),

  setDraftEdit: (jobId, text) =>
    set((prev) => ({ draftEdits: { ...prev.draftEdits, [jobId]: text } })),
  clearDraftEdit: (jobId) =>
    set((prev) => {
      const next = { ...prev.draftEdits };
      delete next[jobId];
      return { draftEdits: next };
    }),

  addToast: (message, tone = "blue") => {
    const id = `${Date.now()}-${Math.random().toString(36).slice(2, 7)}`;
    set((prev) => ({ toasts: [...prev.toasts, { id, message, tone }] }));
    window.setTimeout(() => {
      get().removeToast(id);
    }, 4200);
  },
  removeToast: (id) =>
    set((prev) => ({ toasts: prev.toasts.filter((t) => t.id !== id) })),

  setWebhookModalOpen: (open) => set({ webhookModalOpen: open }),
  setCommandPaletteOpen: (open) => set({ commandPaletteOpen: open }),

  openApprovalInInbox: (jobId) => {
    const rec = get().state.approvals.find((r) => r.job_id === jobId);
    let filter: "PENDING_APPROVAL" | "processed" | "all" = "all";
    if (rec?.status === "PENDING_APPROVAL") filter = "PENDING_APPROVAL";
    else if (rec) filter = "processed";
    set({ inboxStatusFilter: filter, selectedInboxJobId: jobId });
    get().setPage("inbox");
  },

  openJobInTrace: (runId) => {
    set({ selectedRunId: runId });
    get().setPage("jobs");
    void get().loadRunDetail(runId);
  },

  openConnectorDetail: (connId) => {
    set({ selectedConnectorId: connId, connectorSubTab: "config" });
    get().setPage("connectors");
  },

  openCorrelationInStream: (corrId) => {
    set({ selectedCorrelationId: corrId });
    get().setPage("stream");
  },

  refreshState: async () => {
    try {
      const fresh = await fetchDashboardState();
      set({ state: fresh });
    } catch {
      // Ignore transient poll errors; SSE handles live sync
    }
  },

  loadRunDetail: async (runId) => {
    const existing = get().runDetails[runId];
    if (existing?.loading) return;
    set((prev) => ({
      runDetails: {
        ...prev.runDetails,
        [runId]: { ...prev.runDetails[runId], loading: true },
      },
    }));
    try {
      const data = await apiFetchRunDetail(runId);
      set((prev) => ({
        runDetails: {
          ...prev.runDetails,
          [runId]: { loading: false, data, fetchedAt: Date.now() },
        },
      }));
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      set((prev) => ({
        runDetails: {
          ...prev.runDetails,
          [runId]: { loading: false, data: prev.runDetails[runId]?.data, error: msg, fetchedAt: Date.now() },
        },
      }));
    }
  },

  saveConfig: async (nextCfg) => {
    try {
      const res = await saveDashboardConfig(nextCfg);
      set((prev) => ({
        state: { ...prev.state, config: res.config },
      }));
      get().addToast("Đã lưu cấu hình hệ thống thành công", "emerald");
      return true;
    } catch (err) {
      get().addToast(`Lưu cấu hình thất bại: ${err instanceof Error ? err.message : String(err)}`, "rose");
      return false;
    }
  },

  toggleRule: async (rule) => {
    const updated = { ...rule, enabled: !rule.enabled };
    try {
      await updateEventRule(updated);
      set((prev) => ({
        state: {
          ...prev.state,
          event_rules: prev.state.event_rules.map((r) => (r.id === updated.id ? updated : r)),
        },
      }));
      get().addToast(`${updated.enabled ? "Đã bật" : "Đã tắt"} luật: ${updated.name}`, "emerald");
    } catch (err) {
      get().addToast(`Lỗi cập nhật rule: ${err instanceof Error ? err.message : String(err)}`, "rose");
    }
  },

  invokeCommand: async (pluginId, command, overridePayload) => {
    const cmdId = typeof command === "string" ? command : command.id;
    const label = typeof command === "string" ? command : command.label;
    const payload = overridePayload || (typeof command === "object" ? command.payload : undefined);
    const key = `${pluginId}:${cmdId}`;

    set((prev) => ({ busyCommands: { ...prev.busyCommands, [key]: true } }));
    get().addToast(`Đang thực thi: ${label}…`, "blue");
    try {
      const res = await invokePluginCommand(pluginId, cmdId, payload);
      const summary = formatCommandResult(res.result);
      get().addToast(summary ? `${label}: ${summary}` : `Đã chạy ${label} thành công`, "emerald");
      void get().refreshState();
    } catch (err) {
      get().addToast(`${label} thất bại: ${err instanceof Error ? err.message : String(err)}`, "rose");
    } finally {
      set((prev) => ({ busyCommands: omitKey(prev.busyCommands, key) }));
    }
  },

  submitWebhook: async (payload) => {
    set({ webhookModalOpen: false });
    get().addToast(`Đã gửi Webhook tới pipeline "${payload.pipeline}"`, "blue");
    try {
      await apiSubmitWebhook(payload);
      get().setPage("stream");
      void get().refreshState();
    } catch (err) {
      get().addToast(`Lỗi gửi Webhook: ${err instanceof Error ? err.message : String(err)}`, "rose");
    }
  },

  saveDraft: async (jobId) => {
    const { state, draftEdits, busyActions } = get();
    const rec = state.approvals.find((r) => r.job_id === jobId);
    if (!rec || isJobBusy(rec, busyActions)) return false;

    const draft = draftEdits[jobId] ?? defaultDraftForRecord(rec);
    set((prev) => ({
      busyActions: { ...prev.busyActions, [jobId]: "draft" },
      actionErrors: omitKey(prev.actionErrors, jobId),
    }));
    try {
      const res = await saveApprovalDraft(jobId, draft);
      if (res.record) {
        mergeApprovalRecord(set, res.record);
      }
      set((prev) => ({ draftEdits: omitKey(prev.draftEdits, jobId) }));
      get().addToast("Đã lưu bản nháp", "emerald");
      return true;
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      set((prev) => ({ actionErrors: { ...prev.actionErrors, [jobId]: `Lưu bản nháp thất bại: ${msg}` } }));
      return false;
    } finally {
      set((prev) => ({ busyActions: omitKey(prev.busyActions, jobId) }));
    }
  },

  triggerApprovalAction: async (jobId, action) => {
    const { state, draftEdits, busyActions } = get();
    const rec = state.approvals.find((r) => r.job_id === jobId);
    if (!rec || isJobBusy(rec, busyActions)) return;

    const actionSpec: ApprovalActionSpec =
      typeof action === "string"
        ? { id: action, label: action, confirm: action === "approve", requires_draft: action === "approve" }
        : action;

    if (actionSpec.confirm) {
      const draft = draftEdits[jobId] ?? defaultDraftForRecord(rec);
      if (actionSpec.requires_draft && !draft.trim()) {
        set((prev) => ({ actionErrors: { ...prev.actionErrors, [jobId]: "Nội dung gửi không được để trống." } }));
        return;
      }
      const preview = buildSendPreview(rec, draft, actionSpec);
      set({
        approvalConfirmation: { jobId, draft, ...preview },
        approvalError: "",
      });
      return;
    }

    set((prev) => ({
      busyActions: { ...prev.busyActions, [jobId]: actionSpec.id },
      actionErrors: omitKey(prev.actionErrors, jobId),
    }));
    try {
      const res = await runApprovalAction(jobId, actionSpec.id);
      if (res.record) {
        mergeApprovalRecord(set, res.record);
      }
      get().addToast(`Đã thực hiện: ${actionSpec.label}`, "emerald");
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      set((prev) => ({ actionErrors: { ...prev.actionErrors, [jobId]: msg } }));
    } finally {
      set((prev) => ({ busyActions: omitKey(prev.busyActions, jobId) }));
    }
  },

  confirmApprovalSend: async () => {
    const snapshot = get().approvalConfirmation;
    if (!snapshot) return;
    const { jobId, actionId, requiresDraft, draft } = snapshot;
    const { state, busyActions } = get();
    const rec = state.approvals.find((r) => r.job_id === jobId);
    if (!rec || isJobBusy(rec, busyActions)) {
      set({ approvalError: "Yêu cầu không còn sẵn sàng hoặc đang được xử lý." });
      return;
    }
    const preview = buildSendPreview(rec, draft);
    if (rec.status !== "PENDING_APPROVAL" || preview.content !== snapshot.content || preview.destination !== snapshot.destination) {
      set({ approvalError: "Yêu cầu hoặc đích đến đã thay đổi. Quay lại và kiểm tra trước khi gửi." });
      return;
    }

    set((prev) => ({
      busyActions: { ...prev.busyActions, [jobId]: actionId },
      actionErrors: omitKey(prev.actionErrors, jobId),
      approvalError: "",
    }));

    try {
      if (requiresDraft) {
        const savedRes = await saveApprovalDraft(jobId, draft);
        const saved = savedRes.record;
        if (!saved) throw new Error("Không nhận được bản nháp đã lưu; chưa gửi phản hồi.");
        mergeApprovalRecord(set, saved);

        const savedDraft = defaultDraftForRecord(saved);
        const savedPreview = buildSendPreview(saved, savedDraft);
        if (savedPreview.content !== snapshot.content || savedPreview.destination !== snapshot.destination) {
          throw new Error("Nội dung hoặc đích đến đã thay đổi khi lưu. Kiểm tra lại trước khi gửi.");
        }
      }

      const approveRes = await runApprovalAction(jobId, actionId);
      if (approveRes.record) {
        mergeApprovalRecord(set, approveRes.record);
      }
      set((prev) => ({
        draftEdits: omitKey(prev.draftEdits, jobId),
        approvalConfirmation: null,
        approvalError: "",
      }));
      get().addToast("Đã thực thi phê duyệt thành công", "emerald");
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      set((prev) => ({
        approvalError: msg,
        actionErrors: { ...prev.actionErrors, [jobId]: `Thao tác chưa hoàn tất: ${msg}` },
      }));
    } finally {
      set((prev) => ({ busyActions: omitKey(prev.busyActions, jobId) }));
    }
  },

  closeApprovalModal: () => set({ approvalConfirmation: null, approvalError: "" }),
}));

function formatCommandResult(result: unknown): string {
  if (!result || typeof result !== "object") return "";
  const obj = result as Record<string, unknown>;
  if (typeof obj.output === "string" && obj.output.trim()) return obj.output.trim().slice(0, 80);
  if (typeof obj.total_classified === "number") {
    const queued = Array.isArray(obj.queued_job_ids) ? obj.queued_job_ids.length : 0;
    return `Phân loại ${obj.total_classified}, thêm ${queued} việc`;
  }
  if (typeof obj.channels_checked === "number") {
    return `${obj.channels_checked} channels, ${obj.messages_matched ?? 0} mới`;
  }
  return "";
}

function omitKey<T>(map: Record<string, T>, key: string): Record<string, T> {
  if (!(key in map)) return map;
  const next = { ...map };
  delete next[key];
  return next;
}

function mergeApprovalRecord(
  set: (fn: (prev: DashboardStore) => Partial<DashboardStore>) => void,
  record: ApprovalRecord
) {
  set((prev) => ({
    state: {
      ...prev.state,
      approvals: prev.state.approvals.some((r) => r.job_id === record.job_id)
        ? prev.state.approvals.map((r) => (r.job_id === record.job_id ? record : r))
        : [record, ...prev.state.approvals],
    },
  }));
}
