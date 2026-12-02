import type {
  ApprovalActionSpec,
  ApprovalConfirmationSnapshot,
  ApprovalRecord,
  CorrelationContext,
  DashboardState,
  PluginManifest,
  Tone,
} from "../api/types";

export const BUSY_CORE_STATUSES = new Set(["EXECUTING", "SENDING", "REWORKING"]);

export const FALLBACK_CATALOG: PluginManifest[] = [
  {
    id: "mezon_shadow_bot",
    name: "Shadow Bot",
    tier: "core",
    category: "mezon_core",
    icon: "eye",
    subtitle: "Lắng nghe tin nhắn Mezon realtime qua WebSocket / MCP bridge",
    triggers: [],
    executes: [],
  },
  {
    id: "mezon_bot",
    name: "Mezon Bot (SDK)",
    tier: "core",
    category: "mezon_core",
    icon: "bot",
    subtitle: "Gửi DM thông báo kèm nút duyệt & nhận tương tác bấm nút",
    triggers: [],
    executes: [],
  },
  {
    id: "mezon_cli",
    name: "Mezon CLI MCP",
    tier: "core",
    category: "mezon_core",
    icon: "terminal",
    subtitle: "Thực thi phản hồi dưới quyền tài khoản Mezon Desktop (:3179)",
    triggers: [],
    executes: [],
  },
  {
    id: "agent_runner",
    name: "Agent Runner",
    tier: "core",
    category: "hybrid",
    icon: "cpu",
    subtitle: "Chạy Coding Agent CLI (claude / codex / pi / …) & stream OTLP trace",
    triggers: [],
    executes: [],
  },
  {
    id: "webhook",
    name: "HTTP Webhook",
    tier: "core",
    category: "trigger",
    icon: "globe",
    subtitle: "Cổng HTTP POST /api/v1/webhook tiếp nhận sự kiện bên ngoài",
    triggers: [],
    executes: [],
  },
];

export function formatMs(ms?: number | null): string {
  if (ms == null || Number.isNaN(ms)) return "—";
  if (ms < 1000) return `${Math.max(0, Math.round(ms))}ms`;
  const totalSec = Math.floor(ms / 1000);
  if (totalSec < 60) return `${(ms / 1000).toFixed(1)}s`;
  const min = Math.floor(totalSec / 60);
  const sec = totalSec % 60;
  return `${min}m ${sec}s`;
}

export function formatClock(isoOrMs?: string | number | null): string {
  if (isoOrMs == null || isoOrMs === "") return "—";
  const d = new Date(isoOrMs);
  if (Number.isNaN(d.getTime())) return "—";
  return d.toLocaleTimeString("vi-VN", { hour12: false });
}

export function formatRelative(isoOrMs?: string | number | null): string {
  if (isoOrMs == null || isoOrMs === "") return "—";
  const ts = typeof isoOrMs === "number" ? isoOrMs : Date.parse(isoOrMs);
  if (Number.isNaN(ts)) return "—";
  const diff = Math.max(0, Math.floor((Date.now() - ts) / 1000));
  if (diff < 60) return `${diff}s trước`;
  if (diff < 3600) return `${Math.floor(diff / 60)}m trước`;
  if (diff < 86400) return `${Math.floor(diff / 3600)}h trước`;
  return `${Math.floor(diff / 86400)}d trước`;
}

