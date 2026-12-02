export type PageId = "overview" | "inbox" | "stream" | "jobs" | "rules" | "connectors";

export type Tone = "emerald" | "amber" | "blue" | "rose" | "violet" | "neutral";

export type CoreApprovalStatus =
  | "PENDING_APPROVAL"
  | "EXECUTING"
  | "SENDING"
  | "REWORKING"
  | "APPROVED"
  | "REWORKED"
  | "DISMISSED"
  | "FAILED";

export type ApprovalStatus = CoreApprovalStatus | (string & {});

export interface ApprovalActionSpec {
  id: string;
  label: string;
  variant?: "primary" | "secondary" | "danger" | string;
  confirm?: boolean;
  requires_draft?: boolean;
  allowed_statuses?: ApprovalStatus[];
}

export interface RuntimeSettings {
  agent_bin: string;
  agent_timeout: string;
  agent_stream_json: boolean;
  worktree_base_dir: string;
  idempotency_ttl: string;

  enabled_plugins?: string[];
  shadow_bot_enabled: boolean;
  mezon_host: string;
  mezon_port: string;
  mezon_use_ssl: boolean;
  mezon_shadow_bot_id: string;
  mezon_shadow_bot_token?: string;
  mezon_bot_id: string;
  mezon_bot_token?: string;
  mezon_owner_id: string;
  mezon_owner_username: string;
  mezon_require_mention: boolean;
  mezon_target_clan_id: string;
  mezon_channel_allowlist: string;
  mezon_cli_bin: string;
  mezon_send_cmd: string;

  blazo_enabled: boolean;
  blazo_endpoint: string;

  plugins?: Record<string, Record<string, unknown>>;
}

export interface ApprovalRecord {
  job_id: string;
  idempotency_key: string;
  pipeline_name: string;
  status: ApprovalStatus;
  is_processing?: boolean;

  title?: string;
  subtitle?: string;
  badge?: string;
  badge_tone?: Tone | string;
  summary?: string;
  draft_content?: string;
  destination?: string;
  external_url?: string;
  metadata?: Record<string, unknown>;
  actions?: ApprovalActionSpec[];
  payload?: Record<string, unknown>;

  clan_id?: string;
  channel_id?: string;
  channel_label?: string;
  message_id?: string;
  sender_id?: string;
  sender_name?: string;

  result?: string;
  error?: string;
  reply_output?: string;
  rework_job_id?: string;
  created_at: string;
  updated_at: string;
}

export interface ActiveJob {
  id: string;
  idempotency_key?: string;
  pipeline: string;
  status: string;
  started_at: string;
}

export interface EventItem {
  id: string;
  topic: string;
  correlation_id: string;
  source: string;
  matched_rule_id?: string;
  action_triggered?: string;
  summary: string;
  payload?: Record<string, unknown>;
  created_at: string;
}

export interface CorrelationContext {
  correlation_id: string;
  flow_type: string;
  title: string;
  state: string;
  job_id?: string;
  data?: Record<string, unknown>;
  check_logs?: string[];
  event_ids: string[];
  created_at: string;
  updated_at: string;
}

export interface EventRule {
  id: string;
  name: string;
  group: string;
  enabled: boolean;
  source_connector: string;
  on_event: string;
  filter_expr: string;
  correlation_key: string;
  target_connector: string;
  do_action: string;
  action_params: string;
  emits_next_event?: string;
  hits_count: number;
  last_triggered?: string;
}

export interface TriggerSpec {
  name: string;
  desc: string;
  params: string;
}

export interface ActionSpec {
  name: string;
  desc: string;
  params: string;
}

export interface ConfigOption {
  value: string;
  label: string;
}

export interface ConfigField {
  key: string;
  label: string;
  type: "string" | "bool" | "duration" | "int" | "float" | "secret" | "password" | "textarea" | "select" | "csv" | string;
  required?: boolean;
  secret?: boolean;
  default?: unknown;
  placeholder?: string;
  section?: string;
  options?: ConfigOption[];
  description?: string;
}

export interface CommandSpec {
  id: string;
  label: string;
  description?: string;
  variant?: "primary" | "secondary" | "danger" | string;
  payload?: Record<string, unknown>;
  quick_action?: boolean;
}

export interface PluginManifest {
  id: string;
  name: string;
  tier?: "core" | "plugin" | string;
  category?: string;
  icon: string;
  subtitle: string;
  description?: string;
  triggers: TriggerSpec[];
  executes: ActionSpec[];
  config_schema?: ConfigField[];
  commands?: CommandSpec[];
}

export interface ConnectorStatusReport {
  state?: string;
  label?: string;
  tone?: Tone | string;
  enabled?: boolean;
  online?: boolean;
  warning?: boolean;
  short_meta?: string;
  last_error?: string;
  message?: string;
  metrics?: Record<string, unknown>;
  details?: Record<string, unknown>;
}

export interface BlazoRun {
  id: string;
  agent: string;
  status: "running" | "success" | "error" | string;
  startedAt: number;
  endedAt?: number | null;
  duration?: number | null;
  tokens?: number;
  cost?: number;
}

export interface BlazoSpan {
  id: string;
  parentId?: string;
  name: string;
  type: "session" | "llm" | "tool" | string;
  status: string;
  startedAt: number;
  endedAt?: number | null;
  duration?: number | null;
  metadata?: Record<string, unknown>;
}

export interface BlazoLog {
  timestamp: number | string;
  level: string;
  message: string;
  metadata?: Record<string, unknown>;
}

export interface BlazoError {
  type: string;
  message: string;
  stack?: string;
}

export interface BlazoRunDetail {
  run: BlazoRun;
  spans?: BlazoSpan[];
  logs?: BlazoLog[];
  errors?: BlazoError[];
}

export interface DashboardState {
  status?: string;
  config: Partial<RuntimeSettings>;
  pipelines?: string[];
  active_jobs: ActiveJob[];
  approvals: ApprovalRecord[];
  ingestors: Record<string, ConnectorStatusReport>;
  blazo_online: boolean;
  blazo_runs: BlazoRun[];
  event_rules: EventRule[];
  event_stream: EventItem[];
  correlation_contexts: CorrelationContext[];
}

export interface ToastItem {
  id: string;
  message: string;
  tone: Tone;
}

export interface ApprovalConfirmationSnapshot {
  jobId: string;
  actionId: string;
  actionLabel: string;
  requiresDraft: boolean;
  draft: string;
  content: string;
  destination: string;
}
