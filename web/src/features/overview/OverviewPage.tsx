import { ArrowRight, CheckCircle2, Clock, FileCode2, Inbox, PlugZap } from "lucide-react";
import {
  buildUnifiedContexts,
  computeConnectorStatus,
  formatRelative,
  getStatusBadge,
  normalizeTone,
} from "../../lib/format";
import { useDashboardStore } from "../../stores/useDashboardStore";
import { Badge } from "../../components/ui/Badge";
import { ConnectorIcon } from "../../components/ui/ConnectorIcon";
import { EmptyState } from "../../components/ui/EmptyState";

export function OverviewPage() {
  const state = useDashboardStore((s) => s.state);
  const catalog = useDashboardStore((s) => s.catalog);
  const openApprovalInInbox = useDashboardStore((s) => s.openApprovalInInbox);
  const openConnectorDetail = useDashboardStore((s) => s.openConnectorDetail);
  const openCorrelationInStream = useDashboardStore((s) => s.openCorrelationInStream);
  const setPage = useDashboardStore((s) => s.setPage);

  const pendingApprovals = (state.approvals || [])
    .filter((r) => r.status === "PENDING_APPROVAL")
    .sort((a, b) => new Date(b.updated_at || b.created_at).getTime() - new Date(a.updated_at || a.created_at).getTime());

  const activeJobs = state.active_jobs || [];
  const contexts = buildUnifiedContexts(state).slice(0, 8);
  const connectorStatuses = catalog.map((c) => ({
    manifest: c,
    status: computeConnectorStatus(c.id, state),
  }));
  const onlineConnectors = connectorStatuses.filter((x) => x.status.online).length;
  const enabledRulesCount = (state.event_rules || []).filter((r) => r.enabled).length;
  const eventsCount = (state.event_stream || []).length;
  const pluginsCount = catalog.filter((c) => c.tier === "plugin").length;

  return (
    <div className="h-full overflow-y-auto p-4 md:p-6 space-y-6">
      {/* KPI Strip */}
      <div className="grid grid-cols-2 lg:grid-cols-4 gap-3.5">
        <button
          type="button"
          onClick={() => setPage("inbox")}
          className="text-left rounded-[var(--mz-radius-lg)] border border-[var(--mz-border)] bg-[var(--mz-card)] p-4 hover:border-[var(--mz-border-strong)] transition-colors cursor-pointer"
        >
          <div className="flex items-center justify-between text-[var(--mz-muted)] text-[11px] font-semibold uppercase tracking-wider">
            <span>Chờ phê duyệt</span>
            <Inbox className="h-4 w-4 text-[var(--mz-amber-text)]" />
          </div>
          <div className="mt-2 text-2xl font-semibold tabular-nums text-[var(--mz-ink)]">
            {pendingApprovals.length}
          </div>
          <div className="mt-1 text-[11px] text-[var(--mz-secondary)]">
            Tổng {(state.approvals || []).length} yêu cầu đã ghi nhận
          </div>
        </button>

        <button
          type="button"
          onClick={() => setPage("jobs")}
          className="text-left rounded-[var(--mz-radius-lg)] border border-[var(--mz-border)] bg-[var(--mz-card)] p-4 hover:border-[var(--mz-border-strong)] transition-colors cursor-pointer"
        >
          <div className="flex items-center justify-between text-[var(--mz-muted)] text-[11px] font-semibold uppercase tracking-wider">
            <span>Đang chạy</span>
            <Clock className="h-4 w-4 text-[var(--mz-blue-text)]" />
          </div>
          <div className="mt-2 text-2xl font-semibold tabular-nums text-[var(--mz-ink)]">{activeJobs.length}</div>
          <div className="mt-1 text-[11px] text-[var(--mz-secondary)]">
            Blazo: {state.blazo_online ? "Online" : "Offline"} · {(state.blazo_runs || []).length} runs
          </div>
        </button>

        <button
          type="button"
          onClick={() => setPage("connectors")}
          className="text-left rounded-[var(--mz-radius-lg)] border border-[var(--mz-border)] bg-[var(--mz-card)] p-4 hover:border-[var(--mz-border-strong)] transition-colors cursor-pointer"
        >
          <div className="flex items-center justify-between text-[var(--mz-muted)] text-[11px] font-semibold uppercase tracking-wider">
            <span>Core & Plugins</span>
            <PlugZap className="h-4 w-4 text-[var(--mz-emerald-text)]" />
          </div>
          <div className="mt-2 text-2xl font-semibold tabular-nums text-[var(--mz-ink)]">
            {onlineConnectors} <span className="text-sm font-normal text-[var(--mz-muted)]">/ {catalog.length}</span>
          </div>
          <div className="mt-1 text-[11px] text-[var(--mz-secondary)]">
            Agent: {state.config?.agent_bin || "claude"} · {pluginsCount} plugins active
          </div>
        </button>

        <button
          type="button"
          onClick={() => setPage("rules")}
          className="text-left rounded-[var(--mz-radius-lg)] border border-[var(--mz-border)] bg-[var(--mz-card)] p-4 hover:border-[var(--mz-border-strong)] transition-colors cursor-pointer"
        >
          <div className="flex items-center justify-between text-[var(--mz-muted)] text-[11px] font-semibold uppercase tracking-wider">
            <span>Luật & Sự kiện</span>
            <FileCode2 className="h-4 w-4 text-[var(--mz-violet-text)]" />
          </div>
          <div className="mt-2 text-2xl font-semibold tabular-nums text-[var(--mz-ink)]">
            {enabledRulesCount}
            <span className="text-sm font-normal text-[var(--mz-muted)]"> / {(state.event_rules || []).length}</span>
          </div>
          <div className="mt-1 text-[11px] text-[var(--mz-secondary)]">
            {eventsCount} sự kiện · {(state.pipelines || []).length} pipelines
          </div>
        </button>
      </div>

      {/* Main 2-column grid */}
      <div className="grid grid-cols-1 xl:grid-cols-3 gap-5">
        {/* Pending approvals */}
        <section className="xl:col-span-2 rounded-[var(--mz-radius-lg)] border border-[var(--mz-border)] bg-[var(--mz-card)] overflow-hidden flex flex-col">
          <div className="flex items-center justify-between border-b border-[var(--mz-border)] px-4 py-3">
            <div className="flex items-center gap-2">
              <h2 className="text-[13px] font-semibold text-[var(--mz-ink)]">Cần phê duyệt</h2>
              {pendingApprovals.length > 0 && <Badge tone="amber">{pendingApprovals.length}</Badge>}
            </div>
            <button
              type="button"
              onClick={() => setPage("inbox")}
              className="inline-flex items-center gap-1 text-[12px] text-[var(--mz-secondary)] hover:text-[var(--mz-ink)] cursor-pointer"
            >
              Mở Hộp thư <ArrowRight className="h-3.5 w-3.5" />
            </button>
          </div>

          {pendingApprovals.length === 0 ? (
            <EmptyState
              icon={<CheckCircle2 className="h-7 w-7 text-[var(--mz-emerald-text)] opacity-75" />}
              title="Không có yêu cầu chờ duyệt"
              description="Khi Shadow Bot, Webhook hoặc các Plugin đang bật phát hiện việc cần xử lý, thẻ duyệt sẽ xuất hiện ở đây."
            />
          ) : (
            <div className="divide-y divide-[var(--mz-border)]">
              {pendingApprovals.slice(0, 6).map((rec) => {
                const title = rec.title || rec.job_id;
                const badgeTone = normalizeTone(rec.badge_tone, "amber");
                return (
                  <button
                    key={rec.job_id}
                    type="button"
                    onClick={() => openApprovalInInbox(rec.job_id)}
                    className="flex w-full items-center gap-3 px-4 py-3 text-left hover:bg-[var(--mz-hover)] transition-colors cursor-pointer"
                  >
                    <Badge tone={badgeTone}>{rec.badge || rec.pipeline_name}</Badge>
                    <div className="flex-1 min-w-0">
                      <div className="text-[13px] font-medium text-[var(--mz-ink)] truncate">{title}</div>
                      <div className="text-[11px] text-[var(--mz-muted)] truncate">
                        {rec.subtitle || rec.channel_label || rec.job_id}
                      </div>
                    </div>
                    <span className="text-[11px] font-mono text-[var(--mz-muted)] shrink-0">
                      {formatRelative(rec.updated_at || rec.created_at)}
                    </span>
                  </button>
                );
              })}
            </div>
          )}
        </section>

        {/* Connector Grid */}
        <section className="rounded-[var(--mz-radius-lg)] border border-[var(--mz-border)] bg-[var(--mz-card)] overflow-hidden flex flex-col">
          <div className="flex items-center justify-between border-b border-[var(--mz-border)] px-4 py-3">
            <h2 className="text-[13px] font-semibold text-[var(--mz-ink)]">Trạng thái kết nối</h2>
            <button
              type="button"
              onClick={() => setPage("connectors")}
              className="inline-flex items-center gap-1 text-[12px] text-[var(--mz-secondary)] hover:text-[var(--mz-ink)] cursor-pointer"
            >
              Cấu hình <ArrowRight className="h-3.5 w-3.5" />
            </button>
          </div>
          <div className="divide-y divide-[var(--mz-border)]">
            {connectorStatuses.map(({ manifest, status }) => (
              <button
                key={manifest.id}
                type="button"
                onClick={() => openConnectorDetail(manifest.id)}
                className="flex w-full items-center gap-3 px-4 py-2.5 text-left hover:bg-[var(--mz-hover)] transition-colors cursor-pointer"
              >
                <span className="flex h-8 w-8 shrink-0 items-center justify-center rounded-[var(--mz-radius)] bg-[var(--mz-inset)] border border-[var(--mz-border)] text-[var(--mz-secondary)]">
                  <ConnectorIcon icon={manifest.icon} className="h-4 w-4" />
                </span>
                <div className="flex-1 min-w-0">
                  <div className="text-[13px] font-medium text-[var(--mz-ink)] truncate">{manifest.name}</div>
                  <div className="text-[11px] text-[var(--mz-muted)] truncate">{status.shortMeta}</div>
                </div>
                <Badge tone={status.tone}>{status.label}</Badge>
              </button>
            ))}
          </div>
        </section>
      </div>

      {/* Recent Flows */}
      <section className="rounded-[var(--mz-radius-lg)] border border-[var(--mz-border)] bg-[var(--mz-card)] overflow-hidden">
        <div className="flex items-center justify-between border-b border-[var(--mz-border)] px-4 py-3">
          <h2 className="text-[13px] font-semibold text-[var(--mz-ink)]">Luồng xử lý gần đây</h2>
          <button
            type="button"
            onClick={() => setPage("stream")}
            className="inline-flex items-center gap-1 text-[12px] text-[var(--mz-secondary)] hover:text-[var(--mz-ink)] cursor-pointer"
          >
            Xem tất cả <ArrowRight className="h-3.5 w-3.5" />
          </button>
        </div>

        {contexts.length === 0 ? (
          <EmptyState title="Chưa có luồng sự kiện nào được ghi nhận." />
        ) : (
          <div className="divide-y divide-[var(--mz-border)]">
            {contexts.map((ctx) => {
              const badge = getStatusBadge(ctx.state);
              return (
                <button
                  key={ctx.correlation_id}
                  type="button"
                  onClick={() => openCorrelationInStream(ctx.correlation_id)}
                  className="flex w-full items-center gap-3 px-4 py-2.5 text-left hover:bg-[var(--mz-hover)] transition-colors cursor-pointer"
                >
                  <Badge tone={badge.tone}>{badge.label}</Badge>
                  <span className="flex-1 text-[13px] text-[var(--mz-ink)] truncate">{ctx.title}</span>
                  <span className="hidden sm:inline font-mono text-[11px] text-[var(--mz-muted)]">
                    {ctx.correlation_id}
                  </span>
                  <span className="font-mono text-[11px] text-[var(--mz-muted)] shrink-0">
                    {formatRelative(ctx.updated_at)}
                  </span>
                </button>
              );
            })}
          </div>
        )}
      </section>
    </div>
  );
}
