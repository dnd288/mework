import type { ButtonHTMLAttributes, ReactNode } from "react";
import { Loader2 } from "lucide-react";

type Variant = "primary" | "secondary" | "success" | "danger" | "ghost";
type Size = "sm" | "md";

const VARIANT_CLS: Record<Variant, string> = {
  primary:
    "bg-[var(--mz-accent)] hover:bg-[var(--mz-accent-hover)] text-white border-[rgba(240,103,83,0.45)] shadow-sm",
  secondary:
    "bg-[var(--mz-raised)] hover:bg-[var(--mz-hover)] text-[var(--mz-ink)] border-[var(--mz-border-strong)]",
  success:
    "bg-[var(--mz-emerald-bg)] hover:bg-[rgba(34,197,94,0.22)] text-[var(--mz-emerald-text)] border-[rgba(34,197,94,0.35)]",
  danger:
    "bg-[var(--mz-rose-bg)] hover:bg-[rgba(239,68,68,0.22)] text-[var(--mz-rose-text)] border-[rgba(239,68,68,0.35)]",
  ghost:
    "bg-transparent hover:bg-[var(--mz-hover)] text-[var(--mz-secondary)] hover:text-[var(--mz-ink)] border-transparent",
};

const SIZE_CLS: Record<Size, string> = {
  sm: "h-7 px-2.5 text-[12px]",
  md: "h-8 px-3.5 text-[12px]",
};

interface ButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
  variant?: Variant;
  size?: Size;
  loading?: boolean;
  children: ReactNode;
}

export function Button({
  variant = "secondary",
  size = "md",
  loading = false,
  disabled,
  className = "",
  type = "button",
  children,
  ...rest
}: ButtonProps) {
  return (
    <button
      type={type}
      disabled={disabled || loading}
      className={`inline-flex items-center justify-center gap-1.5 rounded-[var(--mz-radius)] border font-medium transition-colors cursor-pointer disabled:opacity-50 disabled:cursor-not-allowed whitespace-nowrap ${VARIANT_CLS[variant]} ${SIZE_CLS[size]} ${className}`}
      {...rest}
    >
      {loading && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
      {children}
    </button>
  );
}
