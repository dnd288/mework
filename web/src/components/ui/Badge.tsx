import type { ReactNode } from "react";
import type { Tone } from "../../api/types";

const TONE_STYLE: Record<Tone, string> = {
  emerald: "bg-[var(--mz-emerald-bg)] text-[var(--mz-emerald-text)] border-[rgba(34,197,94,0.28)]",
  amber: "bg-[var(--mz-amber-bg)] text-[var(--mz-amber-text)] border-[rgba(234,179,8,0.28)]",
  blue: "bg-[var(--mz-blue-bg)] text-[var(--mz-blue-text)] border-[rgba(59,130,246,0.28)]",
  rose: "bg-[var(--mz-rose-bg)] text-[var(--mz-rose-text)] border-[rgba(239,68,68,0.28)]",
  violet: "bg-[var(--mz-violet-bg)] text-[var(--mz-violet-text)] border-[rgba(139,92,246,0.28)]",
  neutral: "bg-[var(--mz-raised)] text-[var(--mz-secondary)] border-[var(--mz-border)]",
};

interface BadgeProps {
  tone?: Tone;
  children: ReactNode;
  className?: string;
}

export function Badge({ tone = "neutral", children, className = "" }: BadgeProps) {
  return (
    <span
      className={`inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-[11px] font-semibold leading-tight whitespace-nowrap ${TONE_STYLE[tone]} ${className}`}
    >
      {children}
    </span>
  );
}
