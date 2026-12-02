package core

import "context"

// EmitFunc publishes a trigger event to the host runtime.
type EmitFunc func(ctx context.Context, ev Event) error

// Host provides controlled access to kernel services without cross-plugin imports.
type Host interface {
	Emit(ctx context.Context, ev Event) error
}

// Plugin is the base contract implemented by every built-in or extension module.
type Plugin interface {
	Manifest() PluginManifest
	Init(ctx context.Context, host Host) error
	Configure(cfg RawConfig) error
	Status(ctx context.Context) StatusReport
}

// TriggerNode is an optional capability for plugins that emit events (WebSocket, pollers, webhooks).
type TriggerNode interface {
	Start(ctx context.Context, emit EmitFunc) error
	Stop(ctx context.Context) error
}

// ActionNode is an optional capability for plugins that execute named node actions.
type ActionNode interface {
	Execute(ctx context.Context, action string, in NodeInput) (NodeOutput, error)
}

// CommandHandler is an optional capability for plugins exposing HTTP/UI management commands.
type CommandHandler interface {
	HandleCommand(ctx context.Context, cmd string, params map[string]any) (any, error)
}
