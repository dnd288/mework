import type {
  ApprovalRecord,
  BlazoRunDetail,
  DashboardState,
  EventRule,
  PluginManifest,
  RuntimeSettings,
} from "./types";

async function parseJSON<T>(res: Response): Promise<T> {
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    const errObj = data as { message?: string; error?: string };
    throw new Error(errObj.message || errObj.error || `HTTP ${res.status} ${res.statusText}`);
  }
  return data as T;
}

export async function fetchCatalog(): Promise<PluginManifest[]> {
  const data = await parseJSON<{ connectors?: PluginManifest[] }>(await fetch("/api/v1/catalog"));
  return Array.isArray(data.connectors) ? data.connectors : [];
}

export async function fetchDashboardState(): Promise<DashboardState> {
  return parseJSON<DashboardState>(await fetch("/api/v1/dashboard/state"));
}

export async function saveDashboardConfig(
  cfg: Partial<RuntimeSettings>
): Promise<{ status: string; config: Partial<RuntimeSettings> }> {
  return parseJSON(
    await fetch("/api/v1/dashboard/config", {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(cfg),
    })
  );
}

export async function updateEventRule(rule: EventRule): Promise<{ status: string; rule?: EventRule }> {
  return parseJSON(
    await fetch("/api/v1/events/rules", {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(rule),
    })
  );
}

export async function invokePluginCommand(
  pluginId: string,
  commandId: string,
  payload?: Record<string, unknown>
): Promise<{ status: string; plugin?: string; command?: string; result?: unknown; message?: string }> {
  return parseJSON(
    await fetch(`/api/v1/plugins/${encodeURIComponent(pluginId)}/commands/${encodeURIComponent(commandId)}`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload || {}),
    })
  );
}

export interface WebhookPayload {
  source: string;
  pipeline: string;
  clan_id?: string;
  channel_id?: string;
  message_id?: string;
  data: Record<string, unknown>;
}

export async function submitWebhook(payload: WebhookPayload): Promise<{ status: string; job_id?: string }> {
  return parseJSON(
    await fetch("/api/v1/webhook", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    })
  );
}

export async function saveApprovalDraft(jobId: string, draft: string): Promise<{ record?: ApprovalRecord }> {
  return parseJSON(
    await fetch(`/api/v1/approvals/${encodeURIComponent(jobId)}/draft`, {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ draft }),
    })
  );
}

export async function runApprovalAction(jobId: string, actionId: string): Promise<{ record?: ApprovalRecord }> {
  return parseJSON(
    await fetch(`/api/v1/approvals/${encodeURIComponent(jobId)}/actions/${encodeURIComponent(actionId)}`, {
      method: "POST",
    })
  );
}

export async function fetchRunDetail(runId: string): Promise<BlazoRunDetail> {
  return parseJSON<BlazoRunDetail>(await fetch(`/api/v1/dashboard/runs/${encodeURIComponent(runId)}`));
}
