import { useEffect, useMemo, useRef, useState } from "react";
import {
  Activity,
  Clock,
  FileCode2,
  Globe,
  Inbox,
  LayoutGrid,
  Link2,
  Search,
} from "lucide-react";
import { useDashboardStore } from "../../stores/useDashboardStore";
import { ConnectorIcon } from "../ui/ConnectorIcon";

interface PaletteItem {
  id: string;
  section: string;
  title: string;
  subtitle?: string;
  icon: React.ReactNode;
  run: () => void;
}

export function CommandPalette() {
  const open = useDashboardStore((s) => s.commandPaletteOpen);
  const setOpen = useDashboardStore((s) => s.setCommandPaletteOpen);
  const state = useDashboardStore((s) => s.state);
  const catalog = useDashboardStore((s) => s.catalog);

  const setPage = useDashboardStore((s) => s.setPage);
  const openApprovalInInbox = useDashboardStore((s) => s.openApprovalInInbox);
  const openConnectorDetail = useDashboardStore((s) => s.openConnectorDetail);
  const invokeCommand = useDashboardStore((s) => s.invokeCommand);
  const setWebhookModalOpen = useDashboardStore((s) => s.setWebhookModalOpen);

  const [query, setQuery] = useState("");
  const [selectedIdx, setSelectedIdx] = useState(0);
  const inputRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    if (open) {
      setQuery("");
      setSelectedIdx(0);
      setTimeout(() => inputRef.current?.focus(), 10);
    }
  }, [open]);

  const items = useMemo<PaletteItem[]>(() => {
    const list: PaletteItem[] = [];

    // Dynamic quick actions exposed by Core Connectors & Active Plugins
    for (const c of catalog) {
      for (const cmd of c.commands || []) {
        if (!cmd.quick_action) continue;
        list.push({
          id: `cmd:${c.id}:${cmd.id}`,
          section: "Thao tác nhanh",
          title: cmd.label,
          subtitle: `${c.name}${cmd.description ? ` · ${cmd.description}` : ""}`,
          icon: <ConnectorIcon icon={c.icon} className="h-4 w-4 text-[var(--mz-blue-text)]" />,
          run: () => void invokeCommand(c.id, cmd),
        });
      }
    }

    list.push({
      id: "act:webhook",
      section: "Thao tác nhanh",
      title: "Gửi Test Webhook",
      subtitle: "Mở hộp thoại kích hoạt pipeline qua POST /api/v1/webhook",
      icon: <Globe className="h-4 w-4 text-[var(--mz-amber-text)]" />,
      run: () => setWebhookModalOpen(true),
    });

    list.push(
      {
        id: "nav:overview",
        section: "Điều hướng",
        title: "Tổng quan",
        icon: <LayoutGrid className="h-4 w-4" />,
        run: () => setPage("overview"),
      },
      {
        id: "nav:inbox",
        section: "Điều hướng",
        title: "Hộp thư duyệt",
        icon: <Inbox className="h-4 w-4" />,
        run: () => setPage("inbox"),
      },
      {
        id: "nav:stream",
        section: "Điều hướng",
        title: "Hoạt động",
        icon: <Activity className="h-4 w-4" />,
        run: () => setPage("stream"),
      },
      {
        id: "nav:jobs",
        section: "Điều hướng",
        title: "Tiến trình & Trace",
        icon: <Clock className="h-4 w-4" />,
        run: () => setPage("jobs"),
      },
      {
        id: "nav:rules",
        section: "Điều hướng",
        title: "Luật tự động",
        icon: <FileCode2 className="h-4 w-4" />,
        run: () => setPage("rules"),
      },
      {
        id: "nav:connectors",
        section: "Điều hướng",
        title: "Kết nối & Plugins",
        icon: <Link2 className="h-4 w-4" />,
        run: () => setPage("connectors"),
      }
    );

    for (const rec of (state.approvals || []).slice(0, 15)) {
      list.push({
        id: `app:${rec.job_id}`,
        section: "Hộp thư duyệt",
        title: rec.title || rec.job_id,
        subtitle: `${rec.badge || rec.pipeline_name} · ${rec.status}`,
        icon: <Inbox className="h-4 w-4 text-[var(--mz-amber-text)]" />,
        run: () => openApprovalInInbox(rec.job_id),
      });
    }

    for (const c of catalog) {
      list.push({
        id: `conn:${c.id}`,
        section: c.tier === "plugin" ? "Plugin" : "Core Connector",
        title: c.name,
        subtitle: c.subtitle,
        icon: <ConnectorIcon icon={c.icon} className="h-4 w-4 text-[var(--mz-secondary)]" />,
        run: () => openConnectorDetail(c.id),
      });
    }

    const q = query.trim().toLowerCase();
    if (!q) return list;
    return list.filter(
      (i) =>
        i.title.toLowerCase().includes(q) ||
        (i.subtitle || "").toLowerCase().includes(q) ||
        i.section.toLowerCase().includes(q)
    );
  }, [
    query,
    state.approvals,
    catalog,
    invokeCommand,
    setWebhookModalOpen,
    setPage,
    openApprovalInInbox,
    openConnectorDetail,
  ]);

  if (!open) return null;

  const safeIdx = Math.min(selectedIdx, Math.max(items.length - 1, 0));

  const runItem = (item?: PaletteItem) => {
    if (!item) return;
    setOpen(false);
    item.run();
  };

  return (
    <div
      className="fixed inset-0 z-50 flex items-start justify-center bg-[var(--mz-scrim)] pt-[12vh] px-4 backdrop-blur-[2px]"
      onClick={(e) => {
        if (e.target === e.currentTarget) setOpen(false);
      }}
    >
      <div className="w-full max-w-lg rounded-[var(--mz-radius-lg)] border border-[var(--mz-border-strong)] bg-[var(--mz-card)] shadow-[var(--mz-shadow-lg)] overflow-hidden">
        <div className="flex items-center gap-2.5 border-b border-[var(--mz-border)] px-4 py-3">
          <Search className="h-4 w-4 text-[var(--mz-muted)]" />
          <input
            ref={inputRef}
            value={query}
            onChange={(e) => {
              setQuery(e.target.value);
              setSelectedIdx(0);
            }}
            onKeyDown={(e) => {
              if (e.key === "Escape") setOpen(false);
              else if (e.key === "ArrowDown") {
                e.preventDefault();
                setSelectedIdx((i) => Math.min(i + 1, items.length - 1));
              } else if (e.key === "ArrowUp") {
                e.preventDefault();
                setSelectedIdx((i) => Math.max(i - 1, 0));
              } else if (e.key === "Enter") {
                e.preventDefault();
                runItem(items[safeIdx]);
              }
            }}
            placeholder="Tìm trang, yêu cầu duyệt, connector hoặc thao tác nhanh…"
            className="flex-1 bg-transparent text-[13px] text-[var(--mz-ink)] placeholder:text-[var(--mz-muted)] focus:outline-none"
          />
          <kbd className="rounded border border-[var(--mz-border)] bg-[var(--mz-inset)] px-1.5 py-0.5 text-[10px] font-mono text-[var(--mz-muted)]">
            ESC
          </kbd>
        </div>

        <div className="max-h-80 overflow-y-auto p-1.5 space-y-0.5">
          {items.length === 0 ? (
            <div className="py-8 text-center text-[12px] text-[var(--mz-muted)]">Không tìm thấy kết quả phù hợp.</div>
          ) : (
            items.map((item, idx) => (
              <button
                key={item.id}
                type="button"
                onMouseEnter={() => setSelectedIdx(idx)}
                onClick={() => runItem(item)}
                className={`flex w-full items-center gap-3 rounded-[var(--mz-radius)] px-3 py-2 text-left cursor-pointer transition-colors ${
                  idx === safeIdx ? "bg-[var(--mz-hover)] text-[var(--mz-ink)]" : "text-[var(--mz-secondary)]"
                }`}
              >
                <span className="shrink-0">{item.icon}</span>
                <div className="flex-1 min-w-0">
                  <div className="text-[13px] font-medium truncate">{item.title}</div>
                  {item.subtitle && <div className="text-[11px] text-[var(--mz-muted)] truncate">{item.subtitle}</div>}
                </div>
                <span className="text-[10px] text-[var(--mz-muted)] shrink-0">{item.section}</span>
              </button>
            ))
          )}
        </div>
      </div>
    </div>
  );
}
