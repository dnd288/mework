package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLegacyFlatSettingsDecodeAndCustomPluginPersistence(t *testing.T) {
	tmpDir := t.TempDir()
	settingsFile := filepath.Join(tmpDir, "workflow-settings.json")

	legacyJSON := `{
  "agent_bin": "codex",
  "shadow_bot_enabled": true,
  "pr_review_prompt": "/review {{pr_url}}",
  "github_username": "@octocat",
  "email_enabled": false,
  "email_scan_limit": 42,
  "slack_enabled": true,
  "slack_channel_ids": "C111,C222"
}`
	if err := os.WriteFile(settingsFile, []byte(legacyJSON), 0644); err != nil {
		t.Fatal(err)
	}

	rs, err := DecodeRuntimeSettings([]byte(legacyJSON))
	if err != nil {
		t.Fatalf("DecodeRuntimeSettings failed: %v", err)
	}
	if rs.AgentBinary != "codex" {
		t.Fatalf("expected agent_bin=codex, got %q", rs.AgentBinary)
	}
	if rs.Plugins["pr_review"]["pr_review_prompt"] != "/review {{pr_url}}" {
		t.Fatalf("expected legacy pr_review_prompt folded into plugins map, got %+v", rs.Plugins["pr_review"])
	}
	if rs.Plugins["email_smtp"]["email_enabled"] != false {
		t.Fatalf("expected legacy email_enabled folded into plugins map, got %+v", rs.Plugins["email_smtp"])
	}
	if rs.Plugins["slack_watcher"]["slack_channel_ids"] != "C111,C222" {
		t.Fatalf("expected legacy slack_channel_ids folded into plugins map, got %+v", rs.Plugins["slack_watcher"])
	}

	cfg := &Config{
		SettingsFile:   settingsFile,
		EnabledPlugins: []string{"pr_review", "email_smtp", "slack_watcher", "custom_ext"},
		PluginsExplicit: true,
		PluginSettings: make(map[string]map[string]any),
	}
	rs.Plugins["custom_ext"] = map[string]any{
		"webhook_url": "https://example.invalid/hook",
		"api_token":   "super-secret-value",
	}
	if err := cfg.ApplyRuntimeSettings(rs, true); err != nil {
		t.Fatalf("ApplyRuntimeSettings failed: %v", err)
	}

	if cfg.GitHubUsername != "octocat" || cfg.EmailEnabled || cfg.EmailScanLimit != 42 || !cfg.SlackEnabled {
		t.Fatalf("legacy plugin fields were not applied cleanly: gh=%q email=%v limit=%d slack=%v",
			cfg.GitHubUsername, cfg.EmailEnabled, cfg.EmailScanLimit, cfg.SlackEnabled)
	}

	exported := cfg.ExportRuntimeSettings()
	maskedTok, _ := exported.Plugins["custom_ext"]["api_token"].(string)
	if maskedTok == "super-secret-value" || maskedTok == "" {
		t.Fatalf("expected masked custom plugin secret, got %q", maskedTok)
	}
	if exported.Plugins["custom_ext"]["webhook_url"] != "https://example.invalid/hook" {
		t.Fatalf("expected custom plugin field preserved, got %+v", exported.Plugins["custom_ext"])
	}
}

func TestEnabledPluginsNoneAndSubset(t *testing.T) {
	t.Setenv("ENABLED_PLUGINS", "none")
	t.Setenv("WORKFLOW_SETTINGS_FILE", filepath.Join(t.TempDir(), "missing.json"))
	cfg := Load()
	if cfg.AgentBinary != "claude" {
		t.Fatalf("expected neutral default agent_bin=claude, got %q", cfg.AgentBinary)
	}
	for _, id := range []string{"pr_review", "email_smtp", "slack_watcher"} {
		if cfg.IsPluginEnabled(id) {
			t.Fatalf("expected plugin %q disabled under ENABLED_PLUGINS=none", id)
		}
	}

	t.Setenv("ENABLED_PLUGINS", "pr_review")
	cfgSub := Load()
	if !cfgSub.IsPluginEnabled("pr_review") || cfgSub.IsPluginEnabled("email_smtp") || cfgSub.IsPluginEnabled("slack_watcher") {
		t.Fatalf("unexpected subset enablement: %+v", cfgSub.EnabledPlugins)
	}
}
