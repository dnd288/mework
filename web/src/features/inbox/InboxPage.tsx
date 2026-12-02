import { useMemo, useState } from "react";
import {
  AlertCircle,
  ChevronLeft,
  ExternalLink,
  Inbox,
  RotateCcw,
  Save,
  Search,
  Send,
  XCircle,
} from "lucide-react";
import type { ApprovalActionSpec, ApprovalRecord } from "../../api/types";
import {
  defaultDraftForRecord,
  formatRelative,
  getStatusBadge,
  isJobBusy,
  normalizeTone,
} from "../../lib/format";
import { useDashboardStore } from "../../stores/useDashboardStore";
import { Badge } from "../../components/ui/Badge";
import { Button } from "../../components/ui/Button";
import { EmptyState } from "../../components/ui/EmptyState";

const FALLBACK_ACTIONS: ApprovalActionSpec[] = [
  { id: "approve", label: "Phê duyệt & Gửi", variant: "primary", confirm: true, requires_draft: true, allowed_statuses: ["PENDING_APPROVAL"] },
  { id: "rework", label: "Chạy lại", variant: "secondary", allowed_statuses: ["PENDING_APPROVAL", "FAILED"] },
  { id: "dismiss", label: "Bỏ qua", variant: "secondary", allowed_statuses: ["PENDING_APPROVAL", "FAILED"] },
];

