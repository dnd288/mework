import { useEffect, useState } from "react";
import { ChevronLeft, Play, RotateCcw, Save } from "lucide-react";
import type { ConfigField, PluginManifest, RuntimeSettings } from "../../api/types";
import { computeConnectorStatus } from "../../lib/format";
import { useDashboardStore } from "../../stores/useDashboardStore";
import { Badge } from "../../components/ui/Badge";
import { Button } from "../../components/ui/Button";
import { ConnectorIcon } from "../../components/ui/ConnectorIcon";
import { EmptyState } from "../../components/ui/EmptyState";

const INPUT_CLS =
  "w-full rounded-[var(--mz-radius)] border border-[var(--mz-border)] bg-[var(--mz-input-bg)] px-3 py-1.5 text-[12px] text-[var(--mz-ink)] placeholder:text-[var(--mz-muted)] focus:border-[var(--mz-accent)] focus:outline-none";

function FieldWrapper({
  label,
  hint,
  fullWidth,
  children,
}: {
  label: string;
  hint?: string;
  fullWidth?: boolean;
  children: React.ReactNode;
}) {
  return (
    <div className={`space-y-1 ${fullWidth ? "sm:col-span-2" : ""}`}>
      <label className="block text-[11px] font-medium text-[var(--mz-secondary)]">{label}</label>
      {children}
      {hint && <div className="text-[11px] text-[var(--mz-muted)]">{hint}</div>}
    </div>
  );
}

