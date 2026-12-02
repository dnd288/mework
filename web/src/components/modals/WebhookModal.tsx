import { useEffect, useState } from "react";
import { Globe } from "lucide-react";
import { useDashboardStore } from "../../stores/useDashboardStore";
import { Button } from "../ui/Button";
import { Modal } from "../ui/Modal";

const DEFAULT_DATA = `{
  "title": "Sample Webhook Task",
  "project": "demo-app",
  "summary": "Triggered manually from Dashboard"
}`;

const PR_SAMPLE_DATA = `{
  "project": "demo-app",
  "repo_path": "/path/to/demo-app",
  "pr_number": 101,
  "branch": "HEAD",
  "pr_url": "https://github.com/acme/demo-app/pull/101",
  "sender_name": "alice.dev",
  "trigger_text": "@owner review PR này giúp mình"
}`;

export function WebhookModal() {
  const open = useDashboardStore((s) => s.webhookModalOpen);
  const setOpen = useDashboardStore((s) => s.setWebhookModalOpen);
  const pipelines = useDashboardStore((s) => s.state.pipelines || []);
  const submitWebhook = useDashboardStore((s) => s.submitWebhook);

  const [pipeline, setPipeline] = useState(pipelines[0] || "pr_review");
  const [source, setSource] = useState("webhook");
  const [clanId, setClanId] = useState("0");
  const [channelId, setChannelId] = useState("1000000000000000020");
  const [messageId, setMessageId] = useState("1000000000000000030");
  const [dataJson, setDataJson] = useState(DEFAULT_DATA);
  const [parseErr, setParseErr] = useState("");

  useEffect(() => {
    if (open && pipelines.length > 0 && !pipelines.includes(pipeline)) {
      const nextPipe = pipelines[0];
      setPipeline(nextPipe);
      setDataJson(nextPipe === "pr_review" ? PR_SAMPLE_DATA : DEFAULT_DATA);
    }
  }, [open, pipelines, pipeline]);

  const handlePipelineChange = (next: string) => {
    setPipeline(next);
    if (next === "pr_review") {
      setSource("mezon_shadow_bot");
      setDataJson(PR_SAMPLE_DATA);
    } else {
      setSource("webhook");
      setDataJson(DEFAULT_DATA);
    }
  };

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    setParseErr("");
    let parsed: Record<string, unknown> = {};
    try {
      const raw = JSON.parse(dataJson);
      if (raw && typeof raw === "object" && !Array.isArray(raw)) {
        parsed = raw as Record<string, unknown>;
      } else {
        setParseErr("Data JSON phải là một object { ... }.");
        return;
      }
    } catch (err) {
      setParseErr(err instanceof Error ? err.message : "Invalid JSON");
      return;
    }

    void submitWebhook({
      source: source.trim() || "webhook",
      pipeline: pipeline.trim(),
      clan_id: clanId.trim() || "0",
      channel_id: channelId.trim(),
      message_id: messageId.trim(),
      data: parsed,
    });
  };

  return (
    <Modal open={open} title="Gửi HTTP Webhook Event (/api/v1/webhook)" onClose={() => setOpen(false)}>
      <form onSubmit={handleSubmit} className="space-y-3">
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
          <div>
            <label className="block text-[11px] font-medium text-[var(--mz-secondary)] mb-1">Target Pipeline</label>
            {pipelines.length > 0 ? (
              <select
                value={pipeline}
                onChange={(e) => handlePipelineChange(e.target.value)}
                className="w-full rounded-[var(--mz-radius)] border border-[var(--mz-border)] bg-[var(--mz-input-bg)] px-3 py-1.5 text-[12px] font-mono text-[var(--mz-ink)] focus:border-[var(--mz-accent)] focus:outline-none"
              >
                {pipelines.map((p) => (
                  <option key={p} value={p}>
                    {p}
                  </option>
                ))}
              </select>
            ) : (
              <input
                value={pipeline}
                onChange={(e) => setPipeline(e.target.value)}
                required
                placeholder="pipeline_name"
                className="w-full rounded-[var(--mz-radius)] border border-[var(--mz-border)] bg-[var(--mz-input-bg)] px-3 py-1.5 text-[12px] font-mono text-[var(--mz-ink)] focus:border-[var(--mz-accent)] focus:outline-none"
              />
            )}
          </div>
          <div>
            <label className="block text-[11px] font-medium text-[var(--mz-secondary)] mb-1">Source</label>
            <input
              value={source}
              onChange={(e) => setSource(e.target.value)}
              className="w-full rounded-[var(--mz-radius)] border border-[var(--mz-border)] bg-[var(--mz-input-bg)] px-3 py-1.5 text-[12px] font-mono text-[var(--mz-ink)] focus:border-[var(--mz-accent)] focus:outline-none"
            />
          </div>
          <div>
            <label className="block text-[11px] font-medium text-[var(--mz-secondary)] mb-1">Clan ID</label>
            <input
              value={clanId}
              onChange={(e) => setClanId(e.target.value)}
              className="w-full rounded-[var(--mz-radius)] border border-[var(--mz-border)] bg-[var(--mz-input-bg)] px-3 py-1.5 text-[12px] font-mono text-[var(--mz-ink)] focus:border-[var(--mz-accent)] focus:outline-none"
            />
          </div>
          <div>
            <label className="block text-[11px] font-medium text-[var(--mz-secondary)] mb-1">Channel ID</label>
            <input
              value={channelId}
              onChange={(e) => setChannelId(e.target.value)}
              className="w-full rounded-[var(--mz-radius)] border border-[var(--mz-border)] bg-[var(--mz-input-bg)] px-3 py-1.5 text-[12px] font-mono text-[var(--mz-ink)] focus:border-[var(--mz-accent)] focus:outline-none"
            />
          </div>
          <div className="sm:col-span-2">
            <label className="block text-[11px] font-medium text-[var(--mz-secondary)] mb-1">Message ID</label>
            <input
              value={messageId}
              onChange={(e) => setMessageId(e.target.value)}
              className="w-full rounded-[var(--mz-radius)] border border-[var(--mz-border)] bg-[var(--mz-input-bg)] px-3 py-1.5 text-[12px] font-mono text-[var(--mz-ink)] focus:border-[var(--mz-accent)] focus:outline-none"
            />
          </div>
        </div>

        <div>
          <label className="block text-[11px] font-medium text-[var(--mz-secondary)] mb-1">Payload Data (JSON)</label>
          <textarea
            value={dataJson}
            onChange={(e) => setDataJson(e.target.value)}
            rows={7}
            className="w-full rounded-[var(--mz-radius)] border border-[var(--mz-border)] bg-[var(--mz-input-bg)] p-2.5 text-[12px] font-mono text-[var(--mz-ink)] focus:border-[var(--mz-accent)] focus:outline-none"
          />
          {parseErr && <div className="mt-1 text-[11px] text-[var(--mz-rose-text)]">{parseErr}</div>}
        </div>

        <div className="flex justify-end gap-2 pt-3 border-t border-[var(--mz-border)]">
          <Button variant="secondary" onClick={() => setOpen(false)}>
            Hủy
          </Button>
          <Button type="submit" variant="primary">
            <Globe className="h-3.5 w-3.5" />
            Gửi Webhook
          </Button>
        </div>
      </form>
    </Modal>
  );
}
