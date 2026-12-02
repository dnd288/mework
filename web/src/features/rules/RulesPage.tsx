import { useMemo } from "react";
import { ArrowRight, FileCode2 } from "lucide-react";
import { useDashboardStore } from "../../stores/useDashboardStore";
import { Badge } from "../../components/ui/Badge";
import { EmptyState } from "../../components/ui/EmptyState";

export function RulesPage() {
  const state = useDashboardStore((s) => s.state);
  const selectedRuleGroup = useDashboardStore((s) => s.selectedRuleGroup);
  const setSelectedRuleGroup = useDashboardStore((s) => s.setSelectedRuleGroup);
  const toggleRule = useDashboardStore((s) => s.toggleRule);

  const rules = state.event_rules || [];

  const groups = useMemo(() => {
    const map = new Map<string, typeof rules>();
    for (const r of rules) {
      const g = r.group || "Khác";
      if (!map.has(g)) map.set(g, []);
      map.get(g)!.push(r);
    }
    return Array.from(map.entries());
  }, [rules]);

  const activeGroup =
    selectedRuleGroup && groups.some(([g]) => g === selectedRuleGroup)
      ? selectedRuleGroup
      : groups[0]?.[0] || "";

  const visibleRules = groups.find(([g]) => g === activeGroup)?.[1] || [];

  if (rules.length === 0) {
    return <EmptyState icon={<FileCode2 className="h-7 w-7 opacity-50" />} title="Chưa có EventBus rule nào." />;
  }

  return (
    <div className="h-full overflow-y-auto p-4 md:p-6 space-y-5">
      {/* Group Selector */}
      <div className="flex flex-wrap gap-2">
        {groups.map(([groupName, groupRules]) => {
          const enabledCount = groupRules.filter((r) => r.enabled).length;
          const active = groupName === activeGroup;
          return (
            <button
              key={groupName}
              type="button"
              onClick={() => setSelectedRuleGroup(groupName)}
              className={`inline-flex items-center gap-2 rounded-[var(--mz-radius)] border px-3 py-1.5 text-[12px] font-medium transition-colors cursor-pointer ${
                active
                  ? "border-[var(--mz-border-strong)] bg-[var(--mz-raised)] text-[var(--mz-ink)]"
                  : "border-[var(--mz-border)] bg-[var(--mz-card)] text-[var(--mz-secondary)] hover:bg-[var(--mz-hover)]"
              }`}
            >
              <span>{groupName}</span>
              <span className="font-mono text-[11px] text-[var(--mz-muted)]">
                {enabledCount}/{groupRules.length}
              </span>
            </button>
          );
        })}
      </div>

      {/* Rules List */}
      <div className="space-y-3">
        {visibleRules.map((rule) => (
          <div
            key={rule.id}
            className="rounded-[var(--mz-radius-lg)] border border-[var(--mz-border)] bg-[var(--mz-card)] p-4 space-y-3"
          >
            <div className="flex items-start justify-between gap-4">
              <div className="space-y-1 min-w-0">
                <div className="flex items-center gap-2 flex-wrap">
                  <span className="text-[14px] font-semibold text-[var(--mz-ink)]">{rule.name}</span>
                  <Badge tone={rule.enabled ? "emerald" : "neutral"}>{rule.enabled ? "Đang bật" : "Đang tắt"}</Badge>
                  {rule.hits_count > 0 && <Badge tone="blue">{rule.hits_count} hits</Badge>}
                </div>
                <div className="font-mono text-[11px] text-[var(--mz-muted)]">
                  ID: {rule.id}
                  {rule.last_triggered ? ` · Lần cuối: ${rule.last_triggered}` : ""}
                </div>
              </div>

              <label className="inline-flex items-center gap-2 cursor-pointer shrink-0">
                <input
                  type="checkbox"
                  checked={rule.enabled}
                  onChange={() => void toggleRule(rule)}
                  className="h-4 w-4 accent-[var(--mz-accent)] cursor-pointer"
                />
                <span className="text-[12px] text-[var(--mz-secondary)]">{rule.enabled ? "Bật" : "Tắt"}</span>
              </label>
            </div>

            <div className="flex flex-wrap items-center gap-2 text-[12px]">
              <span className="rounded border border-[var(--mz-border)] bg-[var(--mz-inset)] px-2 py-0.5 font-mono text-[var(--mz-amber-text)]">
                {rule.source_connector}.{rule.on_event}
              </span>
              <ArrowRight className="h-3.5 w-3.5 text-[var(--mz-muted)]" />
              <span className="rounded border border-[var(--mz-border)] bg-[var(--mz-inset)] px-2 py-0.5 font-mono text-[var(--mz-blue-text)]">
                {rule.target_connector} → {rule.do_action}
              </span>
            </div>

            {rule.filter_expr && (
              <div className="rounded-[var(--mz-radius)] border border-[var(--mz-border)] bg-[var(--mz-inset)] px-3 py-2 font-mono text-[11px] text-[var(--mz-secondary)] break-all">
                Filter: {rule.filter_expr}
              </div>
            )}
          </div>
        ))}
      </div>
    </div>
  );
}
