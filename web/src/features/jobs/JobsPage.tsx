import { useEffect, useState } from "react";
import { ChevronLeft, Clock, Cpu, X } from "lucide-react";
import type { BlazoLog, BlazoRun, BlazoSpan, Tone } from "../../api/types";
import { formatClock, formatCost, formatMs, formatTokens } from "../../lib/format";
import { useDashboardStore } from "../../stores/useDashboardStore";
import { Badge } from "../../components/ui/Badge";
import { EmptyState } from "../../components/ui/EmptyState";

const STATUS_TONE: Record<string, Tone> = {
  running: "blue",
  success: "emerald",
  error: "rose",
};

function tryParseJson(value: unknown): Record<string, unknown> | null {
  if (value == null) return null;
  if (typeof value === "object") return value as Record<string, unknown>;
  if (typeof value !== "string") return null;
  const trimmed = value.trim();
  if (!trimmed.startsWith("{") && !trimmed.startsWith("[")) return null;
  try {
    return JSON.parse(trimmed) as Record<string, unknown>;
  } catch {
    return null;
  }
}

function firstStr(obj: Record<string, unknown> | null, keys: string[]): string {
  if (!obj) return "";
  for (const k of keys) {
    const val = obj[k];
    if (typeof val === "string" && val.trim()) return val.trim();
  }
  return "";
}

function computeLineRange(obj: Record<string, unknown> | null): string {
  if (!obj) return "";
  const s = obj.StartLine ?? obj.offset;
  const e = obj.EndLine;
  if (typeof s === "number" && typeof e === "number" && e >= s) return `${s}-${e}`;
  if (typeof s === "number" && typeof obj.limit === "number" && obj.limit > 0) return `${s}-${s + obj.limit - 1}`;
  if (typeof s === "number") return String(s);
  return "";
}

function extractSpanDetail(span: BlazoSpan) {
  const meta = span.metadata || {};
  const parsedInput = tryParseJson(meta["tool.input"]);
  const toolName = String(meta["tool.name"] || span.name || "").replace(/^tool\./, "");
  const command = firstStr(meta, ["tool.command"]) || firstStr(parsedInput, ["CommandLine", "command", "cmd"]);
  const path =
    firstStr(meta, ["tool.path"]) ||
    firstStr(parsedInput, ["Path", "TargetFile", "file_path", "path", "AbsolutePath", "SearchPath", "DirectoryPath"]);
  const lineRange = firstStr(meta, ["tool.line_range"]) || computeLineRange(parsedInput);
  const mcpServer = firstStr(meta, ["tool.mcp_server"]) || firstStr(parsedInput, ["ServerName", "server_name", "server"]);
  const mcpTool = firstStr(meta, ["tool.mcp_tool"]) || firstStr(parsedInput, ["ToolName", "tool_name", "tool"]);
  const mcpTarget = mcpServer || mcpTool ? [mcpServer, mcpTool].filter(Boolean).join(" / ") : "";

  let summary = firstStr(meta, ["tool.summary"]);
  if (!summary) {
    if (command) summary = `$ ${command.replace(/\s+/g, " ").trim()}`;
    else if (path) summary = lineRange ? `${path}:${lineRange}` : path;
    else if (mcpTarget) {
      const argsStr = parsedInput?.Arguments ? JSON.stringify(parsedInput.Arguments) : "";
      summary = argsStr ? `${mcpTarget}(${argsStr})` : mcpTarget;
    } else if (parsedInput) {
      const q = firstStr(parsedInput, ["Query", "pattern", "query", "Pattern", "plan", "Role"]);
      if (q) summary = q.split("\n")[0].trim();
    }
  }
  if (!summary && span.type === "llm") {
    const resp = firstStr(meta, ["llm.response"]);
    const calls = firstStr(meta, ["llm.tool_calls"]);
    if (resp) summary = resp.replace(/\s+/g, " ").trim();
    else if (calls) summary = calls;
    else if (meta["gen_ai.usage.total_tokens"] != null) {
      summary = `${formatTokens(Number(meta["gen_ai.usage.total_tokens"]))} tokens`;
    }
  }
  if (!summary && span.type === "session") summary = firstStr(meta, ["pr_url"]);

  return {
    toolName,
    summary,
    command,
    path,
    lineRange,
    mcpTarget,
    inputPretty: parsedInput
      ? JSON.stringify(parsedInput, null, 2)
      : typeof meta["tool.input"] === "string"
        ? meta["tool.input"]
        : "",
    output:
      typeof meta["tool.output"] === "string"
        ? meta["tool.output"]
        : meta["tool.output"] != null
          ? JSON.stringify(meta["tool.output"], null, 2)
          : "",
    error: firstStr(meta, ["tool.error"]),
    response: firstStr(meta, ["llm.response"]),
    thinking: firstStr(meta, ["llm.thinking"]),
    toolCalls: firstStr(meta, ["llm.tool_calls"]),
    tokens: {
      input: meta["gen_ai.usage.input_tokens"],
      output: meta["gen_ai.usage.output_tokens"],
      thinking: meta["gen_ai.usage.thinking_tokens"],
      cacheRead: meta["gen_ai.usage.cache_read_tokens"],
      total: meta["gen_ai.usage.total_tokens"] ?? meta["blazo.tokens"],
    },
  };
}

