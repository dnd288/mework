package extensions

import (
	"mework/internal/approval"
	"mework/internal/config"
	"mework/internal/core"
	"mework/internal/engine"
	"mework/internal/eventbus"
	"mework/internal/mezonbot"
	"mework/internal/telemetry"
)

// Context exposes stable core dependencies (Plugin API v1) to user extensions.
type Context struct {
	Registry               *core.Registry
	Dispatcher             *engine.Dispatcher
	Config                 *config.Config
	Approvals              *approval.Store
	Telemetry              *telemetry.Client
	EventBus               *eventbus.Bus
	RegisterApprovalAction func(actionID string, fn mezonbot.ActionHandler)
}

// RegisterAll wires custom user plugins, connectors, and pipelines into the core daemon.
//
// Forkers should add their own packages under extensions/<name>/ and register them here so
// merging upstream core release tags (e.g., `git merge v0.2.0`) remains conflict-free.
func RegisterAll(_ Context) error {
	return nil
}
