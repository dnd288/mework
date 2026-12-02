import { X } from "lucide-react";
import { useDashboardStore } from "../../stores/useDashboardStore";
import type { Tone } from "../../api/types";

const TOAST_TONE: Record<Tone, string> = {
  emerald: "border-[rgba(34,197,94,0.4)] bg-[var(--mz-card)] text-[var(--mz-emerald-text)]",
  amber: "border-[rgba(234,179,8,0.4)] bg-[var(--mz-card)] text-[var(--mz-amber-text)]",
  blue: "border-[rgba(59,130,246,0.4)] bg-[var(--mz-card)] text-[var(--mz-blue-text)]",
  rose: "border-[rgba(239,68,68,0.4)] bg-[var(--mz-card)] text-[var(--mz-rose-text)]",
  violet: "border-[rgba(139,92,246,0.4)] bg-[var(--mz-card)] text-[var(--mz-violet-text)]",
  neutral: "border-[var(--mz-border-strong)] bg-[var(--mz-card)] text-[var(--mz-ink)]",
};

export function ToastContainer() {
  const toasts = useDashboardStore((s) => s.toasts);
  const removeToast = useDashboardStore((s) => s.removeToast);

  if (toasts.length === 0) return null;

  return (
    <div
      className="fixed bottom-4 right-4 z-[60] flex max-w-sm flex-col gap-2"
      role="status"
      aria-live="polite"
    >
      {toasts.map((t) => (
        <div
          key={t.id}
          className={`flex items-start justify-between gap-3 rounded-[var(--mz-radius)] border px-3.5 py-2.5 text-[12px] font-medium shadow-[var(--mz-shadow-md)] ${TOAST_TONE[t.tone]}`}
        >
          <span className="leading-snug">{t.message}</span>
          <button
            type="button"
            onClick={() => removeToast(t.id)}
            aria-label="Đóng thông báo"
            className="text-[var(--mz-muted)] hover:text-[var(--mz-ink)] cursor-pointer"
          >
            <X className="h-3.5 w-3.5" />
          </button>
        </div>
      ))}
    </div>
  );
}