function classifyLog(log: BlazoLog) {
  const meta = log.metadata || {};
  const level = (log.level || "info").toLowerCase();
  const text = String(log.message || "");
  let detail = firstStr(meta, ["tool.summary", "tool.command", "tool.path"]);
  if (!detail && meta["tool.input"]) {
    const parsed = tryParseJson(meta["tool.input"]);
    const cmd = firstStr(parsed, ["CommandLine", "command", "cmd"]);
    const path = firstStr(parsed, ["Path", "TargetFile", "file_path", "path", "AbsolutePath", "SearchPath"]);
    const lr = computeLineRange(parsed);
    const srv = firstStr(parsed, ["ServerName", "server_name"]);
    const tn = firstStr(parsed, ["ToolName", "tool_name"]);
    if (cmd) detail = `$ ${cmd.replace(/\s+/g, " ").trim()}`;
    else if (path) detail = lr ? `${path}:${lr}` : path;
    else if (srv || tn) detail = [srv, tn].filter(Boolean).join(" / ");
    else detail = String(meta["tool.input"]);
  }
  if (detail && text.includes(detail)) detail = "";

  let category: "chat" | "tool" | "warn" | "other" = "other";
  if (level === "warn" || level === "error" || level === "fatal") category = "warn";
  else if (meta["block.type"] === "text" || meta["block.type"] === "thinking") category = "chat";
  else if (meta["tool.name"] || text.startsWith("Tool call:") || text.startsWith("Tool started:")) category = "tool";

  return { time: formatClock(log.timestamp), level, text, detail, category };
}

