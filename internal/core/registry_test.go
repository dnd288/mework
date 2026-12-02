package core

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

type stubPlugin struct {
	manifest PluginManifest
	status   StatusReport
}

func (s *stubPlugin) Manifest() PluginManifest           { return s.manifest }
func (s *stubPlugin) Init(context.Context, Host) error   { return nil }
func (s *stubPlugin) Configure(RawConfig) error          { return nil }
func (s *stubPlugin) Status(context.Context) StatusReport { return s.status }
func (s *stubPlugin) Execute(_ context.Context, action string, in NodeInput) (NodeOutput, error) {
	return NodeOutput{Summary: action + ":" + in.JobID}, nil
}
func (s *stubPlugin) HandleCommand(_ context.Context, cmd string, _ map[string]any) (any, error) {
	return map[string]string{"cmd": cmd}, nil
}

func TestRegistryLifecycleAndRouting(t *testing.T) {
	reg := NewRegistry()
	p := &stubPlugin{
		manifest: PluginManifest{
			ID:       "demo",
			Name:     "Demo Plugin",
			Category: "action",
			Executes: []ActionSpec{{Name: "demo.run", Description: "run"}},
		},
		status: StatusReport{State: "READY", Enabled: true, UpdatedAt: time.Now()},
	}

	if err := reg.Register(p); err != nil {
		t.Fatalf("Register failed: %v", err)
	}
	if err := reg.Register(p); err == nil {
		t.Fatal("expected duplicate registration error")
	}

	if got, ok := reg.Get("demo"); !ok || got.Manifest().Name != "Demo Plugin" {
		t.Fatalf("Get returned unexpected result: %v, %v", got, ok)
	}

	manifests := reg.ListManifests()
	if len(manifests) != 1 || manifests[0].ID != "demo" {
		t.Fatalf("unexpected manifests: %+v", manifests)
	}

	statuses := reg.AllStatuses(context.Background())
	if statuses["demo"].State != "READY" {
		t.Fatalf("unexpected status: %+v", statuses)
	}

	out, err := reg.ExecuteAction(context.Background(), "demo.run", NodeInput{JobID: "j1"})
	if err != nil || out.Summary != "demo.run:j1" {
		t.Fatalf("ExecuteAction failed: %+v, %v", out, err)
	}

	if _, err := reg.ExecuteAction(context.Background(), "missing.action", NodeInput{}); err == nil {
		t.Fatal("expected unknown action error")
	}

	cmdRes, err := reg.InvokeCommand(context.Background(), "demo", "ping", nil)
	if err != nil || cmdRes.(map[string]string)["cmd"] != "ping" {
		t.Fatalf("InvokeCommand failed: %+v, %v", cmdRes, err)
	}
}

func TestCoreManifestsPresent(t *testing.T) {
	reg := NewRegistry()
	for _, m := range CoreManifests() {
		if err := reg.RegisterManifest(m); err != nil {
			t.Fatalf("RegisterManifest(%s) failed: %v", m.ID, err)
		}
	}
	list := reg.ListManifests()
	if len(list) != 5 {
		t.Fatalf("expected 5 core manifests, got %d", len(list))
	}
	for _, m := range list {
		if m.Tier != "core" {
			t.Fatalf("expected tier=core on %s, got %q", m.ID, m.Tier)
		}
	}
}

func TestCurrentVersionInfoMatchesVersionFile(t *testing.T) {
	raw, err := os.ReadFile("../../VERSION")
	if err != nil {
		t.Fatalf("read ../../VERSION: %v", err)
	}
	fileVer := strings.TrimSpace(string(raw))
	if fileVer == "" {
		t.Fatal("VERSION file is empty")
	}
	if CoreVersion != fileVer {
		t.Fatalf("CoreVersion = %q, want %q from VERSION file", CoreVersion, fileVer)
	}
	info := CurrentVersionInfo()
	if info.CoreVersion != fileVer || info.PluginAPIVersion != "v1" || info.GoVersion == "" {
		t.Fatalf("unexpected CurrentVersionInfo: %+v", info)
	}
}