export function InboxPage() {
  const state = useDashboardStore((s) => s.state);
  const inboxStatusFilter = useDashboardStore((s) => s.inboxStatusFilter);
  const selectedInboxJobId = useDashboardStore((s) => s.selectedInboxJobId);
  const draftEdits = useDashboardStore((s) => s.draftEdits);
  const busyActions = useDashboardStore((s) => s.busyActions);
  const actionErrors = useDashboardStore((s) => s.actionErrors);

  const setInboxStatusFilter = useDashboardStore((s) => s.setInboxStatusFilter);
  const setSelectedInboxJobId = useDashboardStore((s) => s.setSelectedInboxJobId);
  const setDraftEdit = useDashboardStore((s) => s.setDraftEdit);
  const saveDraft = useDashboardStore((s) => s.saveDraft);
  const triggerApprovalAction = useDashboardStore((s) => s.triggerApprovalAction);
  const openJobInTrace = useDashboardStore((s) => s.openJobInTrace);

  const [search, setSearch] = useState("");
  const [mobileShowDetail, setMobileShowDetail] = useState(false);

  const allSorted = useMemo(
    () =>
      [...(state.approvals || [])].sort(
        (a, b) => new Date(b.updated_at || b.created_at).getTime() - new Date(a.updated_at || a.created_at).getTime()
      ),
    [state.approvals]
  );

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return allSorted.filter((rec) => {
      if (inboxStatusFilter === "PENDING_APPROVAL" && rec.status !== "PENDING_APPROVAL") return false;
      if (inboxStatusFilter === "processed" && rec.status === "PENDING_APPROVAL") return false;
      if (!q) return true;
      return JSON.stringify(rec).toLowerCase().includes(q);
    });
  }, [allSorted, inboxStatusFilter, search]);

  const activeId =
    selectedInboxJobId && allSorted.some((r) => r.job_id === selectedInboxJobId)
      ? selectedInboxJobId
      : filtered[0]?.job_id || allSorted[0]?.job_id || null;

  const selected: ApprovalRecord | undefined = allSorted.find((r) => r.job_id === activeId);

  const selectItem = (jobId: string) => {
    setSelectedInboxJobId(jobId);
    setMobileShowDetail(true);
  };

  const renderDetail = (rec: ApprovalRecord) => {
    const busy = isJobBusy(rec, busyActions);
    const busyAct = busyActions[rec.job_id];
    const errMsg = actionErrors[rec.job_id] || rec.error;
    const statusBadge = getStatusBadge(rec.status);
    const serverDraft = defaultDraftForRecord(rec);
    const hasUnsavedEdit = rec.job_id in draftEdits && draftEdits[rec.job_id] !== serverDraft;
    const currentDraft = rec.job_id in draftEdits ? draftEdits[rec.job_id] : serverDraft;
    const hasDraftContent = currentDraft.trim().length > 0;

    const actions = (rec.actions && rec.actions.length > 0 ? rec.actions : FALLBACK_ACTIONS).filter((act) => {
      const allowed = act.allowed_statuses && act.allowed_statuses.length > 0 ? act.allowed_statuses : ["PENDING_APPROVAL"];
      return allowed.includes(rec.status);
    });
    const showDraftEditor = actions.some((a) => a.requires_draft) || Boolean(serverDraft) || rec.status === "PENDING_APPROVAL";
    const metadataEntries = Object.entries(rec.metadata || {}).filter(
      ([, v]) => v !== undefined && v !== null && String(v).trim() !== ""
    );

    const secondaryActions = actions.filter((a) => a.variant !== "primary");
    const primaryActions = actions.filter((a) => a.variant === "primary");

    const mapVariant = (v?: string): "primary" | "secondary" | "danger" | "ghost" => {
      if (v === "primary" || v === "danger" || v === "ghost") return v;
      return "secondary";
    };

    const actionIcon = (id: string) => {
      if (id === "approve") return <Send className="h-3.5 w-3.5" />;
      if (id === "rework") return <RotateCcw className="h-3.5 w-3.5" />;
      if (id === "dismiss") return <XCircle className="h-3.5 w-3.5" />;
      return null;
    };

    return (
      <div className="flex h-full flex-col overflow-hidden">
        {/* Detail Header */}
        <div className="border-b border-[var(--mz-border)] px-5 py-4 space-y-2 shrink-0">
          <div className="flex items-center gap-2 flex-wrap">
            <button
              type="button"
              onClick={() => setMobileShowDetail(false)}
              className="md:hidden inline-flex items-center gap-1 rounded px-2 py-1 text-[12px] text-[var(--mz-secondary)] hover:bg-[var(--mz-hover)]"
            >
              <ChevronLeft className="h-4 w-4" /> Danh sách
            </button>
            <Badge tone={normalizeTone(rec.badge_tone, "neutral")}>{rec.badge || rec.pipeline_name}</Badge>
            <Badge tone={statusBadge.tone}>{statusBadge.label}</Badge>
            <span className="ml-auto font-mono text-[11px] text-[var(--mz-muted)]">{rec.job_id}</span>
          </div>

          <div className="flex items-start justify-between gap-3">
            <h2 className="text-[15px] font-semibold text-[var(--mz-ink)] leading-snug break-words">
              {rec.title || rec.job_id}
            </h2>
            <div className="flex items-center gap-2 shrink-0">
              {rec.external_url && (
                <a
                  href={rec.external_url}
                  target="_blank"
                  rel="noreferrer"
                  className="inline-flex items-center gap-1 rounded-[var(--mz-radius)] border border-[var(--mz-border)] px-2.5 py-1 text-[11px] text-[var(--mz-secondary)] hover:bg-[var(--mz-hover)] hover:text-[var(--mz-ink)]"
                >
                  Mở liên kết <ExternalLink className="h-3 w-3" />
                </a>
              )}
              <Button size="sm" variant="ghost" onClick={() => openJobInTrace(rec.job_id)}>
                Xem Trace
              </Button>
            </div>
          </div>

          <div className="flex flex-wrap gap-x-4 gap-y-1 text-[11px] text-[var(--mz-secondary)]">
            {rec.subtitle && (
              <span>
                <strong className="text-[var(--mz-ink)]">{rec.subtitle}</strong>
              </span>
            )}
            {rec.channel_label && (
              <span>
                Kênh: <code className="text-[var(--mz-ink)]">{rec.channel_label}</code>
              </span>
            )}
            <span className="text-[var(--mz-muted)]">Cập nhật: {formatRelative(rec.updated_at || rec.created_at)}</span>
          </div>
        </div>

        {/* Detail Body */}
        <div className="flex-1 overflow-y-auto p-5 space-y-4">
          {errMsg && (
            <div className="flex items-start gap-2 rounded-[var(--mz-radius)] border border-[rgba(239,68,68,0.35)] bg-[var(--mz-rose-bg)] px-3.5 py-2.5 text-[12px] text-[var(--mz-rose-text)]">
              <AlertCircle className="h-4 w-4 shrink-0 mt-0.5" />
              <span className="break-words">{errMsg}</span>
            </div>
          )}

          {metadataEntries.length > 0 && (
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5 rounded-[var(--mz-radius-lg)] border border-[var(--mz-border)] bg-[var(--mz-card)] p-3.5">
              {metadataEntries.map(([k, v]) => (
                <div key={k} className="min-w-0">
                  <div className="text-[10px] font-semibold uppercase tracking-wider text-[var(--mz-muted)]">{k}</div>
                  <div className="text-[12px] text-[var(--mz-ink)] break-words whitespace-pre-wrap">{String(v)}</div>
                </div>
              ))}
            </div>
          )}

          {rec.summary && (
            <div className="rounded-[var(--mz-radius-lg)] border border-[var(--mz-border)] bg-[var(--mz-inset)] p-4 space-y-2">
              <div className="text-[11px] font-semibold uppercase tracking-wider text-[var(--mz-muted)]">Tóm tắt</div>
              <pre className="whitespace-pre-wrap break-words text-[12px] text-[var(--mz-ink)] leading-relaxed font-sans">
                {rec.summary}
              </pre>
            </div>
          )}

          {showDraftEditor && (
            <div className="space-y-2">
              <div className="flex items-center justify-between">
                <label className="text-[11px] font-semibold uppercase tracking-wider text-[var(--mz-muted)]">
                  Nội dung phản hồi / Draft
                </label>
                {hasUnsavedEdit && <Badge tone="amber">Chưa lưu chỉnh sửa</Badge>}
              </div>
              <textarea
                value={currentDraft}
                onChange={(e) => setDraftEdit(rec.job_id, e.target.value)}
                rows={8}
                placeholder="Nhập hoặc chỉnh sửa nội dung phản hồi trước khi duyệt…"
                className="w-full rounded-[var(--mz-radius-lg)] border border-[var(--mz-border)] bg-[var(--mz-input-bg)] p-3.5 text-[13px] text-[var(--mz-ink)] placeholder:text-[var(--mz-muted)] focus:border-[var(--mz-accent)] focus:outline-none leading-relaxed"
              />
            </div>
          )}

          {rec.reply_output && (
            <div className="rounded-[var(--mz-radius)] border border-[var(--mz-border)] bg-[var(--mz-inset)] p-3">
              <div className="text-[11px] font-semibold uppercase tracking-wider text-[var(--mz-muted)] mb-1">
                Kết quả thực thi
              </div>
              <pre className="font-mono text-[11px] text-[var(--mz-emerald-text)] whitespace-pre-wrap break-all">
                {rec.reply_output}
              </pre>
            </div>
          )}
        </div>

        {/* Sticky Action Bar */}
        <div className="flex flex-wrap items-center justify-between gap-2 border-t border-[var(--mz-border)] bg-[var(--mz-card)] px-5 py-3 shrink-0">
          <div className="flex flex-wrap items-center gap-2">
            {showDraftEditor && (
              <Button
                variant="secondary"
                size="md"
                disabled={!hasUnsavedEdit && currentDraft === serverDraft}
                loading={busyAct === "draft"}
                onClick={() => void saveDraft(rec.job_id)}
              >
                <Save className="h-3.5 w-3.5" /> Lưu nháp
              </Button>
            )}
            {secondaryActions.map((act) => (
              <Button
                key={act.id}
                variant={mapVariant(act.variant)}
                size="md"
                disabled={busy || (Boolean(act.requires_draft) && !hasDraftContent)}
                loading={busyAct === act.id}
                onClick={() => void triggerApprovalAction(rec.job_id, act)}
              >
                {actionIcon(act.id)}
                {act.label}
              </Button>
            ))}
          </div>

          <div className="flex flex-wrap items-center gap-2">
            {primaryActions.map((act) => (
              <Button
                key={act.id}
                variant="primary"
                size="md"
                disabled={busy || (Boolean(act.requires_draft) && !hasDraftContent)}
                loading={busyAct === act.id}
                onClick={() => void triggerApprovalAction(rec.job_id, act)}
              >
                {actionIcon(act.id)}
                {act.label}
              </Button>
            ))}
          </div>
        </div>
      </div>
    );
  };

  return (
    <div className="flex h-full overflow-hidden">
      {/* Master List */}
      <div
        className={`w-full md:w-[340px] lg:w-[380px] shrink-0 border-r border-[var(--mz-border)] bg-[var(--mz-sidebar)]/40 flex flex-col ${
          mobileShowDetail ? "hidden md:flex" : "flex"
        }`}
      >
        <div className="p-3 border-b border-[var(--mz-border)] space-y-2.5">
          <div className="relative">
            <Search className="h-3.5 w-3.5 text-[var(--mz-muted)] absolute left-3 top-1/2 -translate-y-1/2" />
            <input
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder="Tìm tiêu đề, nguồn, pipeline…"
              className="w-full rounded-[var(--mz-radius)] border border-[var(--mz-border)] bg-[var(--mz-input-bg)] pl-8 pr-3 py-1.5 text-[12px] text-[var(--mz-ink)] placeholder:text-[var(--mz-muted)] focus:border-[var(--mz-accent)] focus:outline-none"
            />
          </div>

          <div className="flex items-center justify-between gap-2">
            <div className="inline-flex rounded-[var(--mz-radius)] bg-[var(--mz-inset)] p-0.5 border border-[var(--mz-border)]">
              {(
                [
                  ["PENDING_APPROVAL", "Chờ duyệt"],
                  ["processed", "Đã xử lý"],
                  ["all", "Tất cả"],
                ] as const
              ).map(([key, label]) => (
                <button
                  key={key}
                  type="button"
                  onClick={() => setInboxStatusFilter(key)}
                  className={`rounded-[4px] px-2.5 py-1 text-[11px] font-medium transition-colors cursor-pointer ${
                    inboxStatusFilter === key
                      ? "bg-[var(--mz-raised)] text-[var(--mz-ink)]"
                      : "text-[var(--mz-muted)] hover:text-[var(--mz-secondary)]"
                  }`}
                >
                  {label}
                </button>
              ))}
            </div>
            <span className="text-[11px] text-[var(--mz-muted)] tabular-nums">
              {filtered.length} / {allSorted.length}
            </span>
          </div>
        </div>

        <div className="flex-1 overflow-y-auto divide-y divide-[var(--mz-border)]">
          {filtered.length === 0 ? (
            <EmptyState icon={<Inbox className="h-6 w-6 opacity-60" />} title="Không có yêu cầu khớp bộ lọc" />
          ) : (
            filtered.map((rec) => {
              const badge = getStatusBadge(rec.status);
              const isSel = selected?.job_id === rec.job_id;

              return (
                <button
                  key={rec.job_id}
                  type="button"
                  onClick={() => selectItem(rec.job_id)}
                  className={`flex w-full flex-col gap-1.5 px-3.5 py-3 text-left transition-colors cursor-pointer ${
                    isSel ? "bg-[var(--mz-raised)] border-l-2 border-l-[var(--mz-accent)]" : "hover:bg-[var(--mz-hover)]"
                  }`}
                >
                  <div className="flex items-center gap-2 min-w-0">
                    <Badge tone={normalizeTone(rec.badge_tone, "neutral")}>{rec.badge || rec.pipeline_name}</Badge>
                    <span className="text-[12px] font-medium text-[var(--mz-ink)] truncate flex-1">
                      {rec.title || rec.job_id}
                    </span>
                  </div>
                  <div className="flex items-center justify-between gap-2 text-[11px] text-[var(--mz-muted)]">
                    <span className="truncate">{rec.subtitle || rec.channel_label || rec.job_id}</span>
                    <Badge tone={badge.tone}>{badge.label}</Badge>
                  </div>
                </button>
              );
            })
          )}
        </div>
      </div>

      {/* Detail Pane */}
      <div className={`flex-1 min-w-0 bg-[var(--mz-bg-app)] ${mobileShowDetail ? "flex flex-col" : "hidden md:flex md:flex-col"}`}>
        {selected ? (
          renderDetail(selected)
        ) : (
          <EmptyState
            icon={<Inbox className="h-8 w-8 opacity-50" />}
            title="Chọn một yêu cầu trong Hộp thư duyệt để xem và phản hồi"
          />
        )}
      </div>
    </div>
  );
}