export function JobsPage() {
  const state = useDashboardStore((s) => s.state);
  const selectedRunId = useDashboardStore((s) => s.selectedRunId);
  const setSelectedRunId = useDashboardStore((s) => s.setSelectedRunId);
  const runDetails = useDashboardStore((s) => s.runDetails);
  const loadRunDetail = useDashboardStore((s) => s.loadRunDetail);

  const [selectedSpanByRun, setSelectedSpanByRun] = useState<Record<string, string | null>>({});
  const [logFilterByRun, setLogFilterByRun] = useState<Record<string, "all" | "chat" | "tool" | "warn">>({});
  const [mobileShowDetail, setMobileShowDetail] = useState(false);
  const [now, setNow] = useState(() => Date.now());

  const activeJobs = state.active_jobs || [];
  const runs = state.blazo_runs || [];
  const blazoOnline = Boolean(state.blazo_online);

  const activeRunId = selectedRunId || activeJobs[0]?.id || runs[0]?.id || null;
  const listedRun: BlazoRun | undefined = runs.find((r) => r.id === activeRunId);
  const detailEntry = activeRunId ? runDetails[activeRunId] : undefined;

  const hasRunning =
    activeJobs.length > 0 ||
    listedRun?.status === "running" ||
    detailEntry?.data?.run?.status === "running";

  useEffect(() => {
    if (!hasRunning) return;
    const t = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(t);
  }, [hasRunning]);

  useEffect(() => {
    if (!activeRunId || !blazoOnline) return;
    const entry = runDetails[activeRunId];
    const stillRunning =
      activeJobs.some((j) => j.id === activeRunId) ||
      listedRun?.status === "running" ||
      entry?.data?.run?.status === "running";
    const stale =
      !entry ||
      (!entry.loading && stillRunning && Date.now() - (entry.fetchedAt || 0) > 2000) ||
      (listedRun && entry?.data?.run && listedRun.status !== entry.data.run.status);
    if (stale) void loadRunDetail(activeRunId);
  }, [activeRunId, blazoOnline, activeJobs, listedRun, runDetails, loadRunDetail, now]);

  const effectiveStatus = (run: BlazoRun) =>
    activeJobs.some((j) => j.id === run.id) ? "running" : run.status;

  const renderDetail = () => {
    if (!activeRunId) {
      return <EmptyState icon={<Clock className="h-7 w-7 opacity-50" />} title="Chưa có tiến trình hay trace nào." />;
    }
    if (!blazoOnline) {
      return (
        <EmptyState
          title={`Blazo Collector đang offline — không tải được chi tiết trace cho ${activeRunId}.`}
          description={state.config?.blazo_endpoint || ""}
        />
      );
    }
    if (!detailEntry?.data) {
      return (
        <EmptyState
          title={
            detailEntry?.error
              ? detailEntry.error.includes("404")
                ? "Chưa có trace trên Blazo cho tiến trình này."
                : detailEntry.error
              : "Đang tải dữ liệu trace…"
          }
        />
      );
    }

    const { run, spans = [], logs = [], errors = [] } = detailEntry.data;
    const effStatus = effectiveStatus(run);
    const start = run.startedAt;
    const end = Math.max(run.endedAt || now, ...spans.map((s) => s.endedAt || now));
    const total = Math.max(end - start, 1);

    const byId = Object.fromEntries(spans.map((s) => [s.id, s]));
    const depthOf = (s: BlazoSpan) => {
      let d = 0;
      let p = s.parentId;
      while (p && byId[p] && d < 8) {
        d++;
        p = byId[p].parentId;
      }
      return d;
    };

    const sortedSpans = [...spans].sort((a, b) => a.startedAt - b.startedAt);
    const selectedSpanId = selectedSpanByRun[activeRunId] && byId[selectedSpanByRun[activeRunId]!]
      ? selectedSpanByRun[activeRunId]!
      : null;
    const selectedSpan = selectedSpanId ? byId[selectedSpanId] : null;
    const det = selectedSpan ? extractSpanDetail(selectedSpan) : null;

    const activeFilter = logFilterByRun[activeRunId] || "all";
    const parsedLogs = logs.map(classifyLog);
    const filteredLogs = parsedLogs.filter((item) => activeFilter === "all" || item.category === activeFilter).slice(-250);

    const barColor = (s: BlazoSpan) =>
      s.status === "error"
        ? "var(--mz-rose)"
        : s.type === "llm"
          ? "var(--mz-violet)"
          : s.type === "tool"
            ? "var(--mz-blue)"
            : "var(--mz-emerald)";

    return (
      <div className="flex h-full flex-col overflow-hidden">
        {/* Metrics Strip */}
        <div className="grid grid-cols-2 sm:grid-cols-5 border-b border-[var(--mz-border)] bg-[var(--mz-card)]/60 divide-y sm:divide-y-0 sm:divide-x divide-[var(--mz-border)] shrink-0">
          <div className="px-4 py-3">
            <div className="flex items-center gap-1.5 text-[13px] font-semibold text-[var(--mz-ink)] truncate">
              <Cpu className="h-3.5 w-3.5 text-[var(--mz-violet-text)] shrink-0" />
              <span className="truncate">{run.agent}</span>
            </div>
            <div className="text-[10px] uppercase tracking-wider text-[var(--mz-muted)] mt-0.5">Agent</div>
          </div>
          <div className="px-4 py-3">
            <div className="text-[14px] font-mono font-semibold text-[var(--mz-ink)]">
              {formatMs(effStatus === "running" && run.endedAt == null ? now - run.startedAt : run.duration)}
            </div>
            <div className="text-[10px] uppercase tracking-wider text-[var(--mz-muted)] mt-0.5">Duration</div>
          </div>
          <div className="px-4 py-3">
            <div className="text-[14px] font-mono font-semibold text-[var(--mz-ink)]">{formatTokens(run.tokens)}</div>
            <div className="text-[10px] uppercase tracking-wider text-[var(--mz-muted)] mt-0.5">Tokens</div>
          </div>
          <div className="px-4 py-3">
            <div className="text-[14px] font-mono font-semibold text-[var(--mz-ink)]">{formatCost(run.cost)}</div>
            <div className="text-[10px] uppercase tracking-wider text-[var(--mz-muted)] mt-0.5">Cost</div>
          </div>
          <div className="px-4 py-3">
            <div className="text-[14px] font-mono font-semibold text-[var(--mz-ink)]">
              {spans.length}{" "}
              <span className={`text-[12px] ${errors.length ? "text-[var(--mz-rose-text)]" : "text-[var(--mz-muted)]"}`}>
                / {errors.length}
              </span>
            </div>
            <div className="text-[10px] uppercase tracking-wider text-[var(--mz-muted)] mt-0.5">Spans / Errors</div>
          </div>
        </div>

        <div className="flex-1 overflow-y-auto p-4 md:p-5 space-y-5">
          {/* Span Waterfall */}
          <div className="space-y-2">
            <div className="flex items-center justify-between">
              <span className="text-[12px] font-semibold text-[var(--mz-secondary)]">
                Span Waterfall <span className="font-normal text-[var(--mz-muted)]">(bấm step để xem chi tiết)</span>
              </span>
              <Badge tone={STATUS_TONE[effStatus] || "blue"}>{effStatus}</Badge>
            </div>

            <div className="rounded-[var(--mz-radius-lg)] border border-[var(--mz-border)] bg-[var(--mz-card)] divide-y divide-[var(--mz-border)] overflow-hidden">
              {sortedSpans.length === 0 ? (
                <div className="p-4 text-center text-[12px] text-[var(--mz-muted)]">Chưa có span nào.</div>
              ) : (
                sortedSpans.map((s) => {
                  const left = ((s.startedAt - start) / total) * 100;
                  const width = (((s.endedAt || now) - s.startedAt) / total) * 100;
                  const sDet = extractSpanDetail(s);
                  const isSel = s.id === selectedSpanId;
                  return (
                    <button
                      key={s.id}
                      type="button"
                      onClick={() =>
                        setSelectedSpanByRun((prev) => ({
                          ...prev,
                          [activeRunId]: isSel ? null : s.id,
                        }))
                      }
                      title={`${s.name}${sDet.summary ? ` — ${sDet.summary}` : ""}`}
                      className={`grid w-full grid-cols-12 items-center gap-2 px-3 py-2 text-left text-[11px] transition-colors cursor-pointer ${
                        isSel ? "bg-[var(--mz-raised)]" : "hover:bg-[var(--mz-hover)]"
                      }`}
                    >
                      <span
                        className="col-span-4 truncate font-mono text-[var(--mz-ink)]"
                        style={{ paddingLeft: `${depthOf(s) * 10}px` }}
                      >
                        {s.name}
                      </span>
                      <span className="col-span-6 relative h-5 rounded bg-[var(--mz-inset)] overflow-hidden flex items-center">
                        <span
                          className="absolute h-3.5 rounded px-1.5 text-[10px] text-white/95 truncate leading-3.5"
                          style={{
                            background: barColor(s),
                            left: `${Math.max(0, Math.min(99, left)).toFixed(2)}%`,
                            width: `${Math.max(width, 0.8).toFixed(2)}%`,
                          }}
                        >
                          {sDet.summary || s.type}
                        </span>
                      </span>
                      <span className="col-span-2 text-right font-mono text-[var(--mz-muted)]">
                        {formatMs(s.duration ?? now - s.startedAt)}
                      </span>
                    </button>
                  );
                })
              )}
            </div>
          </div>

          {/* Span Inspector */}
          {selectedSpan && det && (
            <div className="rounded-[var(--mz-radius-lg)] border border-[var(--mz-border-strong)] bg-[var(--mz-card)] p-4 space-y-3">
              <div className="flex items-center justify-between gap-2">
                <div className="flex items-center gap-2 flex-wrap">
                  <strong className="text-[13px] text-[var(--mz-ink)]">{selectedSpan.name}</strong>
                  <Badge tone="neutral">{selectedSpan.type}</Badge>
                  <Badge tone={STATUS_TONE[selectedSpan.status] || "blue"}>{selectedSpan.status}</Badge>
                </div>
                <button
                  type="button"
                  onClick={() => setSelectedSpanByRun((prev) => ({ ...prev, [activeRunId]: null }))}
                  className="rounded p-1 text-[var(--mz-muted)] hover:bg-[var(--mz-hover)] hover:text-[var(--mz-ink)] cursor-pointer"
                >
                  <X className="h-4 w-4" />
                </button>
              </div>

              {det.command && (
                <div className="text-[12px]">
                  <span className="text-[var(--mz-muted)]">Command: </span>
                  <code className="font-mono text-[var(--mz-ink)]">$ {det.command}</code>
                </div>
              )}
              {det.path && (
                <div className="text-[12px]">
                  <span className="text-[var(--mz-muted)]">Path: </span>
                  <code className="font-mono text-[var(--mz-ink)]">
                    {det.lineRange ? `${det.path}:${det.lineRange}` : det.path}
                  </code>
                </div>
              )}
              {det.mcpTarget && (
                <div className="text-[12px]">
                  <span className="text-[var(--mz-muted)]">MCP Call: </span>
                  <code className="font-mono text-[var(--mz-blue-text)]">{det.mcpTarget}</code>
                </div>
              )}
              {det.error && (
                <pre className="rounded border border-[rgba(239,68,68,0.35)] bg-[var(--mz-rose-bg)] p-2.5 font-mono text-[11px] text-[var(--mz-rose-text)] whitespace-pre-wrap break-words">
                  {det.error}
                </pre>
              )}
              {det.response && (
                <div className="space-y-1">
                  <div className="text-[11px] font-semibold uppercase tracking-wider text-[var(--mz-muted)]">Chat</div>
                  <pre className="max-h-60 overflow-y-auto rounded border border-[var(--mz-border)] bg-[var(--mz-inset)] p-2.5 text-[12px] text-[var(--mz-ink)] whitespace-pre-wrap break-words font-sans">
                    {det.response}
                  </pre>
                </div>
              )}
              {det.inputPretty && (
                <div className="space-y-1">
                  <div className="text-[11px] font-semibold uppercase tracking-wider text-[var(--mz-muted)]">Input</div>
                  <pre className="max-h-56 overflow-auto rounded border border-[var(--mz-border)] bg-[var(--mz-inset)] p-2.5 font-mono text-[11px] text-[var(--mz-secondary)]">
                    {det.inputPretty}
                  </pre>
                </div>
              )}
              {det.output && (
                <div className="space-y-1">
                  <div className="text-[11px] font-semibold uppercase tracking-wider text-[var(--mz-muted)]">Output</div>
                  <pre className="max-h-56 overflow-auto rounded border border-[var(--mz-border)] bg-[var(--mz-inset)] p-2.5 font-mono text-[11px] text-[var(--mz-secondary)]">
                    {det.output}
                  </pre>
                </div>
              )}
              <details>
                <summary className="cursor-pointer text-[11px] text-[var(--mz-muted)]">Raw Metadata JSON</summary>
                <pre className="mt-2 max-h-64 overflow-auto rounded border border-[var(--mz-border)] bg-[var(--mz-inset)] p-2.5 font-mono text-[11px] text-[var(--mz-secondary)]">
                  {JSON.stringify(selectedSpan.metadata || {}, null, 2)}
                </pre>
              </details>
            </div>
          )}

          {/* Errors */}
          {errors.map((e, i) => (
            <div
              key={i}
              className="rounded-[var(--mz-radius)] border border-[rgba(239,68,68,0.35)] bg-[var(--mz-rose-bg)] p-3"
            >
              <div className="text-[12px] font-semibold text-[var(--mz-rose-text)]">
                {e.type}: {e.message}
              </div>
              {e.stack && <pre className="mt-2 font-mono text-[11px] text-[var(--mz-rose-text)] overflow-x-auto">{e.stack}</pre>}
            </div>
          ))}

          {/* Logs */}
          <div className="space-y-2">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="text-[12px] font-semibold text-[var(--mz-secondary)]">Trace Logs</span>
              <div className="inline-flex rounded-[var(--mz-radius)] bg-[var(--mz-inset)] p-0.5 border border-[var(--mz-border)]">
                {(
                  [
                    ["all", `Tất cả (${parsedLogs.length})`],
                    ["chat", `Chat (${parsedLogs.filter((x) => x.category === "chat").length})`],
                    ["tool", `Tools (${parsedLogs.filter((x) => x.category === "tool").length})`],
                    ["warn", `Warn/Err (${parsedLogs.filter((x) => x.category === "warn").length})`],
                  ] as const
                ).map(([k, label]) => (
                  <button
                    key={k}
                    type="button"
                    onClick={() => setLogFilterByRun((prev) => ({ ...prev, [activeRunId]: k }))}
                    className={`rounded-[4px] px-2.5 py-1 text-[11px] font-medium cursor-pointer ${
                      activeFilter === k ? "bg-[var(--mz-raised)] text-[var(--mz-ink)]" : "text-[var(--mz-muted)]"
                    }`}
                  >
                    {label}
                  </button>
                ))}
              </div>
            </div>

            <div className="rounded-[var(--mz-radius-lg)] border border-[var(--mz-border)] bg-[var(--mz-inset)] divide-y divide-[var(--mz-border)] font-mono text-[11px]">
              {filteredLogs.length === 0 ? (
                <div className="p-4 text-center text-[var(--mz-muted)] font-sans">Không có log khớp bộ lọc.</div>
              ) : (
                filteredLogs.map((l, idx) => (
                  <div key={`${idx}-${l.time}`} className="flex items-start gap-2.5 px-3 py-1.5">
                    <span className="text-[var(--mz-muted)] shrink-0">{l.time}</span>
                    <span
                      className={`uppercase w-11 shrink-0 font-semibold ${
                        l.level === "error" || l.level === "fatal"
                          ? "text-[var(--mz-rose-text)]"
                          : l.level === "warn"
                            ? "text-[var(--mz-amber-text)]"
                            : "text-[var(--mz-blue-text)]"
                      }`}
                    >
                      {l.level}
                    </span>
                    <span className="text-[var(--mz-ink)] break-words">
                      {l.text}
                      {l.detail && <span className="text-[var(--mz-muted)]"> {l.detail}</span>}
                    </span>
                  </div>
                ))
              )}
            </div>
          </div>
        </div>
      </div>
    );
  };

  return (
    <div className="flex h-full overflow-hidden">
      {/* Runs Sidebar */}
      <div
        className={`w-full md:w-[320px] lg:w-[350px] shrink-0 border-r border-[var(--mz-border)] bg-[var(--mz-sidebar)]/40 flex flex-col overflow-y-auto ${
          mobileShowDetail ? "hidden md:flex" : "flex"
        }`}
      >
        <div className="px-3.5 py-2.5 border-b border-[var(--mz-border)] text-[10px] font-semibold uppercase tracking-wider text-[var(--mz-muted)]">
          Active Jobs ({activeJobs.length})
        </div>
        {activeJobs.length === 0 ? (
          <div className="px-4 py-3 text-[12px] text-[var(--mz-muted)] border-b border-[var(--mz-border)]">
            Không có tiến trình đang chạy.
          </div>
        ) : (
          <div className="divide-y divide-[var(--mz-border)] border-b border-[var(--mz-border)]">
            {activeJobs.map((j) => {
              const sel = activeRunId === j.id;
              return (
                <button
                  key={j.id}
                  type="button"
                  onClick={() => {
                    setSelectedRunId(j.id);
                    setMobileShowDetail(true);
                  }}
                  className={`flex w-full flex-col gap-1 px-3.5 py-2.5 text-left cursor-pointer ${
                    sel ? "bg-[var(--mz-raised)] border-l-2 border-l-[var(--mz-accent)]" : "hover:bg-[var(--mz-hover)]"
                  }`}
                >
                  <div className="flex items-center gap-2">
                    <Badge tone="blue">Running</Badge>
                    <span className="text-[12px] font-medium text-[var(--mz-ink)] truncate">{j.pipeline}</span>
                  </div>
                  <div className="flex items-center justify-between text-[11px] font-mono text-[var(--mz-muted)]">
                    <span className="truncate">{j.idempotency_key || j.id}</span>
                    <span>{formatMs(now - Date.parse(j.started_at))}</span>
                  </div>
                </button>
              );
            })}
          </div>
        )}

        <div className="flex items-center justify-between px-3.5 py-2.5 border-b border-[var(--mz-border)] text-[10px] font-semibold uppercase tracking-wider text-[var(--mz-muted)]">
          <span>Blazo Runs ({runs.length})</span>
          <span
            className={`h-2 w-2 rounded-full ${blazoOnline ? "bg-[var(--mz-emerald)]" : "bg-[var(--mz-rose)]"}`}
            title={blazoOnline ? "Blazo online" : "Blazo offline"}
          />
        </div>

        <div className="flex-1 overflow-y-auto divide-y divide-[var(--mz-border)]">
          {!blazoOnline ? (
            <div className="p-4 text-[12px] text-[var(--mz-muted)]">
              {state.config?.blazo_enabled
                ? `Blazo Collector offline (${state.config?.blazo_endpoint || ""}).`
                : "Blazo telemetry đang tắt."}
            </div>
          ) : runs.length === 0 ? (
            <div className="p-4 text-[12px] text-[var(--mz-muted)]">Chưa có run nào được ghi nhận.</div>
          ) : (
            runs.map((r) => {
              const eff = effectiveStatus(r);
              const sel = activeRunId === r.id;
              return (
                <button
                  key={r.id}
                  type="button"
                  onClick={() => {
                    setSelectedRunId(r.id);
                    setMobileShowDetail(true);
                  }}
                  className={`flex w-full flex-col gap-1 px-3.5 py-2.5 text-left cursor-pointer ${
                    sel ? "bg-[var(--mz-raised)] border-l-2 border-l-[var(--mz-accent)]" : "hover:bg-[var(--mz-hover)]"
                  }`}
                >
                  <div className="flex items-center gap-2">
                    <Badge tone={STATUS_TONE[eff] || "blue"}>{eff}</Badge>
                    <span className="text-[12px] font-medium text-[var(--mz-ink)] truncate">{r.agent}</span>
                  </div>
                  <div className="flex items-center gap-2 text-[11px] font-mono text-[var(--mz-muted)]">
                    <span>{formatClock(r.startedAt)}</span>
                    <span>·</span>
                    <span>{formatMs(eff === "running" && r.endedAt == null ? now - r.startedAt : r.duration)}</span>
                    <span className="ml-auto">{formatTokens(r.tokens)} tok</span>
                  </div>
                </button>
              );
            })
          )}
        </div>
      </div>

      {/* Trace Detail */}
      <div className={`flex-1 min-w-0 flex flex-col ${mobileShowDetail ? "flex" : "hidden md:flex"}`}>
        <div className="md:hidden border-b border-[var(--mz-border)] px-3 py-2">
          <button
            type="button"
            onClick={() => setMobileShowDetail(false)}
            className="inline-flex items-center gap-1 rounded px-2 py-1 text-[12px] text-[var(--mz-secondary)] hover:bg-[var(--mz-hover)]"
          >
            <ChevronLeft className="h-4 w-4" /> Danh sách Runs
          </button>
        </div>
        {renderDetail()}
      </div>
    </div>
  );
}
