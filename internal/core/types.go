package core

import (
	"encoding/json"
	"time"
)

// PluginManifest describes a Mezon core node or extension plugin for runtime discovery and dashboard rendering.
type PluginManifest struct {
	ID           string        `json:"id"`
	Name         string        `json:"name"`
	Tier         string        `json:"tier,omitempty"`     // "core" | "plugin"
	Category     string        `json:"category"`           // "mezon_core", "trigger", "action", "hybrid"
	Icon         string        `json:"icon"`
	Subtitle     string        `json:"subtitle"`
	Description  string        `json:"description,omitempty"`
	Triggers     []TriggerSpec `json:"triggers"`
	Executes     []ActionSpec  `json:"executes"`
	ConfigSchema []ConfigField `json:"config_schema,omitempty"`
	Commands     []CommandSpec `json:"commands,omitempty"`
}

// TriggerSpec describes an event emitted by a plugin or Mezon core node.
type TriggerSpec struct {
	Name        string `json:"name"`
	Description string `json:"desc"`
	Params      string `json:"params,omitempty"`
}

// ActionSpec describes an executable action exposed by a plugin or Mezon core node.
type ActionSpec struct {
	Name        string `json:"name"`
	Description string `json:"desc"`
	Params      string `json:"params,omitempty"`
}

// ConfigOption defines a selectable value for "select" config fields.
type ConfigOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// ConfigField describes a configurable field on a plugin or Mezon core node.
// When populated, the dashboard renders a settings form automatically from this schema.
type ConfigField struct {
	Key         string         `json:"key"`
	Label       string         `json:"label"`
	Type        string         `json:"type"` // "string", "bool", "duration", "int", "float", "secret", "password", "textarea", "select", "csv"
	Required    bool           `json:"required,omitempty"`
	Secret      bool           `json:"secret,omitempty"`
	Default     any            `json:"default,omitempty"`
	Placeholder string         `json:"placeholder,omitempty"`
	Section     string         `json:"section,omitempty"`
	Options     []ConfigOption `json:"options,omitempty"`
	Description string         `json:"description,omitempty"`
}

// CommandSpec describes a management or sync command exposed by a connector or plugin.
type CommandSpec struct {
	ID          string         `json:"id"`
	Label       string         `json:"label"`
	Description string         `json:"description,omitempty"`
	Variant     string         `json:"variant,omitempty"` // "primary", "secondary", "danger"
	Payload     map[string]any `json:"payload,omitempty"`
	QuickAction bool           `json:"quick_action,omitempty"`
}

// StatusReport is the live runtime health snapshot reported by a plugin or core connector.
type StatusReport struct {
	State     string         `json:"state"`
	Label     string         `json:"label,omitempty"`
	Tone      string         `json:"tone,omitempty"` // "emerald", "blue", "amber", "rose", "violet", "neutral"
	Enabled   bool           `json:"enabled"`
	Online    bool           `json:"online"`
	Warning   bool           `json:"warning,omitempty"`
	ShortMeta string         `json:"short_meta,omitempty"`
	LastError string         `json:"last_error,omitempty"`
	Message   string         `json:"message,omitempty"`
	Metrics   map[string]any `json:"metrics,omitempty"`
	Details   map[string]any `json:"details,omitempty"`
	UpdatedAt time.Time      `json:"updated_at"`
}

// NodeInput is the normalized input passed to an ActionNode.
type NodeInput struct {
	CorrelationID string         `json:"correlation_id,omitempty"`
	JobID         string         `json:"job_id,omitempty"`
	Params        map[string]any `json:"params,omitempty"`
	Payload       map[string]any `json:"payload,omitempty"`
}

// NodeOutput is the normalized result returned by an ActionNode.
type NodeOutput struct {
	Data    map[string]any `json:"data,omitempty"`
	Summary string         `json:"summary,omitempty"`
	Raw     string         `json:"raw,omitempty"`
}

// Event is an internal bus message emitted by TriggerNodes.
type Event struct {
	Topic         string
	CorrelationID string
	Source        string
	MatchedRuleID string
	Action        string
	Summary       string
	Payload       map[string]any
}

// RawConfig wraps JSON plugin configuration.
type RawConfig = json.RawMessage