export function formatTokens(n?: number | null): string {
  if (n == null || n === 0) return "0";
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(2)}M`;
  if (n >= 1_000) return `${(n / 1_000).toFixed(1)}k`;
  return String(n);
}

export function formatCost(c?: number | null): string {
  if (c == null || c === 0) return "$0.00";
  if (c < 0.01) return `$${c.toFixed(4)}`;
  return `$${c.toFixed(2)}`;
}

export function isStatusBusy(status: string): boolean {
  if (BUSY_CORE_STATUSES.has(status)) return true;
  return status.endsWith("ING") && status !== "PENDING_APPROVAL";
}

export function isJobBusy(rec: ApprovalRecord, busyMap: Record<string, string>): boolean {
  return Boolean(busyMap[rec.job_id]) || Boolean(rec.is_processing) || isStatusBusy(rec.status);
}

export function defaultDraftForRecord(rec: ApprovalRecord): string {
  if (rec.draft_content !== undefined) return rec.draft_content;
  return rec.result || "";
}

export function normalizeTone(tone?: string, fallback: Tone = "neutral"): Tone {
  switch (tone) {
    case "emerald":
    case "amber":
    case "blue":
    case "rose":
    case "violet":
    case "neutral":
      return tone;
    default:
      return fallback;
  }
}

export function getStatusBadge(state: string): { label: string; tone: Tone } {
  switch (state) {
    case "RUNNING_PROCESS":
    case "EXECUTING":
      return { label: "Đang chạy", tone: "blue" };
    case "DM_SENT_READY":
    case "PENDING_APPROVAL":
      return { label: "Chờ duyệt", tone: "amber" };
    case "REPLIED":
    case "APPROVED":
      return { label: "Đã duyệt", tone: "emerald" };
    case "IGNORED":
    case "DISMISSED":
      return { label: "Bỏ qua", tone: "neutral" };
    case "FAILED":
      return { label: "Thất bại", tone: "rose" };
    case "SENDING":
      return { label: "Đang gửi…", tone: "blue" };
    case "REWORKING":
      return { label: "Đang chạy lại…", tone: "blue" };
    case "REWORKED":
      return { label: "Đã chạy lại", tone: "blue" };
    default:
      if (state.endsWith("ING")) {
        return { label: state, tone: "blue" };
      }
      return { label: state || "Khác", tone: "neutral" };
  }
}

export function buildSendPreview(
  rec: ApprovalRecord,
  draft: string,
  action?: ApprovalActionSpec
): Omit<ApprovalConfirmationSnapshot, "jobId" | "draft"> {
  const content = draft.trim();
  const destination =
    (rec.destination && rec.destination.trim()) ||
    `Pipeline: ${rec.pipeline_name}\nChannel: ${rec.channel_label || rec.channel_id || "N/A"}`;
  return {
    actionId: action?.id || "approve",
    actionLabel: action?.label || "Phê duyệt & Gửi",
    requiresDraft: Boolean(action?.requires_draft),
    content,
    destination,
  };
}

export function buildUnifiedContexts(
  state: DashboardState
): Array<CorrelationContext & { approval?: ApprovalRecord | null }> {
  const map = new Map<string, CorrelationContext & { approval?: ApprovalRecord | null }>();
  for (const ctx of state.correlation_contexts || []) {
    map.set(ctx.correlation_id, { ...ctx, approval: null });
  }
  const sortedApprovals = [...(state.approvals || [])].sort(
    (a, b) => new Date(a.created_at).getTime() - new Date(b.created_at).getTime()
  );
  for (const rec of sortedApprovals) {
    const cid =
      (typeof rec.payload?.correlation_id === "string" && rec.payload.correlation_id) ||
      `corr:${rec.pipeline_name}:${rec.job_id}`;

    const existing = map.get(cid) || {
      correlation_id: cid,
      flow_type: rec.pipeline_name || "workflow",
      title: rec.title || rec.job_id,
      state: rec.status,
      job_id: rec.job_id,
      data: rec.payload || {},
      check_logs: Array.isArray(rec.payload?.check_logs) ? (rec.payload?.check_logs as string[]) : [],
      event_ids: [],
      created_at: rec.created_at,
      updated_at: rec.updated_at || rec.created_at,
      approval: null,
    };

    existing.job_id = rec.job_id;
    existing.approval = rec;
    if (rec.status === "APPROVED") existing.state = "REPLIED";
    else if (rec.status === "DISMISSED") existing.state = "IGNORED";
    else if (rec.status === "PENDING_APPROVAL") existing.state = "DM_SENT_READY";
    else existing.state = rec.status;
    map.set(cid, existing);
  }
  return Array.from(map.values()).sort(
    (a, b) => new Date(b.updated_at).getTime() - new Date(a.updated_at).getTime()
  );
}

export interface ConnectorLiveStatus {
  label: string;
  tone: Tone;
  online: boolean;
  warning?: boolean;
  shortMeta: string;
}

export function computeConnectorStatus(connId: string, state: DashboardState): ConnectorLiveStatus {
  const rep = state.ingestors?.[connId];
  if (!rep) {
    return { label: "Offline", tone: "neutral", online: false, shortMeta: connId };
  }
  const st = rep.state || "UNKNOWN";
  const online = rep.online !== undefined ? Boolean(rep.online) : st === "CONNECTED" || st === "ONLINE" || st === "READY" || st === "LISTENING";
  const tone = normalizeTone(rep.tone, online ? "emerald" : rep.last_error ? "rose" : "amber");
  return {
    label: rep.label || st,
    tone,
    online,
    warning: Boolean(rep.warning),
    shortMeta: rep.short_meta || rep.message || connId,
  };
}

export function computeSystemHealth(
  state: DashboardState,
  sseState: "connecting" | "ok" | "err"
): { state: "ok" | "warn" | "err"; text: string } {
  if (sseState === "err") {
    return { state: "err", text: "Mất kết nối luồng SSE tới daemon" };
  }
  if (sseState === "connecting") {
    return { state: "warn", text: "Đang kết nối luồng dữ liệu trực tiếp…" };
  }
  const failed = (state.approvals || []).filter((r) => r.status === "FAILED").length;
  const ingestorErr = Object.values(state.ingestors || {}).some((rep) => Boolean(rep?.last_error));
  if (failed > 0 || ingestorErr) {
    return { state: "warn", text: "Daemon online — có cảnh báo hoặc tác vụ lỗi cần kiểm tra" };
  }
  return { state: "ok", text: "Hệ thống hoạt động bình thường (SSE live)" };
}
