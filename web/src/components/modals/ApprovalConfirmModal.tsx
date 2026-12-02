import { AlertTriangle, Send } from "lucide-react";
import { useDashboardStore } from "../../stores/useDashboardStore";
import { Button } from "../ui/Button";
import { Modal } from "../ui/Modal";

export function ApprovalConfirmModal() {
  const confirmation = useDashboardStore((s) => s.approvalConfirmation);
  const approvalError = useDashboardStore((s) => s.approvalError);
  const busyActions = useDashboardStore((s) => s.busyActions);
  const confirmApprovalSend = useDashboardStore((s) => s.confirmApprovalSend);
  const closeApprovalModal = useDashboardStore((s) => s.closeApprovalModal);

  const sending = Boolean(confirmation && busyActions[confirmation.jobId] === confirmation.actionId);

  return (
    <Modal
      open={Boolean(confirmation)}
      title={`Xác nhận: ${confirmation?.actionLabel || "Phê duyệt & Gửi"}`}
      onClose={closeApprovalModal}
      maxWidthClass="max-w-2xl"
    >
      {confirmation && (
        <div className="space-y-4">
          <div className="space-y-1.5">
            <div className="text-[11px] font-semibold uppercase tracking-wider text-[var(--mz-muted)]">
              Đích nhận
            </div>
            <pre className="rounded-[var(--mz-radius)] border border-[var(--mz-border)] bg-[var(--mz-inset)] p-3 text-[12px] font-mono text-[var(--mz-ink)] whitespace-pre-wrap break-words">
              {confirmation.destination}
            </pre>
          </div>

          {confirmation.content && (
            <div className="space-y-1.5">
              <div className="text-[11px] font-semibold uppercase tracking-wider text-[var(--mz-muted)]">
                Nội dung sẽ gửi đi
              </div>
              <pre className="max-h-72 overflow-y-auto rounded-[var(--mz-radius)] border border-[var(--mz-border)] bg-[var(--mz-inset)] p-3 text-[12px] text-[var(--mz-ink)] whitespace-pre-wrap break-words">
                {confirmation.content}
              </pre>
            </div>
          )}

          {approvalError && (
            <div className="flex items-start gap-2 rounded-[var(--mz-radius)] border border-[rgba(239,68,68,0.35)] bg-[var(--mz-rose-bg)] px-3 py-2 text-[12px] text-[var(--mz-rose-text)]">
              <AlertTriangle className="h-4 w-4 shrink-0 mt-0.5" />
              <span>{approvalError}</span>
            </div>
          )}

          <div className="flex items-center justify-end gap-2 pt-2 border-t border-[var(--mz-border)]">
            <Button variant="secondary" onClick={closeApprovalModal}>
              {sending ? "Đóng (không hủy gửi)" : "Quay lại"}
            </Button>
            <Button variant="primary" loading={sending} onClick={() => void confirmApprovalSend()}>
              {!sending && <Send className="h-3.5 w-3.5" />}
              {sending ? "Đang gửi…" : `Xác nhận ${confirmation.actionLabel}`}
            </Button>
          </div>
        </div>
      )}
    </Modal>
  );
}
