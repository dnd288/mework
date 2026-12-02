import type { ReactNode } from "react";

interface EmptyStateProps {
  icon?: ReactNode;
  title: string;
  description?: string;
}

export function EmptyState({ icon, title, description }: EmptyStateProps) {
  return (
    <div className="flex flex-1 flex-col items-center justify-center p-8 text-center">
      {icon && <div className="mb-2.5 text-[var(--mz-muted)]">{icon}</div>}
      <div className="text-[13px] font-medium text-[var(--mz-secondary)]">{title}</div>
      {description && <div className="mt-1 max-w-md text-[12px] text-[var(--mz-muted)]">{description}</div>}
    </div>
  );
}
