import { useEffect, type ReactNode } from "react";
import {
  Activity,
  Clock,
  FileCode2,
  Globe,
  Inbox,
  Layers,
  LayoutGrid,
  Link2,
  Menu,
  Search,
} from "lucide-react";
import type { PageId } from "../../api/types";
import { buildUnifiedContexts, computeSystemHealth } from "../../lib/format";
import { useDashboardStore } from "../../stores/useDashboardStore";
import { Button } from "../ui/Button";
import { ConnectorIcon } from "../ui/ConnectorIcon";
import { ToastContainer } from "../ui/ToastContainer";
import { ApprovalConfirmModal } from "../modals/ApprovalConfirmModal";
import { CommandPalette } from "../modals/CommandPalette";
import { WebhookModal } from "../modals/WebhookModal";

const PAGE_TITLES: Record<PageId, string> = {
  overview: "Tổng quan",
  inbox: "Hộp thư duyệt",
  stream: "Hoạt động",
  jobs: "Tiến trình & Trace",
  rules: "Luật tự động",
  connectors: "Kết nối & Plugins",
};

const HEALTH_DOT_CLS: Record<"ok" | "warn" | "err", string> = {
  ok: "bg-[var(--mz-emerald)] shadow-[0_0_8px_rgba(34,197,94,0.6)]",
  warn: "bg-[var(--mz-amber)] shadow-[0_0_8px_rgba(234,179,8,0.5)]",
  err: "bg-[var(--mz-rose)] shadow-[0_0_8px_rgba(239,68,68,0.6)]",
};

interface AppShellProps {
  children: ReactNode;
}

