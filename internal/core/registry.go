package core

import (
	"context"
	"fmt"
	"sync"
)

// CommandFunc is a standalone command handler bound to a plugin or core connector ID.
type CommandFunc func(ctx context.Context, cmd string, params map[string]any) (any, error)

// Registry manages registered plugins, manifests, and node execution routing.
type Registry struct {
	mu        sync.RWMutex
	order     []string
	plugins   map[string]Plugin
	manifests map[string]PluginManifest
	actions   map[string]actionBinding
	commands  map[string]CommandFunc
}

type actionBinding struct {
	pluginID string
	node     ActionNode
}

// NewRegistry creates an empty plugin and node registry.
func NewRegistry() *Registry {
	return &Registry{
		plugins:   make(map[string]Plugin),
		manifests: make(map[string]PluginManifest),
		actions:   make(map[string]actionBinding),
		commands:  make(map[string]CommandFunc),
	}
}

// Register adds a live Plugin implementation and indexes its manifest and actions.
func (r *Registry) Register(p Plugin) error {
	if p == nil {
		return fmt.Errorf("cannot register nil plugin")
	}
	m := p.Manifest()
	if m.ID == "" {
		return fmt.Errorf("plugin manifest id is required")
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if _, exists := r.manifests[m.ID]; exists {
		return fmt.Errorf("plugin %q already registered", m.ID)
	}

	r.order = append(r.order, m.ID)
	r.plugins[m.ID] = p
	r.manifests[m.ID] = cloneManifest(m)

	if actNode, ok := p.(ActionNode); ok {
		for _, act := range m.Executes {
			if act.Name != "" {
				r.actions[act.Name] = actionBinding{pluginID: m.ID, node: actNode}
			}
		}
	}
	return nil
}

// RegisterManifest registers metadata for a connector/plugin whose runtime is still migrating.
func (r *Registry) RegisterManifest(m PluginManifest) error {
	if m.ID == "" {
		return fmt.Errorf("manifest id is required")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.manifests[m.ID]; exists {
		return fmt.Errorf("manifest %q already registered", m.ID)
	}
	r.order = append(r.order, m.ID)
	r.manifests[m.ID] = cloneManifest(m)
	return nil
}

// Get returns a registered plugin by ID.
func (r *Registry) Get(id string) (Plugin, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.plugins[id]
	return p, ok
}

// ListManifests returns all registered manifests in registration order.
func (r *Registry) ListManifests() []PluginManifest {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]PluginManifest, 0, len(r.order))
	for _, id := range r.order {
		out = append(out, cloneManifest(r.manifests[id]))
	}
	return out
}

// AllStatuses collects status reports from all live plugins.
func (r *Registry) AllStatuses(ctx context.Context) map[string]StatusReport {
	r.mu.RLock()
	snapshot := make(map[string]Plugin, len(r.plugins))
	for k, v := range r.plugins {
		snapshot[k] = v
	}
	r.mu.RUnlock()

	out := make(map[string]StatusReport, len(snapshot))
	for id, p := range snapshot {
		out[id] = p.Status(ctx)
	}
	return out
}

// ExecuteAction routes an action name to the owning ActionNode.
func (r *Registry) ExecuteAction(ctx context.Context, action string, in NodeInput) (NodeOutput, error) {
	r.mu.RLock()
	binding, ok := r.actions[action]
	r.mu.RUnlock()
	if !ok {
		return NodeOutput{}, fmt.Errorf("unknown action node %q", action)
	}
	return binding.node.Execute(ctx, action, in)
}

// RegisterCommand registers a lightweight command handler callback for a plugin or core connector ID.
func (r *Registry) RegisterCommand(pluginID string, fn CommandFunc) {
	if pluginID == "" || fn == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.commands[pluginID] = fn
}

// InvokeCommand dispatches a management command to a plugin implementing CommandHandler or a registered CommandFunc.
func (r *Registry) InvokeCommand(ctx context.Context, pluginID, cmd string, params map[string]any) (any, error) {
	r.mu.RLock()
	p := r.plugins[pluginID]
	cmdFn := r.commands[pluginID]
	r.mu.RUnlock()

	if p != nil {
		if handler, ok := p.(CommandHandler); ok {
			return handler.HandleCommand(ctx, cmd, params)
		}
	}
	if cmdFn != nil {
		return cmdFn(ctx, cmd, params)
	}
	if p == nil {
		return nil, fmt.Errorf("plugin %q not found", pluginID)
	}
	return nil, fmt.Errorf("plugin %q does not support commands", pluginID)
}

func cloneManifest(m PluginManifest) PluginManifest {
	cp := m
	cp.Triggers = append([]TriggerSpec(nil), m.Triggers...)
	if cp.Triggers == nil {
		cp.Triggers = []TriggerSpec{}
	}
	cp.Executes = append([]ActionSpec(nil), m.Executes...)
	if cp.Executes == nil {
		cp.Executes = []ActionSpec{}
	}
	if len(m.ConfigSchema) > 0 {
		cp.ConfigSchema = make([]ConfigField, len(m.ConfigSchema))
		for i, f := range m.ConfigSchema {
			cf := f
			if len(f.Options) > 0 {
				cf.Options = append([]ConfigOption(nil), f.Options...)
			}
			cp.ConfigSchema[i] = cf
		}
	}
	if len(m.Commands) > 0 {
		cp.Commands = make([]CommandSpec, len(m.Commands))
		for i, c := range m.Commands {
			cc := c
			if len(c.Payload) > 0 {
				cc.Payload = make(map[string]any, len(c.Payload))
				for k, v := range c.Payload {
					cc.Payload[k] = v
				}
			}
			cp.Commands[i] = cc
		}
	}
	return cp
}
