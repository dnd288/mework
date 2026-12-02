package core

import (
	"runtime"
	"strings"
)

const (
	// CoreVersion is the semantic version of the upstream Mework core.
	CoreVersion = "0.1.0"

	// PluginAPIVersion is the compatibility contract version for custom plugins under extensions/.
	PluginAPIVersion = "v1"
)

var (
	// BuildVersion may be overridden at link time via -ldflags "-X mework/internal/core.BuildVersion=...".
	BuildVersion = CoreVersion

	// CommitSHA may be injected at link time via -ldflags "-X mework/internal/core.CommitSHA=...".
	CommitSHA = "dev"

	// BuildDate may be injected at link time via -ldflags "-X mework/internal/core.BuildDate=...".
	BuildDate = ""
)

// VersionInfo describes the running daemon version and plugin compatibility contract.
type VersionInfo struct {
	CoreVersion      string `json:"core_version"`
	PluginAPIVersion string `json:"plugin_api_version"`
	Commit           string `json:"commit"`
	BuildDate        string `json:"build_date,omitempty"`
	GoVersion        string `json:"go_version"`
}

// CurrentVersionInfo returns the runtime version metadata for CLI flags, HTTP APIs, and startup logs.
func CurrentVersionInfo() VersionInfo {
	ver := strings.TrimSpace(BuildVersion)
	if ver == "" {
		ver = CoreVersion
	}
	commit := strings.TrimSpace(CommitSHA)
	if commit == "" {
		commit = "dev"
	}
	return VersionInfo{
		CoreVersion:      ver,
		PluginAPIVersion: PluginAPIVersion,
		Commit:           commit,
		BuildDate:        strings.TrimSpace(BuildDate),
		GoVersion:        runtime.Version(),
	}
}