export function AppShell({ children }: AppShellProps) {
  const state = useDashboardStore((s) => s.state);
  const catalog = useDashboardStore((s) => s.catalog);
  const sseState = useDashboardStore((s) => s.sseState);
  const currentPage = useDashboardStore((s) => s.currentPage);
  const drawerOpen = useDashboardStore((s) => s.drawerOpen);
  const selectedConnectorId = useDashboardStore((s) => s.selectedConnectorId);

  const setPage = useDashboardStore((s) => s.setPage);
  const setDrawerOpen = useDashboardStore((s) => s.setDrawerOpen);
  const setCommandPaletteOpen = useDashboardStore((s) => s.setCommandPaletteOpen);
  const setWebhookModalOpen = useDashboardStore((s) => s.setWebhookModalOpen);
  const invokeCommand = useDashboardStore((s) => s.invokeCommand);
  const addToast = useDashboardStore((s) => s.addToast);

  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") {
        e.preventDefault();
        setCommandPaletteOpen(true);
      } else if (e.key === "Escape") {
        setDrawerOpen(false);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [setCommandPaletteOpen, setDrawerOpen]);

  const health = computeSystemHealth(state, sseState);
  const pendingCount = (state.approvals || []).filter((r) => r.status === "PENDING_APPROVAL").length;
  const streamCount = buildUnifiedContexts(state).length;
  const jobsCount = (state.active_jobs || []).length;
  const rulesEnabledCount = (state.event_rules || []).filter((r) => r.enabled).length;

  const quickCommands = catalog.flatMap((c) =>
    (c.commands || [])
      .filter((cmd) => cmd.quick_action)
      .slice(0, 1)
      .map((cmd) => ({ plugin: c, command: cmd }))
  );

  const topbarAction = (() => {
    if (currentPage === "connectors") {
      const selectedPlugin = catalog.find((c) => c.id === selectedConnectorId);
      const firstCmd = selectedPlugin?.commands?.[0];
      if (selectedPlugin && firstCmd) {
        return {
          label: firstCmd.label,
          onClick: () => void invokeCommand(selectedPlugin.id, firstCmd),
        };
      }
    }
    return { label: "Test Webhook", onClick: () => setWebhookModalOpen(true) };
  })();

  const navItems: Array<{
    id: PageId;
    label: string;
    icon: ReactNode;
    badge?: number;
    group: "main" | "system";
  }> = [
    { id: "overview", label: "Tổng quan", icon: <LayoutGrid className="h-4 w-4" />, group: "main" },
    { id: "inbox", label: "Hộp thư duyệt", icon: <Inbox className="h-4 w-4" />, badge: pendingCount, group: "main" },
    { id: "stream", label: "Hoạt động", icon: <Activity className="h-4 w-4" />, badge: streamCount, group: "main" },
    { id: "jobs", label: "Tiến trình & Trace", icon: <Clock className="h-4 w-4" />, badge: jobsCount, group: "main" },
    { id: "rules", label: "Luật tự động", icon: <FileCode2 className="h-4 w-4" />, badge: rulesEnabledCount, group: "system" },
    { id: "connectors", label: "Kết nối & Plugins", icon: <Link2 className="h-4 w-4" />, badge: catalog.length, group: "system" },
  ];

  const handleHealthClick = () => {
    addToast(health.text, health.state === "ok" ? "emerald" : health.state === "warn" ? "amber" : "rose");
  };

  return (
    <div className="flex h-screen flex-col md:flex-row bg-[var(--mz-bg-app)] text-[var(--mz-ink)] overflow-hidden">
      {/* Mobile Topbar */}
      <div className="flex md:hidden items-center gap-3 border-b border-[var(--mz-border)] bg-[var(--mz-sidebar)] px-3.5 h-12 shrink-0">
        <button
          type="button"
          onClick={() => setDrawerOpen(true)}
          aria-label="Mở menu"
          className="rounded p-1.5 text-[var(--mz-secondary)] hover:bg-[var(--mz-hover)] hover:text-[var(--mz-ink)]"
        >
          <Menu className="h-5 w-5" />
        </button>
        <span className="font-semibold text-[14px] flex-1 truncate">{PAGE_TITLES[currentPage]}</span>
        <button
          type="button"
          onClick={handleHealthClick}
          title={health.text}
          aria-label={health.text}
          className={`h-2.5 w-2.5 rounded-full ${HEALTH_DOT_CLS[health.state]}`}
        />
        <button
          type="button"
          onClick={() => setCommandPaletteOpen(true)}
          aria-label="Tìm kiếm"
          className="rounded p-1.5 text-[var(--mz-secondary)] hover:bg-[var(--mz-hover)] hover:text-[var(--mz-ink)]"
        >
          <Search className="h-4 w-4" />
        </button>
      </div>

      {/* Mobile Scrim */}
      {drawerOpen && (
        <div
          className="fixed inset-0 z-40 bg-[var(--mz-scrim)] md:hidden"
          onClick={() => setDrawerOpen(false)}
        />
      )}

      {/* Sidebar */}
      <aside
        className={`fixed inset-y-0 left-0 z-50 flex w-[236px] shrink-0 flex-col border-r border-[var(--mz-border)] bg-[var(--mz-sidebar)] transition-transform duration-200 md:static md:translate-x-0 ${
          drawerOpen ? "translate-x-0" : "-translate-x-full"
        }`}
        aria-label="Điều hướng chính"
      >
        <div className="flex h-[54px] items-center gap-2.5 border-b border-[var(--mz-border)] px-4">
          <Layers className="h-5 w-5 text-[var(--mz-accent)] shrink-0" />
          <span className="text-[14px] font-semibold tracking-tight text-[var(--mz-ink)] flex-1 truncate">
            Mework
          </span>
          <button
            type="button"
            onClick={handleHealthClick}
            title={health.text}
            aria-label={health.text}
            className={`h-2.5 w-2.5 rounded-full cursor-pointer transition-transform hover:scale-125 ${HEALTH_DOT_CLS[health.state]}`}
          />
        </div>

        <nav className="flex-1 overflow-y-auto px-2.5 py-3 space-y-1">
          {navItems
            .filter((n) => n.group === "main")
            .map((item) => {
              const active = currentPage === item.id;
              return (
                <button
                  key={item.id}
                  type="button"
                  onClick={() => setPage(item.id)}
                  className={`flex w-full items-center gap-2.5 rounded-[var(--mz-radius)] px-3 py-2 text-[13px] font-medium transition-colors cursor-pointer ${
                    active
                      ? "bg-[var(--mz-raised)] text-[var(--mz-ink)] border border-[var(--mz-border-strong)]"
                      : "text-[var(--mz-secondary)] hover:bg-[var(--mz-hover)] hover:text-[var(--mz-ink)] border border-transparent"
                  }`}
                >
                  <span className={active ? "text-[var(--mz-accent)]" : "text-[var(--mz-muted)]"}>{item.icon}</span>
                  <span className="flex-1 text-left truncate">{item.label}</span>
                  {item.badge !== undefined && (
                    <span
                      className={`rounded-full px-1.5 py-0.5 text-[10px] font-semibold tabular-nums ${
                        item.id === "inbox" && item.badge > 0
                          ? "bg-[var(--mz-amber-bg)] text-[var(--mz-amber-text)]"
                          : "bg-[var(--mz-inset)] text-[var(--mz-muted)]"
                      }`}
                    >
                      {item.badge}
                    </span>
                  )}
                </button>
              );
            })}

          <div className="px-3 pt-4 pb-1 text-[10px] font-semibold uppercase tracking-wider text-[var(--mz-muted)]">
            Hệ thống
          </div>

          {navItems
            .filter((n) => n.group === "system")
            .map((item) => {
              const active = currentPage === item.id;
              return (
                <button
                  key={item.id}
                  type="button"
                  onClick={() => setPage(item.id)}
                  className={`flex w-full items-center gap-2.5 rounded-[var(--mz-radius)] px-3 py-2 text-[13px] font-medium transition-colors cursor-pointer ${
                    active
                      ? "bg-[var(--mz-raised)] text-[var(--mz-ink)] border border-[var(--mz-border-strong)]"
                      : "text-[var(--mz-secondary)] hover:bg-[var(--mz-hover)] hover:text-[var(--mz-ink)] border border-transparent"
                  }`}
                >
                  <span className={active ? "text-[var(--mz-accent)]" : "text-[var(--mz-muted)]"}>{item.icon}</span>
                  <span className="flex-1 text-left truncate">{item.label}</span>
                  {item.badge !== undefined && (
                    <span className="rounded-full bg-[var(--mz-inset)] px-1.5 py-0.5 text-[10px] font-semibold tabular-nums text-[var(--mz-muted)]">
                      {item.badge}
                    </span>
                  )}
                </button>
              );
            })}
        </nav>

        <div className="border-t border-[var(--mz-border)] p-2.5 space-y-1">
          {quickCommands.map(({ plugin, command }) => (
            <button
              key={`${plugin.id}:${command.id}`}
              type="button"
              onClick={() => void invokeCommand(plugin.id, command)}
              className="flex w-full items-center gap-2 rounded-[var(--mz-radius)] px-3 py-1.5 text-[12px] text-[var(--mz-secondary)] hover:bg-[var(--mz-hover)] hover:text-[var(--mz-ink)] cursor-pointer"
            >
              <ConnectorIcon icon={plugin.icon} className="h-3.5 w-3.5 text-[var(--mz-blue-text)]" />
              <span className="truncate">{command.label}</span>
            </button>
          ))}
          <button
            type="button"
            onClick={() => setWebhookModalOpen(true)}
            className="flex w-full items-center gap-2 rounded-[var(--mz-radius)] px-3 py-1.5 text-[12px] text-[var(--mz-secondary)] hover:bg-[var(--mz-hover)] hover:text-[var(--mz-ink)] cursor-pointer"
          >
            <Globe className="h-3.5 w-3.5 text-[var(--mz-amber-text)]" />
            <span className="truncate">Test Webhook</span>
          </button>
        </div>
      </aside>

      {/* Main Column */}
      <div className="flex flex-1 flex-col min-w-0 min-h-0">
        {/* Desktop Topbar */}
        <header className="hidden md:flex h-[54px] shrink-0 items-center gap-3 border-b border-[var(--mz-border)] bg-[var(--mz-sidebar)]/60 px-5">
          <h1 className="text-[15px] font-semibold tracking-tight text-[var(--mz-ink)]">
            {PAGE_TITLES[currentPage]}
          </h1>
          <div className="flex-1" />
          <button
            type="button"
            onClick={() => setCommandPaletteOpen(true)}
            className="flex h-8 items-center gap-2 rounded-[var(--mz-radius)] border border-[var(--mz-border)] bg-[var(--mz-inset)] px-3 text-[12px] text-[var(--mz-muted)] hover:border-[var(--mz-border-strong)] hover:text-[var(--mz-secondary)] cursor-pointer"
          >
            <Search className="h-3.5 w-3.5" />
            <span>Tìm kiếm…</span>
            <kbd className="ml-2 rounded border border-[var(--mz-border)] bg-[var(--mz-card)] px-1.5 py-0.5 text-[10px] font-mono text-[var(--mz-secondary)]">
              ⌘K
            </kbd>
          </button>
          <Button variant="primary" size="md" onClick={topbarAction.onClick}>
            {topbarAction.label}
          </Button>
        </header>

        <main className="flex-1 min-h-0 overflow-hidden">{children}</main>
      </div>

      <ApprovalConfirmModal />
      <WebhookModal />
      <CommandPalette />
      <ToastContainer />
    </div>
  );
}