export function ConnectorsPage() {
  const state = useDashboardStore((s) => s.state);
  const catalog = useDashboardStore((s) => s.catalog);
  const selectedConnectorId = useDashboardStore((s) => s.selectedConnectorId);
  const connectorSubTab = useDashboardStore((s) => s.connectorSubTab);
  const busyCommands = useDashboardStore((s) => s.busyCommands);

  const setSelectedConnectorId = useDashboardStore((s) => s.setSelectedConnectorId);
  const setConnectorSubTab = useDashboardStore((s) => s.setConnectorSubTab);
  const saveConfig = useDashboardStore((s) => s.saveConfig);
  const invokeCommand = useDashboardStore((s) => s.invokeCommand);
  const setWebhookModalOpen = useDashboardStore((s) => s.setWebhookModalOpen);

  const [form, setForm] = useState<Partial<RuntimeSettings>>(() => structuredClone(state.config || {}));
  const [isDirty, setIsDirty] = useState(false);
  const [saving, setSaving] = useState(false);
  const [mobileShowDetail, setMobileShowDetail] = useState(false);

  // Sync external server config ONLY when user hasn't started editing
  useEffect(() => {
    if (!isDirty) {
      setForm(structuredClone(state.config || {}));
    }
  }, [state.config, isDirty]);

  const activeManifest: PluginManifest | undefined = catalog.find((c) => c.id === selectedConnectorId) || catalog[0];
  const coreManifests = catalog.filter((c) => c.tier !== "plugin");
  const pluginManifests = catalog.filter((c) => c.tier === "plugin");

  const getFieldValue = (manifest: PluginManifest, field: ConfigField): unknown => {
    if (manifest.tier === "plugin") {
      const bucket = form.plugins?.[manifest.id];
      if (bucket && field.key in bucket) {
        return bucket[field.key];
      }
      return field.default;
    }
    const raw = (form as Record<string, unknown>)[field.key];
    return raw !== undefined ? raw : field.default;
  };

  const setFieldValue = (manifest: PluginManifest, key: string, val: unknown) => {
    setForm((prev) => {
      if (manifest.tier === "plugin") {
        return {
          ...prev,
          plugins: {
            ...(prev.plugins || {}),
            [manifest.id]: {
              ...(prev.plugins?.[manifest.id] || {}),
              [key]: val,
            },
          },
        };
      }
      return { ...prev, [key]: val };
    });
    setIsDirty(true);
  };

  const handleSave = async () => {
    setSaving(true);
    const ok = await saveConfig(form);
    setSaving(false);
    if (ok) setIsDirty(false);
  };

  const handleReset = () => {
    setForm(structuredClone(state.config || {}));
    setIsDirty(false);
  };

  const renderSchemaField = (manifest: PluginManifest, field: ConfigField) => {
    const val = getFieldValue(manifest, field);
    const fieldType = field.secret ? "password" : field.type;

    if (fieldType === "bool") {
      return (
        <label
          key={field.key}
          className="sm:col-span-2 flex items-center justify-between gap-4 rounded-[var(--mz-radius)] border border-[var(--mz-border)] bg-[var(--mz-inset)] px-3.5 py-2.5 cursor-pointer"
        >
          <div>
            <div className="text-[13px] font-medium text-[var(--mz-ink)]">{field.label}</div>
            {field.description && <div className="text-[11px] text-[var(--mz-muted)]">{field.description}</div>}
          </div>
          <input
            type="checkbox"
            checked={Boolean(val)}
            onChange={(e) => setFieldValue(manifest, field.key, e.target.checked)}
            className="h-4 w-4 accent-[var(--mz-accent)] cursor-pointer shrink-0"
          />
        </label>
      );
    }

    if (fieldType === "textarea") {
      return (
        <FieldWrapper key={field.key} label={field.label} hint={field.description} fullWidth>
          <textarea
            rows={4}
            className={`${INPUT_CLS} font-mono`}
            placeholder={field.placeholder}
            value={typeof val === "string" ? val : String(val ?? "")}
            onChange={(e) => setFieldValue(manifest, field.key, e.target.value)}
          />
        </FieldWrapper>
      );
    }

    if (fieldType === "select" && field.options && field.options.length > 0) {
      return (
        <FieldWrapper key={field.key} label={field.label} hint={field.description}>
          <select
            className={INPUT_CLS}
            value={typeof val === "string" ? val : String(val ?? field.options[0].value)}
            onChange={(e) => setFieldValue(manifest, field.key, e.target.value)}
          >
            {field.options.map((opt) => (
              <option key={opt.value} value={opt.value}>
                {opt.label}
              </option>
            ))}
          </select>
        </FieldWrapper>
      );
    }

    if (fieldType === "int" || fieldType === "float") {
      const step = fieldType === "float" ? "0.05" : "1";
      return (
        <FieldWrapper key={field.key} label={field.label} hint={field.description}>
          <input
            type="number"
            step={step}
            className={INPUT_CLS}
            placeholder={field.placeholder}
            value={val === undefined || val === null ? "" : String(val)}
            onChange={(e) => {
              const parsed = fieldType === "float" ? parseFloat(e.target.value) : parseInt(e.target.value, 10);
              setFieldValue(manifest, field.key, Number.isNaN(parsed) ? 0 : parsed);
            }}
          />
        </FieldWrapper>
      );
    }

    const fullWidth = fieldType === "csv" || field.key.includes("url") || field.key.includes("endpoint") || field.key.includes("template");
    return (
      <FieldWrapper key={field.key} label={field.label} hint={field.description} fullWidth={fullWidth}>
        <input
          type={fieldType === "password" || fieldType === "secret" ? "password" : "text"}
          className={`${INPUT_CLS} ${fieldType === "duration" || fieldType === "csv" ? "font-mono" : ""}`}
          placeholder={field.placeholder}
          value={typeof val === "string" ? val : String(val ?? "")}
          onChange={(e) => setFieldValue(manifest, field.key, e.target.value)}
        />
      </FieldWrapper>
    );
  };

  const renderSchemaSections = (manifest: PluginManifest) => {
    const schema = manifest.config_schema || [];
    const statusRep = state.ingestors?.[manifest.id];
    const metricEntries = Object.entries(statusRep?.metrics || {}).filter(
      ([, v]) => v !== null && v !== undefined && (typeof v !== "object" || Array.isArray(v))
    );

    const sections = new Map<string, ConfigField[]>();
    for (const f of schema) {
      const sec = f.section || "Cấu hình chung";
      if (!sections.has(sec)) sections.set(sec, []);
      sections.get(sec)!.push(f);
    }

    return (
      <div className="space-y-5">
        {/* Live Runtime Status Banner */}
        {statusRep && (
          <div className="rounded-[var(--mz-radius)] border border-[var(--mz-border)] bg-[var(--mz-inset)] p-4 space-y-2 text-[12px]">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="font-medium text-[var(--mz-ink)]">{statusRep.short_meta || statusRep.label || manifest.name}</div>
              <span className="font-mono text-[11px] text-[var(--mz-muted)]">State: {statusRep.state || "UNKNOWN"}</span>
            </div>
            {statusRep.last_error && (
              <div className="text-[11px] text-[var(--mz-rose-text)] break-words">Lỗi: {statusRep.last_error}</div>
            )}
            {metricEntries.length > 0 && (
              <div className="flex flex-wrap gap-x-4 gap-y-1 pt-1 border-t border-[var(--mz-border)] text-[11px] text-[var(--mz-secondary)]">
                {metricEntries.slice(0, 10).map(([k, v]) => (
                  <span key={k}>
                    <span className="text-[var(--mz-muted)]">{k}:</span>{" "}
                    <code className="text-[var(--mz-ink)]">{Array.isArray(v) ? `${v.length} items` : String(v)}</code>
                  </span>
                ))}
              </div>
            )}
          </div>
        )}

        {/* Commands Bar */}
        {((manifest.commands && manifest.commands.length > 0) || manifest.id === "webhook") && (
          <div className="flex flex-wrap gap-2">
            {(manifest.commands || []).map((cmd) => {
              const busyKey = `${manifest.id}:${cmd.id}`;
              const variant = cmd.variant === "primary" || cmd.variant === "danger" ? cmd.variant : "secondary";
              return (
                <Button
                  key={cmd.id}
                  variant={variant}
                  size="sm"
                  loading={Boolean(busyCommands[busyKey])}
                  onClick={() => void invokeCommand(manifest.id, cmd)}
                >
                  <Play className="h-3.5 w-3.5" /> {cmd.label}
                </Button>
              );
            })}
            {manifest.id === "webhook" && (
              <Button variant="primary" size="sm" onClick={() => setWebhookModalOpen(true)}>
                <Play className="h-3.5 w-3.5" /> Test Webhook (/api/v1/webhook)
              </Button>
            )}
          </div>
        )}

        {schema.length === 0 ? (
          <div className="rounded-[var(--mz-radius)] border border-[var(--mz-border)] bg-[var(--mz-card)] p-4 text-[12px] text-[var(--mz-secondary)]">
            {manifest.id === "webhook"
              ? "HTTP Webhook nhận sự kiện trực tiếp tại POST /api/v1/webhook và định tuyến theo trường pipeline trong JSON payload."
              : "Connector / Plugin này không khai báo trường cấu hình động nào trong ConfigSchema."}
          </div>
        ) : (
          Array.from(sections.entries()).map(([sectionName, fields]) => (
            <div key={sectionName} className="space-y-3">
              <h3 className="text-[11px] font-semibold uppercase tracking-wider text-[var(--mz-muted)] border-b border-[var(--mz-border)] pb-1.5">
                {sectionName}
              </h3>
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-3.5">
                {fields.map((f) => renderSchemaField(manifest, f))}
              </div>
            </div>
          ))
        )}
      </div>
    );
  };

  const renderGroupList = (title: string, items: PluginManifest[]) => {
    if (items.length === 0) return null;
    return (
      <div>
        <div className="px-3.5 pt-3 pb-1 text-[10px] font-semibold uppercase tracking-wider text-[var(--mz-muted)]">
          {title} ({items.length})
        </div>
        <div className="divide-y divide-[var(--mz-border)]">
          {items.map((c) => {
            const st = computeConnectorStatus(c.id, state);
            const active = activeManifest?.id === c.id;
            return (
              <button
                key={c.id}
                type="button"
                onClick={() => {
                  setSelectedConnectorId(c.id);
                  setMobileShowDetail(true);
                }}
                className={`flex w-full items-center gap-3 px-3.5 py-3 text-left transition-colors cursor-pointer ${
                  active ? "bg-[var(--mz-raised)] border-l-2 border-l-[var(--mz-accent)]" : "hover:bg-[var(--mz-hover)]"
                }`}
              >
                <span className="flex h-8 w-8 shrink-0 items-center justify-center rounded-[var(--mz-radius)] border border-[var(--mz-border)] bg-[var(--mz-inset)] text-[var(--mz-secondary)]">
                  <ConnectorIcon icon={c.icon} className="h-4 w-4" />
                </span>
                <div className="flex-1 min-w-0">
                  <div className="text-[13px] font-medium text-[var(--mz-ink)] truncate">{c.name}</div>
                  <div className="text-[11px] text-[var(--mz-muted)] truncate">{st.shortMeta}</div>
                </div>
                <Badge tone={st.tone}>{st.label}</Badge>
              </button>
            );
          })}
        </div>
      </div>
    );
  };

  const hasEditableFields = Boolean(activeManifest?.config_schema && activeManifest.config_schema.length > 0);

  return (
    <div className="flex h-full overflow-hidden">
      {/* Connector Selector */}
      <div
        className={`w-full md:w-[300px] lg:w-[320px] shrink-0 border-r border-[var(--mz-border)] bg-[var(--mz-sidebar)]/40 overflow-y-auto ${
          mobileShowDetail ? "hidden md:block" : "block"
        }`}
      >
        {renderGroupList("Core Platform", coreManifests)}
        {renderGroupList("Plugins & Extensions", pluginManifests)}
      </div>

      {/* Connector Detail */}
      <div className={`flex-1 min-w-0 flex flex-col overflow-hidden ${mobileShowDetail ? "flex" : "hidden md:flex"}`}>
        {activeManifest ? (
          <>
            <div className="border-b border-[var(--mz-border)] px-5 py-4 flex flex-wrap items-center justify-between gap-3 shrink-0">
              <div className="flex items-center gap-3 min-w-0">
                <button
                  type="button"
                  onClick={() => setMobileShowDetail(false)}
                  className="md:hidden rounded p-1 text-[var(--mz-secondary)] hover:bg-[var(--mz-hover)]"
                >
                  <ChevronLeft className="h-4 w-4" />
                </button>
                <span className="flex h-9 w-9 shrink-0 items-center justify-center rounded-[var(--mz-radius)] border border-[var(--mz-border)] bg-[var(--mz-inset)] text-[var(--mz-accent)]">
                  <ConnectorIcon icon={activeManifest.icon} className="h-4 w-4" />
                </span>
                <div className="min-w-0">
                  <div className="flex items-center gap-2">
                    <h2 className="text-[15px] font-semibold text-[var(--mz-ink)] truncate">{activeManifest.name}</h2>
                    <Badge tone={activeManifest.tier === "plugin" ? "violet" : "blue"}>
                      {activeManifest.tier === "plugin" ? "Plugin" : "Core"}
                    </Badge>
                    {isDirty && <Badge tone="amber">Chưa lưu</Badge>}
                  </div>
                  <div className="text-[12px] text-[var(--mz-muted)] truncate">{activeManifest.subtitle}</div>
                </div>
              </div>

              <div className="inline-flex rounded-[var(--mz-radius)] bg-[var(--mz-inset)] p-0.5 border border-[var(--mz-border)]">
                <button
                  type="button"
                  onClick={() => setConnectorSubTab("config")}
                  className={`rounded-[4px] px-3 py-1 text-[11px] font-medium cursor-pointer ${
                    connectorSubTab === "config" ? "bg-[var(--mz-raised)] text-[var(--mz-ink)]" : "text-[var(--mz-muted)]"
                  }`}
                >
                  Cấu hình
                </button>
                <button
                  type="button"
                  onClick={() => setConnectorSubTab("specs")}
                  className={`rounded-[4px] px-3 py-1 text-[11px] font-medium cursor-pointer ${
                    connectorSubTab === "specs" ? "bg-[var(--mz-raised)] text-[var(--mz-ink)]" : "text-[var(--mz-muted)]"
                  }`}
                >
                  Triggers & Actions ({activeManifest.triggers.length + activeManifest.executes.length})
                </button>
              </div>
            </div>

            <div className="flex-1 overflow-y-auto p-5">
              {connectorSubTab === "config" ? (
                renderSchemaSections(activeManifest)
              ) : (
                <div className="space-y-6">
                  <div>
                    <h3 className="text-[11px] font-semibold uppercase tracking-wider text-[var(--mz-muted)] mb-2">
                      Triggers ({activeManifest.triggers.length})
                    </h3>
                    {activeManifest.triggers.length === 0 ? (
                      <div className="text-[12px] text-[var(--mz-muted)]">Connector này không phát trigger.</div>
                    ) : (
                      <div className="rounded-[var(--mz-radius-lg)] border border-[var(--mz-border)] bg-[var(--mz-card)] divide-y divide-[var(--mz-border)]">
                        {activeManifest.triggers.map((t) => (
                          <div key={t.name} className="p-3.5 space-y-1">
                            <div className="font-mono text-[12px] text-[var(--mz-amber-text)]">{t.name}</div>
                            <div className="text-[12px] text-[var(--mz-ink)]">{t.desc}</div>
                            <div className="font-mono text-[11px] text-[var(--mz-muted)]">{t.params}</div>
                          </div>
                        ))}
                      </div>
                    )}
                  </div>

                  <div>
                    <h3 className="text-[11px] font-semibold uppercase tracking-wider text-[var(--mz-muted)] mb-2">
                      Actions ({activeManifest.executes.length})
                    </h3>
                    {activeManifest.executes.length === 0 ? (
                      <div className="text-[12px] text-[var(--mz-muted)]">Connector này không có action.</div>
                    ) : (
                      <div className="rounded-[var(--mz-radius-lg)] border border-[var(--mz-border)] bg-[var(--mz-card)] divide-y divide-[var(--mz-border)]">
                        {activeManifest.executes.map((a) => (
                          <div key={a.name} className="p-3.5 space-y-1">
                            <div className="font-mono text-[12px] text-[var(--mz-blue-text)]">{a.name}</div>
                            <div className="text-[12px] text-[var(--mz-ink)]">{a.desc}</div>
                            <div className="font-mono text-[11px] text-[var(--mz-muted)]">{a.params}</div>
                          </div>
                        ))}
                      </div>
                    )}
                  </div>
                </div>
              )}
            </div>

            {connectorSubTab === "config" && hasEditableFields && (
              <div className="flex items-center justify-end gap-2 border-t border-[var(--mz-border)] bg-[var(--mz-card)] px-5 py-3 shrink-0">
                {isDirty && (
                  <Button variant="ghost" onClick={handleReset}>
                    <RotateCcw className="h-3.5 w-3.5" /> Hoàn tác
                  </Button>
                )}
                <Button variant="primary" loading={saving} onClick={() => void handleSave()}>
                  <Save className="h-3.5 w-3.5" /> Lưu cấu hình
                </Button>
              </div>
            )}
          </>
        ) : (
          <EmptyState title="Chọn một Connector để cấu hình." />
        )}
      </div>
    </div>
  );
}
