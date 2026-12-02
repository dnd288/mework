import { useMemo, useState } from "react";
import { Activity, ChevronLeft, Search } from "lucide-react";
import { buildUnifiedContexts, formatClock, formatRelative, getStatusBadge } from "../../lib/format";
import { useDashboardStore } from "../../stores/useDashboardStore";
import { Badge } from "../../components/ui/Badge";
import { EmptyState } from "../../components/ui/EmptyState";

export function StreamPage() {
  const state = useDashboardStore((s) => s.state);
  const selectedCorrelationId = useDashboardStore((s) => s.selectedCorrelationId);
  const setSelectedCorrelationId = useDashboardStore((s) => s.setSelectedCorrelationId);
  const openApprovalInInbox = useDashboardStore((s) => s.openApprovalInInbox);
  const openJobInTrace = useDashboardStore((s) => s.openJobInTrace);

  const [mode, setMode] = useState<"contexts" | "events">("contexts");
  const [search, setSearch] = useState("");
  const [selectedEventId, setSelectedEventId] = useState<string | null>(null);
  const [mobileShowDetail, setMobileShowDetail] = useState(false);

  const contexts = useMemo(() => buildUnifiedContexts(state), [state]);
  const events = useMemo(
    () =>
      [...(state.event_stream || [])].sort(
        (a, b) => new Date(b.created_at).getTime() - new Date(a.created_at).getTime()
      ),
    [state.event_stream]
  );

  const q = search.trim().toLowerCase();
  const filteredContexts = useMemo(
    () => (q ? contexts.filter((c) => JSON.stringify(c).toLowerCase().includes(q)) : contexts),
    [contexts, q]
  );
  const filteredEvents = useMemo(
    () => (q ? events.filter((e) => JSON.stringify(e).toLowerCase().includes(q)) : events),
    [events, q]
  );

  const activeCorrId =
    selectedCorrelationId && filteredContexts.some((c) => c.correlation_id === selectedCorrelationId)
      ? selectedCorrelationId
      : filteredContexts[0]?.correlation_id || null;
  const activeContext = filteredContexts.find((c) => c.correlation_id === activeCorrId);

  const activeEventId =
    selectedEventId && filteredEvents.some((e) => e.id === selectedEventId)
      ? selectedEventId
      : filteredEvents[0]?.id || null;
  const activeEvent = filteredEvents.find((e) => e.id === activeEventId);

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
              placeholder="Lọc theo correlation, PR, topic…"
              className="w-full rounded-[var(--mz-radius)] border border-[var(--mz-border)] bg-[var(--mz-input-bg)] pl-8 pr-3 py-1.5 text-[12px] text-[var(--mz-ink)] placeholder:text-[var(--mz-muted)] focus:border-[var(--mz-accent)] focus:outline-none"
            />
          </div>

          <div className="inline-flex rounded-[var(--mz-radius)] bg-[var(--mz-inset)] p-0.5 border border-[var(--mz-border)]">
            <button
              type="button"
              onClick={() => setMode("contexts")}
              className={`rounded-[4px] px-3 py-1 text-[11px] font-medium cursor-pointer ${
                mode === "contexts" ? "bg-[var(--mz-raised)] text-[var(--mz-ink)]" : "text-[var(--mz-muted)]"
              }`}
            >
              Theo luồng ({filteredContexts.length})
            </button>
            <button
              type="button"
              onClick={() => setMode("events")}
              className={`rounded-[4px] px-3 py-1 text-[11px] font-medium cursor-pointer ${
                mode === "events" ? "bg-[var(--mz-raised)] text-[var(--mz-ink)]" : "text-[var(--mz-muted)]"
              }`}
            >
              Sự kiện ({filteredEvents.length})
            </button>
          </div>
        </div>

        <div className="flex-1 overflow-y-auto divide-y divide-[var(--mz-border)]">
          {mode === "contexts" ? (
            filteredContexts.length === 0 ? (
              <EmptyState icon={<Activity className="h-6 w-6 opacity-50" />} title="Chưa có correlation context." />
            ) : (
              filteredContexts.map((ctx) => {
                const badge = getStatusBadge(ctx.state);
                const sel = ctx.correlation_id === activeCorrId;
                return (
                  <button
                    key={ctx.correlation_id}
                    type="button"
                    onClick={() => {
                      setSelectedCorrelationId(ctx.correlation_id);
                      setMobileShowDetail(true);
                    }}
                    className={`flex w-full flex-col gap-1 px-3.5 py-3 text-left cursor-pointer ${
                      sel ? "bg-[var(--mz-raised)] border-l-2 border-l-[var(--mz-accent)]" : "hover:bg-[var(--mz-hover)]"
                    }`}
                  >
                    <div className="flex items-center justify-between gap-2">
                      <Badge tone={badge.tone}>{badge.label}</Badge>
                      <span className="font-mono text-[10px] text-[var(--mz-muted)]">
                        {formatRelative(ctx.updated_at)}
                      </span>
                    </div>
                    <div className="text-[12px] font-medium text-[var(--mz-ink)] truncate">{ctx.title}</div>
                    <div className="font-mono text-[10px] text-[var(--mz-muted)] truncate">{ctx.correlation_id}</div>
                  </button>
                );
              })
            )
          ) : filteredEvents.length === 0 ? (
            <EmptyState icon={<Activity className="h-6 w-6 opacity-50" />} title="Chưa có sự kiện nào." />
          ) : (
            filteredEvents.map((ev) => {
              const sel = ev.id === activeEventId;
              return (
                <button
                  key={ev.id}
                  type="button"
                  onClick={() => {
                    setSelectedEventId(ev.id);
                    setMobileShowDetail(true);
                  }}
                  className={`flex w-full flex-col gap-1 px-3.5 py-2.5 text-left cursor-pointer ${
                    sel ? "bg-[var(--mz-raised)] border-l-2 border-l-[var(--mz-accent)]" : "hover:bg-[var(--mz-hover)]"
                  }`}
                >
                  <div className="flex items-center justify-between gap-2">
                    <span className="font-mono text-[11px] font-semibold text-[var(--mz-blue-text)] truncate">
                      {ev.topic}
                    </span>
                    <span className="font-mono text-[10px] text-[var(--mz-muted)] shrink-0">
                      {formatClock(ev.created_at)}
                    </span>
                  </div>
                  <div className="text-[12px] text-[var(--mz-ink)] line-clamp-2">{ev.summary}</div>
                </button>
              );
            })
          )}
        </div>
      </div>

      {/* Detail Pane */}
      <div className={`flex-1 min-w-0 overflow-y-auto p-5 ${mobileShowDetail ? "flex flex-col" : "hidden md:block"}`}>
        <button
          type="button"
          onClick={() => setMobileShowDetail(false)}
          className="md:hidden mb-3 inline-flex items-center gap-1 rounded px-2 py-1 text-[12px] text-[var(--mz-secondary)] hover:bg-[var(--mz-hover)]"
        >
          <ChevronLeft className="h-4 w-4" /> Danh sách
        </button>

        {mode === "contexts" ? (
          activeContext ? (
            <div className="space-y-5">
              <div className="flex flex-wrap items-start justify-between gap-3 border-b border-[var(--mz-border)] pb-4">
                <div className="space-y-1.5 min-w-0">
                  <div className="flex items-center gap-2 flex-wrap">
                    <Badge tone={getStatusBadge(activeContext.state).tone}>
                      {getStatusBadge(activeContext.state).label}
                    </Badge>
                    <Badge tone="neutral">{activeContext.flow_type}</Badge>
                    <span className="font-mono text-[11px] text-[var(--mz-muted)]">
                      {activeContext.correlation_id}
                    </span>
                  </div>
                  <h2 className="text-[15px] font-semibold text-[var(--mz-ink)] break-words">
                    {activeContext.title}
                  </h2>
                </div>
                <div className="flex items-center gap-2">
                  {activeContext.approval && (
                    <button
                      type="button"
                      onClick={() => openApprovalInInbox(activeContext.approval!.job_id)}
                      className="rounded-[var(--mz-radius)] border border-[var(--mz-border-strong)] bg-[var(--mz-raised)] px-3 py-1.5 text-[12px] font-medium hover:bg-[var(--mz-hover)] cursor-pointer"
                    >
                      Mở trong Inbox
                    </button>
                  )}
                  {activeContext.job_id && (
                    <button
                      type="button"
                      onClick={() => openJobInTrace(activeContext.job_id!)}
                      className="rounded-[var(--mz-radius)] border border-[var(--mz-border-strong)] bg-[var(--mz-raised)] px-3 py-1.5 text-[12px] font-medium hover:bg-[var(--mz-hover)] cursor-pointer"
                    >
                      Xem Trace
                    </button>
                  )}
                </div>
              </div>

              {activeContext.check_logs && activeContext.check_logs.length > 0 && (
                <div className="space-y-2">
                  <h3 className="text-[11px] font-semibold uppercase tracking-wider text-[var(--mz-muted)]">
                    Nhật ký tiến trình (30s checks)
                  </h3>
                  <div className="rounded-[var(--mz-radius-lg)] border border-[var(--mz-border)] bg-[var(--mz-inset)] p-3 font-mono text-[11px] text-[var(--mz-secondary)] space-y-1">
                    {activeContext.check_logs.map((line, i) => (
                      <div key={i}>{line}</div>
                    ))}
                  </div>
                </div>
              )}

              <div className="space-y-2">
                <h3 className="text-[11px] font-semibold uppercase tracking-wider text-[var(--mz-muted)]">
                  Sự kiện liên quan
                </h3>
                <div className="rounded-[var(--mz-radius-lg)] border border-[var(--mz-border)] bg-[var(--mz-card)] divide-y divide-[var(--mz-border)]">
                  {events
                    .filter((e) => e.correlation_id === activeContext.correlation_id)
                    .map((ev) => (
                      <div key={ev.id} className="p-3 space-y-1">
                        <div className="flex items-center justify-between gap-2 text-[11px]">
                          <span className="font-mono font-semibold text-[var(--mz-blue-text)]">{ev.topic}</span>
                          <span className="font-mono text-[var(--mz-muted)]">{formatClock(ev.created_at)}</span>
                        </div>
                        <div className="text-[12px] text-[var(--mz-ink)]">{ev.summary}</div>
                      </div>
                    ))}
                </div>
              </div>

              <details className="rounded-[var(--mz-radius-lg)] border border-[var(--mz-border)] bg-[var(--mz-inset)] p-3">
                <summary className="cursor-pointer text-[12px] font-medium text-[var(--mz-secondary)]">
                  Context Payload JSON
                </summary>
                <pre className="mt-2 overflow-x-auto font-mono text-[11px] text-[var(--mz-secondary)]">
                  {JSON.stringify(activeContext.data || {}, null, 2)}
                </pre>
              </details>
            </div>
          ) : (
            <EmptyState title="Chọn một luồng hoạt động bên trái để xem chi tiết." />
          )
        ) : activeEvent ? (
          <div className="space-y-4">
            <div className="border-b border-[var(--mz-border)] pb-3 space-y-1">
              <div className="flex items-center gap-2 text-[12px]">
                <Badge tone="blue">{activeEvent.topic}</Badge>
                <Badge tone="neutral">{activeEvent.source}</Badge>
                <span className="font-mono text-[11px] text-[var(--mz-muted)] ml-auto">
                  {formatClock(activeEvent.created_at)}
                </span>
              </div>
              <h2 className="text-[15px] font-semibold text-[var(--mz-ink)]">{activeEvent.summary}</h2>
              <div className="font-mono text-[11px] text-[var(--mz-muted)]">
                Correlation: {activeEvent.correlation_id}
                {activeEvent.matched_rule_id ? ` · Rule: ${activeEvent.matched_rule_id}` : ""}
              </div>
            </div>
            <pre className="overflow-x-auto rounded-[var(--mz-radius-lg)] border border-[var(--mz-border)] bg-[var(--mz-inset)] p-4 font-mono text-[11px] text-[var(--mz-secondary)]">
              {JSON.stringify(activeEvent.payload || {}, null, 2)}
            </pre>
          </div>
        ) : (
          <EmptyState title="Chọn một sự kiện để xem payload." />
        )}
      </div>
    </div>
  );
}
