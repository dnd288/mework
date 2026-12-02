package eventbus

import "testing"

func TestNewBusStartsEmptyAndRegistersRules(t *testing.T) {
	b := NewBus(50)
	if got := len(b.ListRules()); got != 0 {
		t.Fatalf("expected core bus to start with 0 rules, got %d", got)
	}

	b.RegisterRules(&EventRule{
		ID:         "custom_rule_1",
		Name:       "Custom Webhook Rule",
		Group:      "Custom",
		Enabled:    true,
		SourceConn: "webhook",
		OnEvent:    "webhook.onReceived",
		TargetConn: "agent_runner",
		DoAction:   "agent_runner.runProcess",
	})
	if got := len(b.ListRules()); got != 1 {
		t.Fatalf("expected 1 rule after RegisterRules, got %d", got)
	}

	// Re-registering preserves enabled state & hits count.
	b.UpdateRule(EventRule{ID: "custom_rule_1", Name: "Custom Webhook Rule", Enabled: false})
	b.RegisterRules(&EventRule{ID: "custom_rule_1", Name: "Custom Webhook Rule", Enabled: true})
	if b.ListRules()[0].Enabled {
		t.Fatal("expected duplicate RegisterRules call to preserve disabled toggle")
	}
}

func TestCorrelationResolverAndGenericFallback(t *testing.T) {
	b := NewBus(50)
	if cid := b.CorrelationIDForJob("custom_pipe", map[string]any{"job_id": "j-1"}); cid != "corr:custom_pipe:j-1" {
		t.Fatalf("unexpected generic fallback cid: %q", cid)
	}

	b.RegisterCorrelationResolver("custom_pipe", func(payload map[string]any) string {
		if id, ok := payload["ticket_id"].(string); ok && id != "" {
			return "corr:ticket:" + id
		}
		return ""
	})
	if cid := b.CorrelationIDForJob("custom_pipe", map[string]any{"ticket_id": "T-42"}); cid != "corr:ticket:T-42" {
		t.Fatalf("unexpected resolver cid: %q", cid)
	}
}
