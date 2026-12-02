package plugins

import (
	"path/filepath"
	"testing"
	"time"

	"mework/internal/config"
	"mework/internal/core"
	"mework/internal/engine"
	"mework/internal/eventbus"
)

func TestRegisterBundledRespectsEnabledPlugins(t *testing.T) {
	tmpDir := t.TempDir()

	// 1. ENABLED_PLUGINS=none -> pure core mode: zero bundled manifests, zero rules, nil ingestors
	t.Setenv("ENABLED_PLUGINS", "none")
	t.Setenv("WORKFLOW_SETTINGS_FILE", filepath.Join(tmpDir, "missing.json"))
	cfgNone := config.Load()

	regNone := core.NewRegistry()
	for _, m := range core.CoreManifests() {
		_ = regNone.RegisterManifest(m)
	}
	busNone := eventbus.NewBus(50)
	storeNone := engine.NewStore(time.Minute)
	wtNone := engine.NewWorktreeManager(filepath.Join(tmpDir, "wt1"))
	dispNone := engine.NewDispatcher(1, storeNone, wtNone, nil)

	rtNone, err := RegisterBundled(BundledOptions{
		Config:     cfgNone,
		Registry:   regNone,
		Dispatcher: dispNone,
		Store:      storeNone,
		Worktrees:  wtNone,
		EventBus:   busNone,
	})
	if err != nil {
		t.Fatalf("RegisterBundled none failed: %v", err)
	}
	if len(regNone.ListManifests()) != 5 {
		t.Fatalf("expected only 5 core manifests under none, got %d", len(regNone.ListManifests()))
	}
	if len(busNone.ListRules()) != 0 {
		t.Fatalf("expected 0 event rules under none, got %d", len(busNone.ListRules()))
	}
	if rtNone.EmailIngestor != nil || rtNone.SlackIngestor != nil {
		t.Fatal("expected nil email & slack ingestors under ENABLED_PLUGINS=none")
	}

	// 2. ENABLED_PLUGINS=pr_review -> only PR Review manifest & rules added
	t.Setenv("ENABLED_PLUGINS", "pr_review")
	cfgPR := config.Load()
	regPR := core.NewRegistry()
	for _, m := range core.CoreManifests() {
		_ = regPR.RegisterManifest(m)
	}
	busPR := eventbus.NewBus(50)
	dispPR := engine.NewDispatcher(1, storeNone, wtNone, nil)

	rtPR, err := RegisterBundled(BundledOptions{
		Config:     cfgPR,
		Registry:   regPR,
		Dispatcher: dispPR,
		Store:      storeNone,
		Worktrees:  wtNone,
		EventBus:   busPR,
	})
	if err != nil {
		t.Fatalf("RegisterBundled pr_review failed: %v", err)
	}
	if len(regPR.ListManifests()) != 6 {
		t.Fatalf("expected 6 manifests (5 core + pr_review), got %d", len(regPR.ListManifests()))
	}
	if len(busPR.ListRules()) != 5 {
		t.Fatalf("expected 5 PR Review rules, got %d", len(busPR.ListRules()))
	}
	if rtPR.EmailIngestor != nil || rtPR.SlackIngestor != nil {
		t.Fatal("expected email & slack ingestors to remain nil when only pr_review enabled")
	}
}
