package config

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	DefaultPRReviewPrompt    = "/pr-review {{pr_url}}"
	DefaultPRCommandTemplate = `{{agent_bin}} -p "/pr-review {{pr_url}}"`
	DefaultPRReplyTemplate   = "PR này đã được review, kết quả:\n{{result}}"
	DefaultEmailTriagePrompt = "Bạn là trợ lý điều hành email cá nhân.\nHãy phân tích email quan trọng dưới đây và trả về kết quả theo đúng 2 phần có đánh dấu `===SUMMARY===` và `===DRAFT_REPLY===`."
)

var defaultBundledPlugins = []string{"pr_review", "email_smtp", "slack_watcher"}

type Config struct {
	mu sync.RWMutex

	HTTPPort        string
	WorkerPoolSize  int
	IdempotencyTTL  time.Duration
	AgentBinary     string
	AgentTimeout    time.Duration
	AgentStreamJSON bool
	WorktreeBaseDir string
	NotifierMode    string
	MezonWebhookURL string
	MezonSendCmd    string
	LogFilePath     string
	BlazoEnabled    bool
	BlazoEndpoint   string

	// Customizable AI Prompt Templates (editable on n8n canvas)
	PRReviewPrompt    string
	PRCommandTemplate string
	PRCheckInterval   time.Duration
	PRReplyTemplate   string
	EmailTriagePrompt string

	// Mezon Gateway settings
	MezonHost   string
	MezonPort   string
	MezonUseSSL bool

	// Bot 1: Shadow Bot (listens to incoming channel messages sent to the human user)
	ShadowBotEnabled    bool
	MezonShadowBotID    string
	MezonShadowBotToken string

	// Bot 2: Assistant / Notifier Bot (normal bot that sends summary DM + interactive Approve/Rework buttons)
	MezonBotID    string
	MezonBotToken string

	// Human owner & filtering
	MezonOwnerID          string
	MezonOwnerUsername    string
	GitHubUsername        string
	MezonRequireMention   bool
	MezonTargetClanID     string
	MezonChannelAllowlist []string

	// Local repository resolution
	ReposBaseDir   string
	RepoMap        map[string]string
	ChannelRepoMap map[string]string

	// Mezon Desktop CLI binary for sending approved replies as the real human user
	MezonCLIBin string

	// Email Ingestion & Native Go Classification settings
	EmailEnabled             bool
	EmailPollInterval        time.Duration
	EmailAccount             string
	EmailMailbox             string
	EmailClassifierProvider  string
	EmailFallbackToOpenAI    bool
	EmailInstructionsFile    string
	EmailRulesFile           string
	EmailApplyLabels         bool
	EmailAutoExecuteCleanup  bool
	EmailFixFolders          bool
	EmailNoCache             bool
	EmailImportantCategories []string
	EmailSeenFile            string
	EmailCacheFile           string
	EmailScanLimit           int
	EmailMinConfidence       float64
	EmailLLMBaseURL          string
	EmailLLMAPIKey           string
	EmailLLMModel            string
	EmailLLMBatchSize        int
	EmailLLMConcurrency      int
	JevBaseURL               string
	JevAPIKey                string
	JevModel                 string
	JevConcurrency           int
	JevTimeout               time.Duration

	// Slack Channel Watcher settings
	SlackEnabled           bool
	SlackToken             string
	SlackAPIBaseURL        string
	SlackChannelIDs        []string
	SlackPollInterval      time.Duration
	SlackRequireMention    bool
	SlackWatchUserID       string
	SlackKeywords          []string
	SlackIgnoreBotMessages bool
	SlackSeenFile          string

	// Persistent settings file for visual workflow canvas changes
	SettingsFile string

	// Dynamic plugin enablement & schema-driven per-plugin settings
	EnabledPlugins  []string
	PluginsExplicit bool
	PluginSettings  map[string]map[string]any

	onChange []func(*Config)
}

// IsPluginEnabled reports whether pluginID is active for this daemon instance.
// Zero-value Config structs (e.g. direct test literals without Load()) treat bundled plugins
// as enabled unless PluginsExplicit is true.
func (c *Config) IsPluginEnabled(pluginID string) bool {
	if c == nil {
		return true
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if !c.PluginsExplicit && len(c.EnabledPlugins) == 0 {
		return true
	}
	target := strings.TrimSpace(pluginID)
	for _, id := range c.EnabledPlugins {
		if strings.EqualFold(strings.TrimSpace(id), target) {
			return true
		}
	}
	return false
}

// ListEnabledPlugins returns a copy of the configured enabled plugin IDs.
func (c *Config) ListEnabledPlugins() []string {
	if c == nil {
		return append([]string(nil), defaultBundledPlugins...)
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if !c.PluginsExplicit && len(c.EnabledPlugins) == 0 {
		return append([]string(nil), defaultBundledPlugins...)
	}
	out := make([]string, len(c.EnabledPlugins))
	copy(out, c.EnabledPlugins)
	return out
}

// GetPluginSettings returns a thread-safe deep copy of raw settings stored for pluginID.
func (c *Config) GetPluginSettings(pluginID string) map[string]any {
	c.mu.RLock()
	defer c.mu.RUnlock()
	src := c.PluginSettings[pluginID]
	if len(src) == 0 {
		return map[string]any{}
	}
	out := make(map[string]any, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

// OnChange registers a listener invoked after ApplyRuntimeSettings updates config.
func (c *Config) OnChange(fn func(*Config)) {
	if fn == nil {
		return
	}
	c.mu.Lock()
	c.onChange = append(c.onChange, fn)
	c.mu.Unlock()
}

// BlazoSettings returns a thread-safe snapshot of Blazo telemetry settings.
func (c *Config) GetBlazoSettings() (endpoint string, enabled bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.BlazoEndpoint, c.BlazoEnabled
}

// AgentSettings provides a thread-safe snapshot of coding agent execution settings.
type AgentSettings struct {
	Binary            string
	Timeout           time.Duration
	StreamJSON        bool
	WorktreeBaseDir   string
	PRReviewPrompt    string
	PRCommandTemplate string
	PRCheckInterval   time.Duration
	PRReplyTemplate   string
	EmailTriagePrompt string
}

func (c *Config) GetAgentSettings() AgentSettings {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return AgentSettings{
		Binary:            c.AgentBinary,
		Timeout:           c.AgentTimeout,
		StreamJSON:        c.AgentStreamJSON,
		WorktreeBaseDir:   c.WorktreeBaseDir,
		PRReviewPrompt:    c.PRReviewPrompt,
		PRCommandTemplate: c.PRCommandTemplate,
		PRCheckInterval:   c.PRCheckInterval,
		PRReplyTemplate:   c.PRReplyTemplate,
		EmailTriagePrompt: c.EmailTriagePrompt,
	}
}

// EmailSettings provides a thread-safe snapshot of email ingestor and native classifier configuration.
type EmailSettings struct {
	Enabled             bool
	PollInterval        time.Duration
	Account             string
	Mailbox             string
	ClassifierProvider  string
	FallbackToOpenAI    bool
	InstructionsFile    string
	RulesFile           string
	ApplyLabels         bool
	AutoExecuteCleanup  bool
	FixFolders          bool
	NoCache             bool
	ImportantCategories []string
	SeenFile            string
	CacheFile           string
	ScanLimit           int
	MinConfidence       float64
	LLMBaseURL          string
	LLMAPIKey           string
	LLMModel            string
	LLMBatchSize        int
	LLMConcurrency      int
	JevBaseURL          string
	JevAPIKey           string
	JevModel            string
	JevConcurrency      int
	JevTimeout          time.Duration
}

func (c *Config) GetEmailSettings() EmailSettings {
	c.mu.RLock()
	defer c.mu.RUnlock()
	cats := make([]string, len(c.EmailImportantCategories))
	copy(cats, c.EmailImportantCategories)
	return EmailSettings{
		Enabled:             c.EmailEnabled,
		PollInterval:        c.EmailPollInterval,
		Account:             c.EmailAccount,
		Mailbox:             c.EmailMailbox,
		ClassifierProvider:  c.EmailClassifierProvider,
		FallbackToOpenAI:    c.EmailFallbackToOpenAI,
		InstructionsFile:    c.EmailInstructionsFile,
		RulesFile:           c.EmailRulesFile,
		ApplyLabels:         c.EmailApplyLabels,
		AutoExecuteCleanup:  c.EmailAutoExecuteCleanup,
		FixFolders:          c.EmailFixFolders,
		NoCache:             c.EmailNoCache,
		ImportantCategories: cats,
		SeenFile:            c.EmailSeenFile,
		CacheFile:           c.EmailCacheFile,
		ScanLimit:           c.EmailScanLimit,
		MinConfidence:       c.EmailMinConfidence,
		LLMBaseURL:          c.EmailLLMBaseURL,
		LLMAPIKey:           c.EmailLLMAPIKey,
		LLMModel:            c.EmailLLMModel,
		LLMBatchSize:        c.EmailLLMBatchSize,
		LLMConcurrency:      c.EmailLLMConcurrency,
		JevBaseURL:          c.JevBaseURL,
		JevAPIKey:           c.JevAPIKey,
		JevModel:            c.JevModel,
		JevConcurrency:      c.JevConcurrency,
		JevTimeout:          c.JevTimeout,
	}
}

// MezonSettings provides a thread-safe snapshot of Mezon gateway and bot settings.
type MezonSettings struct {
	Host             string
	Port             string
	UseSSL           bool
	ShadowBotEnabled bool
	ShadowBotID      string
	ShadowBotToken   string
	BotID            string
	BotToken         string
	OwnerID          string
	OwnerUsername    string
	GitHubUsername   string
	RequireMention   bool
	TargetClanID     string
	ChannelAllowlist []string
	CLIBin           string
	SendCmd          string
}

func (c *Config) GetMezonSettings() MezonSettings {
	c.mu.RLock()
	defer c.mu.RUnlock()
	allow := make([]string, len(c.MezonChannelAllowlist))
	copy(allow, c.MezonChannelAllowlist)
	return MezonSettings{
		Host:             c.MezonHost,
		Port:             c.MezonPort,
		UseSSL:           c.MezonUseSSL,
		ShadowBotEnabled: c.ShadowBotEnabled,
		ShadowBotID:      c.MezonShadowBotID,
		ShadowBotToken:   c.MezonShadowBotToken,
		BotID:            c.MezonBotID,
		BotToken:         c.MezonBotToken,
		OwnerID:          c.MezonOwnerID,
		OwnerUsername:    c.MezonOwnerUsername,
		GitHubUsername:   c.GitHubUsername,
		RequireMention:   c.MezonRequireMention,
		TargetClanID:     c.MezonTargetClanID,
		ChannelAllowlist: allow,
		CLIBin:           c.MezonCLIBin,
		SendCmd:          c.MezonSendCmd,
	}
}

// SlackSettings provides a thread-safe snapshot of Slack channel watcher configuration.
type SlackSettings struct {
	Enabled           bool
	Token             string
	APIBaseURL        string
	ChannelIDs        []string
	PollInterval      time.Duration
	RequireMention    bool
	WatchUserID       string
	Keywords          []string
	IgnoreBotMessages bool
	SeenFile          string
	OwnerUsername     string
}

func (c *Config) GetSlackSettings() SlackSettings {
	c.mu.RLock()
	defer c.mu.RUnlock()

	channels := make([]string, len(c.SlackChannelIDs))
	copy(channels, c.SlackChannelIDs)
	keywords := make([]string, len(c.SlackKeywords))
	copy(keywords, c.SlackKeywords)

	return SlackSettings{
		Enabled:           c.SlackEnabled,
		Token:             c.SlackToken,
		APIBaseURL:        c.SlackAPIBaseURL,
		ChannelIDs:        channels,
		PollInterval:      c.SlackPollInterval,
		RequireMention:    c.SlackRequireMention,
		WatchUserID:       c.SlackWatchUserID,
		Keywords:          keywords,
		IgnoreBotMessages: c.SlackIgnoreBotMessages,
		SeenFile:          c.SlackSeenFile,
		OwnerUsername:     c.MezonOwnerUsername,
	}
}

// RuntimeSettings represents the JSON-serializable core configuration plus schema-driven
// per-plugin settings buckets (`plugins[plugin_id][field_key]`).
type RuntimeSettings struct {
	AgentBinary     string `json:"agent_bin"`
	AgentTimeout    string `json:"agent_timeout"`
	AgentStreamJSON bool   `json:"agent_stream_json"`
	WorktreeBaseDir string `json:"worktree_base_dir"`
	IdempotencyTTL  string `json:"idempotency_ttl"`

	EnabledPlugins        []string `json:"enabled_plugins,omitempty"`
	ShadowBotEnabled      bool     `json:"shadow_bot_enabled"`
	MezonHost             string   `json:"mezon_host"`
	MezonPort             string   `json:"mezon_port"`
	MezonUseSSL           bool     `json:"mezon_use_ssl"`
	MezonShadowBotID      string   `json:"mezon_shadow_bot_id"`
	MezonShadowBotToken   string   `json:"mezon_shadow_bot_token,omitempty"`
	MezonBotID            string   `json:"mezon_bot_id"`
	MezonBotToken         string   `json:"mezon_bot_token,omitempty"`
	MezonOwnerID          string   `json:"mezon_owner_id"`
	MezonOwnerUsername    string   `json:"mezon_owner_username"`
	MezonRequireMention   bool     `json:"mezon_require_mention"`
	MezonTargetClanID     string   `json:"mezon_target_clan_id"`
	MezonChannelAllowlist string   `json:"mezon_channel_allowlist"`
	MezonCLIBin           string   `json:"mezon_cli_bin"`
	MezonSendCmd          string   `json:"mezon_send_cmd"`

	BlazoEnabled  bool   `json:"blazo_enabled"`
	BlazoEndpoint string `json:"blazo_endpoint"`

	Plugins map[string]map[string]any `json:"plugins,omitempty"`

	hasEnabledPlugins bool
}

func Load() *Config {
	loadDotEnv()

	blazoEndpoint := getEnv("BLAZO_ENDPOINT", "")
	if blazoEndpoint == "" {
		blazoEndpoint = getEnv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://127.0.0.1:4318")
	}

	mezonHost := strings.TrimPrefix(strings.TrimPrefix(getEnv("MEZON_HOST", "gw.mezon.ai"), "https://"), "http://")
	mezonHost = strings.TrimSuffix(mezonHost, "/")
	mezonPort := getEnv("MEZON_PORT", "443")
	mezonUseSSL := getEnvBool("MEZON_USE_SSL", mezonPort == "443")

	enabledPlugins := append([]string(nil), defaultBundledPlugins...)
	pluginsExplicit := false
	if rawEnabled, ok := os.LookupEnv("ENABLED_PLUGINS"); ok {
		pluginsExplicit = true
		trimmed := strings.TrimSpace(rawEnabled)
		if trimmed == "" || strings.EqualFold(trimmed, "none") {
			enabledPlugins = []string{}
		} else {
			enabledPlugins = parseCSVList(trimmed)
		}
	}

	cfg := &Config{
		HTTPPort:          getEnv("HTTP_PORT", "8080"),
		WorkerPoolSize:    getEnvInt("WORKER_POOL_SIZE", 2),
		IdempotencyTTL:    getEnvDuration("IDEMPOTENCY_TTL", 10*time.Minute),
		AgentBinary:       getEnv("AGENT_BIN", "claude"),
		AgentTimeout:      getEnvDuration("AGENT_TIMEOUT", 15*time.Minute),
		AgentStreamJSON:   getEnvBool("AGENT_STREAM_JSON", true),
		WorktreeBaseDir:   getEnv("WORKTREE_BASE_DIR", "/tmp/assistant-worktrees"),
		NotifierMode:      getEnv("NOTIFIER_MODE", "console"),
		MezonWebhookURL:   getEnv("MEZON_WEBHOOK_URL", ""),
		MezonSendCmd:      getEnv("MEZON_SEND_CMD", ""),
		LogFilePath:       getEnv("LOG_FILE_PATH", ""),
		BlazoEnabled:      getEnvBool("BLAZO_ENABLED", true),
		BlazoEndpoint:     blazoEndpoint,
		PRReviewPrompt:    getEnv("PR_REVIEW_PROMPT", DefaultPRReviewPrompt),
		PRCommandTemplate: getEnv("PR_COMMAND_TEMPLATE", DefaultPRCommandTemplate),
		PRCheckInterval:   getEnvDuration("PR_CHECK_INTERVAL", 30*time.Second),
		PRReplyTemplate:   getEnv("PR_REPLY_TEMPLATE", DefaultPRReplyTemplate),
		EmailTriagePrompt: getEnv("EMAIL_TRIAGE_PROMPT", DefaultEmailTriagePrompt),

		MezonHost:           mezonHost,
		MezonPort:           mezonPort,
		MezonUseSSL:         mezonUseSSL,
		ShadowBotEnabled:    getEnvBool("SHADOW_BOT_ENABLED", true),
		MezonShadowBotID:    getEnv("MEZON_SHADOW_BOT_ID", ""),
		MezonShadowBotToken: getEnv("MEZON_SHADOW_BOT_TOKEN", ""),
		MezonBotID:          getEnv("MEZON_BOT_ID", ""),
		MezonBotToken:       getEnv("MEZON_BOT_TOKEN", ""),

		MezonOwnerID:          getEnv("MEZON_OWNER_ID", ""),
		MezonOwnerUsername:    strings.TrimPrefix(getEnv("MEZON_OWNER_USERNAME", ""), "@"),
		GitHubUsername:        strings.TrimPrefix(getEnv("GITHUB_USERNAME", ""), "@"),
		MezonRequireMention:   getEnvBool("MEZON_REQUIRE_MENTION", true),
		MezonTargetClanID:     getEnv("MEZON_TARGET_CLAN_ID", ""),
		MezonChannelAllowlist: parseCSVList(os.Getenv("MEZON_CHANNEL_ALLOWLIST")),

		ReposBaseDir:   getEnv("REPOS_BASE_DIR", defaultReposBaseDir()),
		RepoMap:        parseKVMap(getEnv("REPO_MAP", "")),
		ChannelRepoMap: parseKVMap(getEnv("CHANNEL_REPO_MAP", "")),

		MezonCLIBin: getEnv("MEZON_CLI_BIN", "mezon"),

		EmailEnabled:             getEnvBoolAny(true, "EMAIL_ENABLED"),
		EmailPollInterval:        getEnvDurationAny(5*time.Minute, "EMAIL_POLL_INTERVAL"),
		EmailAccount:             getEnvAny("", "EMAIL_ACCOUNT"),
		EmailMailbox:             getEnvAny("inbox", "EMAIL_MAILBOX"),
		EmailClassifierProvider:  getEnvAny("auto", "EMAIL_CLASSIFIER_PROVIDER"),
		EmailFallbackToOpenAI:    getEnvBoolAny(true, "EMAIL_FALLBACK_TO_OPENAI"),
		EmailInstructionsFile:    getEnvAny("email-instructions.md", "EMAIL_INSTRUCTIONS_FILE"),
		EmailRulesFile:           getEnvAny("email-rules.json", "EMAIL_RULES_FILE"),
		EmailApplyLabels:         getEnvBoolAny(true, "EMAIL_APPLY_LABELS"),
		EmailAutoExecuteCleanup:  getEnvBoolAny(true, "EMAIL_AUTO_EXECUTE_CLEANUP"),
		EmailFixFolders:          getEnvBoolAny(false, "EMAIL_FIX_FOLDERS"),
		EmailNoCache:             getEnvBoolAny(false, "EMAIL_NO_CACHE"),
		EmailImportantCategories: parseCSVList(getEnvAny("URGENT_CLIENT_WORK,BUSINESS_LEAD,HR_INTERNAL", "EMAIL_IMPORTANT_CATEGORIES")),
		EmailSeenFile:            getEnvAny(defaultCacheFile("email-seen.json"), "EMAIL_SEEN_FILE"),
		EmailCacheFile:           getEnvAny(defaultEmailCacheFile(), "EMAIL_CACHE_FILE"),
		EmailScanLimit:           getEnvIntAny(30, "EMAIL_SCAN_LIMIT"),
		EmailMinConfidence:       getEnvFloatAny(0.85, "EMAIL_MIN_CONFIDENCE"),
		EmailLLMBaseURL:          getEnvAny("", "EMAIL_LLM_BASE_URL", "OPENAI_BASE_URL"),
		EmailLLMAPIKey:           getEnvAny("", "EMAIL_LLM_API_KEY", "OPENAI_API_KEY"),
		EmailLLMModel:            getEnvAny("gpt-4o-mini", "EMAIL_LLM_MODEL", "OPENAI_MODEL"),
		EmailLLMBatchSize:        getEnvIntAny(20, "EMAIL_LLM_BATCH_SIZE"),
		EmailLLMConcurrency:      getEnvIntAny(3, "EMAIL_LLM_CONCURRENCY"),
		JevBaseURL:               getEnv("TYPESAFE_BASE_URL", "https://api.typesafe.ai"),
		JevAPIKey:                strings.TrimSpace(os.Getenv("TYPESAFE_API_KEY")),
		JevModel:                 getEnv("TYPESAFE_MODEL", "jev-latest"),
		JevConcurrency:           getEnvInt("TYPESAFE_CONCURRENCY", 5),
		JevTimeout:               time.Duration(getEnvInt("TYPESAFE_TIMEOUT_SECONDS", 45)) * time.Second,

		SlackEnabled:           getEnvBool("SLACK_ENABLED", false),
		SlackToken:             strings.TrimSpace(getEnv("SLACK_TOKEN", "")),
		SlackAPIBaseURL:        strings.TrimRight(strings.TrimSpace(getEnv("SLACK_API_BASE_URL", "https://slack.com/api")), "/"),
		SlackChannelIDs:        parseCSVList(os.Getenv("SLACK_CHANNEL_IDS")),
		SlackPollInterval:      getEnvDuration("SLACK_POLL_INTERVAL", 30*time.Second),
		SlackRequireMention:    getEnvBool("SLACK_REQUIRE_MENTION", false),
		SlackWatchUserID:       strings.TrimSpace(getEnv("SLACK_WATCH_USER_ID", "")),
		SlackKeywords:          parseCSVList(os.Getenv("SLACK_KEYWORDS")),
		SlackIgnoreBotMessages: getEnvBool("SLACK_IGNORE_BOT_MESSAGES", true),
		SlackSeenFile:          getEnv("SLACK_SEEN_FILE", defaultCacheFile("slack-seen.json")),

		SettingsFile:    getEnv("WORKFLOW_SETTINGS_FILE", "workflow-settings.json"),
		EnabledPlugins:  enabledPlugins,
		PluginsExplicit: pluginsExplicit,
		PluginSettings:  make(map[string]map[string]any),
	}

	// Auto-detect MezonOwnerID from local `mezon status` if not explicitly set
	if cfg.MezonOwnerID == "" {
		cfg.MezonOwnerID = detectMezonUserID(cfg.MezonCLIBin)
	}
	// Auto-detect active Email account from ~/.config/mework/email-accounts.json only if email plugin is enabled
	if cfg.IsPluginEnabled("email_smtp") && cfg.EmailAccount == "" {
		cfg.EmailAccount = detectEmailActiveAccount()
	}

	if cfg.SettingsFile != "" {
		if data, err := os.ReadFile(cfg.SettingsFile); err == nil {
			if rs, decErr := DecodeRuntimeSettings(data); decErr == nil {
				_ = cfg.ApplyRuntimeSettings(rs, false)
			}
		}
	}

	return cfg
}

func (c *Config) isPluginEnabledLocked(pluginID string) bool {
	if !c.PluginsExplicit && len(c.EnabledPlugins) == 0 {
		return true
	}
	for _, id := range c.EnabledPlugins {
		if strings.EqualFold(strings.TrimSpace(id), strings.TrimSpace(pluginID)) {
			return true
		}
	}
	return false
}

func (c *Config) ExportRuntimeSettings() RuntimeSettings {
	c.mu.RLock()
	defer c.mu.RUnlock()

	pluginsOut := make(map[string]map[string]any)
	for pid, vals := range c.PluginSettings {
		cp := make(map[string]any, len(vals))
		for k, v := range vals {
			if isSecretKey(k) {
				if s, ok := v.(string); ok {
					cp[k] = maskToken(s)
					continue
				}
			}
			cp[k] = v
		}
		pluginsOut[pid] = cp
	}

	if c.isPluginEnabledLocked("pr_review") {
		prBucket := cloneStringAnyMap(pluginsOut["pr_review"])
		prBucket["pr_review_prompt"] = c.PRReviewPrompt
		prBucket["pr_command_template"] = c.PRCommandTemplate
		prBucket["pr_check_interval"] = c.PRCheckInterval.String()
		prBucket["pr_reply_template"] = c.PRReplyTemplate
		prBucket["github_username"] = c.GitHubUsername
		prBucket["repos_base_dir"] = c.ReposBaseDir
		prBucket["repo_map"] = formatKVMap(c.RepoMap)
		prBucket["channel_repo_map"] = formatKVMap(c.ChannelRepoMap)
		pluginsOut["pr_review"] = prBucket
	}

	if c.isPluginEnabledLocked("email_smtp") {
		emailBucket := cloneStringAnyMap(pluginsOut["email_smtp"])
		emailBucket["email_enabled"] = c.EmailEnabled
		emailBucket["email_poll_interval"] = c.EmailPollInterval.String()
		emailBucket["email_account"] = c.EmailAccount
		emailBucket["email_mailbox"] = c.EmailMailbox
		emailBucket["email_classifier_provider"] = c.EmailClassifierProvider
		emailBucket["email_fallback_to_openai"] = c.EmailFallbackToOpenAI
		emailBucket["email_instructions_file"] = c.EmailInstructionsFile
		emailBucket["email_rules_file"] = c.EmailRulesFile
		emailBucket["email_apply_labels"] = c.EmailApplyLabels
		emailBucket["email_auto_execute_cleanup"] = c.EmailAutoExecuteCleanup
		emailBucket["email_fix_folders"] = c.EmailFixFolders
		emailBucket["email_no_cache"] = c.EmailNoCache
		emailBucket["email_important_categories"] = strings.Join(c.EmailImportantCategories, ",")
		emailBucket["email_scan_limit"] = c.EmailScanLimit
		emailBucket["email_min_confidence"] = c.EmailMinConfidence
		emailBucket["email_llm_base_url"] = c.EmailLLMBaseURL
		emailBucket["email_llm_model"] = c.EmailLLMModel
		emailBucket["email_llm_batch_size"] = c.EmailLLMBatchSize
		emailBucket["email_llm_concurrency"] = c.EmailLLMConcurrency
		emailBucket["email_triage_prompt"] = c.EmailTriagePrompt
		pluginsOut["email_smtp"] = emailBucket
	}

	if c.isPluginEnabledLocked("slack_watcher") {
		slackBucket := cloneStringAnyMap(pluginsOut["slack_watcher"])
		slackBucket["slack_enabled"] = c.SlackEnabled
		slackBucket["slack_token"] = maskToken(c.SlackToken)
		slackBucket["slack_api_base_url"] = c.SlackAPIBaseURL
		slackBucket["slack_channel_ids"] = strings.Join(c.SlackChannelIDs, ",")
		slackBucket["slack_poll_interval"] = c.SlackPollInterval.String()
		slackBucket["slack_require_mention"] = c.SlackRequireMention
		slackBucket["slack_watch_user_id"] = c.SlackWatchUserID
		slackBucket["slack_keywords"] = strings.Join(c.SlackKeywords, ",")
		slackBucket["slack_ignore_bot_messages"] = c.SlackIgnoreBotMessages
		pluginsOut["slack_watcher"] = slackBucket
	}

	enabledOut := append([]string(nil), c.EnabledPlugins...)
	if !c.PluginsExplicit && len(enabledOut) == 0 {
		enabledOut = append([]string(nil), defaultBundledPlugins...)
	}

	return RuntimeSettings{
		AgentBinary:           c.AgentBinary,
		AgentTimeout:          c.AgentTimeout.String(),
		AgentStreamJSON:       c.AgentStreamJSON,
		WorktreeBaseDir:       c.WorktreeBaseDir,
		IdempotencyTTL:        c.IdempotencyTTL.String(),
		EnabledPlugins:        enabledOut,
		ShadowBotEnabled:      c.ShadowBotEnabled,
		MezonHost:             c.MezonHost,
		MezonPort:             c.MezonPort,
		MezonUseSSL:           c.MezonUseSSL,
		MezonShadowBotID:      c.MezonShadowBotID,
		MezonShadowBotToken:   maskToken(c.MezonShadowBotToken),
		MezonBotID:            c.MezonBotID,
		MezonBotToken:         maskToken(c.MezonBotToken),
		MezonOwnerID:          c.MezonOwnerID,
		MezonOwnerUsername:    c.MezonOwnerUsername,
		MezonRequireMention:   c.MezonRequireMention,
		MezonTargetClanID:     c.MezonTargetClanID,
		MezonChannelAllowlist: strings.Join(c.MezonChannelAllowlist, ","),
		MezonCLIBin:           c.MezonCLIBin,
		MezonSendCmd:          c.MezonSendCmd,
		BlazoEnabled:          c.BlazoEnabled,
		BlazoEndpoint:         c.BlazoEndpoint,
		Plugins:               pluginsOut,
	}
}

func (c *Config) ApplyRuntimeSettings(rs RuntimeSettings, persist bool) error {
	listeners, err := c.applyRuntimeSettingsLocked(rs, persist)
	if err != nil {
		return err
	}
	for _, fn := range listeners {
		fn(c)
	}
	return nil
}

func (c *Config) applyRuntimeSettingsLocked(rs RuntimeSettings, persist bool) ([]func(*Config), error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.PluginSettings == nil {
		c.PluginSettings = make(map[string]map[string]any)
	}

	if strings.TrimSpace(rs.AgentBinary) != "" {
		c.AgentBinary = strings.TrimSpace(rs.AgentBinary)
	}
	if d, err := time.ParseDuration(strings.TrimSpace(rs.AgentTimeout)); err == nil && d > 0 {
		c.AgentTimeout = d
	}
	c.AgentStreamJSON = rs.AgentStreamJSON
	if strings.TrimSpace(rs.WorktreeBaseDir) != "" {
		c.WorktreeBaseDir = strings.TrimSpace(rs.WorktreeBaseDir)
	}
	if d, err := time.ParseDuration(strings.TrimSpace(rs.IdempotencyTTL)); err == nil && d > 0 {
		c.IdempotencyTTL = d
	}
	if rs.hasEnabledPlugins {
		c.PluginsExplicit = true
		c.EnabledPlugins = append([]string(nil), rs.EnabledPlugins...)
	} else if len(rs.EnabledPlugins) > 0 {
		c.PluginsExplicit = true
		c.EnabledPlugins = append([]string(nil), rs.EnabledPlugins...)
	}

	c.ShadowBotEnabled = rs.ShadowBotEnabled
	if strings.TrimSpace(rs.MezonHost) != "" {
		c.MezonHost = strings.TrimSpace(rs.MezonHost)
	}
	if strings.TrimSpace(rs.MezonPort) != "" {
		c.MezonPort = strings.TrimSpace(rs.MezonPort)
	}
	c.MezonUseSSL = rs.MezonUseSSL
	if strings.TrimSpace(rs.MezonShadowBotID) != "" {
		c.MezonShadowBotID = strings.TrimSpace(rs.MezonShadowBotID)
	}
	if tok := strings.TrimSpace(rs.MezonShadowBotToken); tok != "" && !strings.Contains(tok, "***") {
		c.MezonShadowBotToken = tok
	}
	if strings.TrimSpace(rs.MezonBotID) != "" {
		c.MezonBotID = strings.TrimSpace(rs.MezonBotID)
	}
	if tok := strings.TrimSpace(rs.MezonBotToken); tok != "" && !strings.Contains(tok, "***") {
		c.MezonBotToken = tok
	}
	c.MezonOwnerID = strings.TrimSpace(rs.MezonOwnerID)
	c.MezonOwnerUsername = strings.TrimPrefix(strings.TrimSpace(rs.MezonOwnerUsername), "@")
	c.MezonRequireMention = rs.MezonRequireMention
	if strings.TrimSpace(rs.MezonTargetClanID) != "" {
		c.MezonTargetClanID = strings.TrimSpace(rs.MezonTargetClanID)
	}
	c.MezonChannelAllowlist = parseCSVList(rs.MezonChannelAllowlist)

	if strings.TrimSpace(rs.MezonCLIBin) != "" {
		c.MezonCLIBin = strings.TrimSpace(rs.MezonCLIBin)
	}
	c.MezonSendCmd = strings.TrimSpace(rs.MezonSendCmd)

	c.BlazoEnabled = rs.BlazoEnabled
	if strings.TrimSpace(rs.BlazoEndpoint) != "" {
		c.BlazoEndpoint = strings.TrimSpace(rs.BlazoEndpoint)
	}

	// Merge dynamic plugin settings and synchronize typed bundled plugin fields
	for pid, incoming := range rs.Plugins {
		dest := cloneStringAnyMap(c.PluginSettings[pid])
		for k, v := range incoming {
			if isSecretKey(k) {
				if s, ok := v.(string); ok {
					trimmed := strings.TrimSpace(s)
					if trimmed == "" || strings.Contains(trimmed, "***") {
						continue
					}
					dest[k] = trimmed
					continue
				}
			}
			dest[k] = v
		}
		c.PluginSettings[pid] = dest
	}
	c.applyBundledPluginMapsLocked(rs.Plugins)

	if persist {
		savePath := c.SettingsFile
		if savePath == "" {
			savePath = "workflow-settings.json"
		}
		if dir := filepath.Dir(savePath); dir != "" && dir != "." {
			_ = os.MkdirAll(dir, 0755)
		}
		toSave := rs
		toSave.MezonTargetClanID = c.MezonTargetClanID
		persistSecrets := strings.EqualFold(os.Getenv("PERSIST_SECRETS_IN_SETTINGS"), "true")
		if persistSecrets {
			if c.MezonShadowBotToken != "" {
				toSave.MezonShadowBotToken = c.MezonShadowBotToken
			}
			if c.MezonBotToken != "" {
				toSave.MezonBotToken = c.MezonBotToken
			}
		} else {
			toSave.MezonShadowBotToken = ""
			toSave.MezonBotToken = ""
		}

		// Clean plugin secrets before writing JSON to disk unless explicitly allowed
		if len(toSave.Plugins) > 0 {
			cleanPlugins := make(map[string]map[string]any, len(toSave.Plugins))
			for pid, bucket := range toSave.Plugins {
				cleanBucket := make(map[string]any, len(bucket))
				for k, v := range bucket {
					if isSecretKey(k) {
						if persistSecrets {
							if pid == "slack_watcher" && k == "slack_token" && c.SlackToken != "" {
								cleanBucket[k] = c.SlackToken
								continue
							}
							if realVal, ok := c.PluginSettings[pid][k]; ok {
								cleanBucket[k] = realVal
							}
						}
						continue
					}
					cleanBucket[k] = v
				}
				cleanPlugins[pid] = cleanBucket
			}
			toSave.Plugins = cleanPlugins
		}

		if data, err := json.MarshalIndent(toSave, "", "  "); err == nil {
			if err := os.WriteFile(savePath, data, 0644); err != nil {
				return nil, err
			}
		}
	}
	listeners := make([]func(*Config), len(c.onChange))
	copy(listeners, c.onChange)
	return listeners, nil
}

func (c *Config) applyBundledPluginMapsLocked(plugins map[string]map[string]any) {
	if pr, ok := plugins["pr_review"]; ok {
		if v, ok := asNonEmptyStr(pr["pr_review_prompt"]); ok {
			c.PRReviewPrompt = v
		}
		if v, ok := asNonEmptyStr(pr["pr_command_template"]); ok {
			c.PRCommandTemplate = v
		}
		if d, ok := asPositiveDuration(pr["pr_check_interval"]); ok {
			c.PRCheckInterval = d
		}
		if v, ok := asNonEmptyStr(pr["pr_reply_template"]); ok {
			c.PRReplyTemplate = v
		}
		if v, exists := asStr(pr["github_username"]); exists {
			if u := strings.TrimPrefix(strings.TrimSpace(v), "@"); u != "" {
				c.GitHubUsername = u
			}
		}
		if v, ok := asNonEmptyStr(pr["repos_base_dir"]); ok {
			c.ReposBaseDir = v
		}
		if v, exists := asStr(pr["repo_map"]); exists {
			c.RepoMap = parseKVMap(v)
		}
		if v, exists := asStr(pr["channel_repo_map"]); exists {
			c.ChannelRepoMap = parseKVMap(v)
		}
	}

	if em, ok := plugins["email_smtp"]; ok {
		if b, exists := asBool(em["email_enabled"]); exists {
			c.EmailEnabled = b
		}
		if d, ok := asPositiveDuration(em["email_poll_interval"]); ok {
			c.EmailPollInterval = d
		}
		if v, ok := asNonEmptyStr(em["email_account"]); ok {
			c.EmailAccount = v
		}
		if v, ok := asNonEmptyStr(em["email_mailbox"]); ok {
			c.EmailMailbox = v
		}
		if v, ok := asNonEmptyStr(em["email_classifier_provider"]); ok {
			c.EmailClassifierProvider = v
		}
		if b, exists := asBool(em["email_fallback_to_openai"]); exists {
			c.EmailFallbackToOpenAI = b
		}
		if v, ok := asNonEmptyStr(em["email_instructions_file"]); ok {
			c.EmailInstructionsFile = v
		}
		if v, ok := asNonEmptyStr(em["email_rules_file"]); ok {
			c.EmailRulesFile = v
		}
		if b, exists := asBool(em["email_apply_labels"]); exists {
			c.EmailApplyLabels = b
		}
		if b, exists := asBool(em["email_auto_execute_cleanup"]); exists {
			c.EmailAutoExecuteCleanup = b
		}
		if b, exists := asBool(em["email_fix_folders"]); exists {
			c.EmailFixFolders = b
		}
		if b, exists := asBool(em["email_no_cache"]); exists {
			c.EmailNoCache = b
		}
		if v, ok := asNonEmptyStr(em["email_important_categories"]); ok {
			if cats := parseCSVList(v); len(cats) > 0 {
				c.EmailImportantCategories = cats
			}
		}
		if n, ok := asInt(em["email_scan_limit"]); ok && n > 0 {
			c.EmailScanLimit = n
		}
		if f, ok := asFloat(em["email_min_confidence"]); ok && f > 0 && f <= 1 {
			c.EmailMinConfidence = f
		}
		if v, ok := asNonEmptyStr(em["email_llm_base_url"]); ok {
			c.EmailLLMBaseURL = v
		}
		if v, ok := asNonEmptyStr(em["email_llm_model"]); ok {
			c.EmailLLMModel = v
		}
		if n, ok := asInt(em["email_llm_batch_size"]); ok && n > 0 {
			c.EmailLLMBatchSize = n
		}
		if n, ok := asInt(em["email_llm_concurrency"]); ok && n > 0 {
			c.EmailLLMConcurrency = n
		}
		if v, ok := asNonEmptyStr(em["email_triage_prompt"]); ok {
			c.EmailTriagePrompt = v
		}
	}

	if sl, ok := plugins["slack_watcher"]; ok {
		if b, exists := asBool(sl["slack_enabled"]); exists {
			c.SlackEnabled = b
		}
		if tok, exists := asStr(sl["slack_token"]); exists {
			trimmed := strings.TrimSpace(tok)
			if trimmed != "" && !strings.Contains(trimmed, "***") {
				c.SlackToken = trimmed
			}
		}
		if v, exists := asStr(sl["slack_api_base_url"]); exists {
			if apiBase := strings.TrimRight(strings.TrimSpace(v), "/"); apiBase != "" {
				c.SlackAPIBaseURL = apiBase
			}
		}
		if v, exists := asStr(sl["slack_channel_ids"]); exists {
			c.SlackChannelIDs = parseCSVList(v)
		}
		if d, ok := asPositiveDuration(sl["slack_poll_interval"]); ok {
			c.SlackPollInterval = d
		}
		if b, exists := asBool(sl["slack_require_mention"]); exists {
			c.SlackRequireMention = b
		}
		if v, exists := asStr(sl["slack_watch_user_id"]); exists {
			c.SlackWatchUserID = strings.TrimSpace(v)
		}
		if v, exists := asStr(sl["slack_keywords"]); exists {
			c.SlackKeywords = parseCSVList(v)
		}
		if b, exists := asBool(sl["slack_ignore_bot_messages"]); exists {
			c.SlackIgnoreBotMessages = b
		}
	}
}

func cloneStringAnyMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func isSecretKey(k string) bool {
	lk := strings.ToLower(k)
	return strings.Contains(lk, "token") || strings.Contains(lk, "secret") || strings.Contains(lk, "api_key") || strings.Contains(lk, "password")
}

func asStr(v any) (string, bool) {
	if s, ok := v.(string); ok {
		return s, true
	}
	return "", false
}

func asNonEmptyStr(v any) (string, bool) {
	if s, ok := v.(string); ok {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			return trimmed, true
		}
	}
	return "", false
}

func asBool(v any) (bool, bool) {
	if b, ok := v.(bool); ok {
		return b, true
	}
	if s, ok := v.(string); ok {
		if b, err := strconv.ParseBool(strings.TrimSpace(s)); err == nil {
			return b, true
		}
	}
	return false, false
}

func asInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	case string:
		if parsed, err := strconv.Atoi(strings.TrimSpace(n)); err == nil {
			return parsed, true
		}
	}
	return 0, false
}

func asFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case string:
		if parsed, err := strconv.ParseFloat(strings.TrimSpace(n), 64); err == nil {
			return parsed, true
		}
	}
	return 0, false
}

func asPositiveDuration(v any) (time.Duration, bool) {
	if s, ok := v.(string); ok {
		if d, err := time.ParseDuration(strings.TrimSpace(s)); err == nil && d > 0 {
			return d, true
		}
	}
	return 0, false
}

func formatKVMap(m map[string]string) string {
	if len(m) == 0 {
		return ""
	}
	parts := make([]string, 0, len(m))
	for k, v := range m {
		parts = append(parts, k+"="+v)
	}
	return strings.Join(parts, ",")
}

func maskToken(t string) string {
	t = strings.TrimSpace(t)
	if t == "" {
		return ""
	}
	if len(t) <= 6 {
		return "***"
	}
	return t[:3] + "***" + t[len(t)-3:]
}

// SendCmd builds the MEZON_SEND_CMD process. The template's two %s
// placeholders (channel ID, content) become the positional shell args "$1"
// and "$2", so untrusted content is never parsed as shell syntax. Quotes the
// user wrapped around a placeholder are dropped because "$N" is already quoted.
func SendCmd(ctx context.Context, tmpl, channelID, content string) *exec.Cmd {
	for _, q := range []string{`'%s'`, `"%s"`} {
		tmpl = strings.ReplaceAll(tmpl, q, "%s")
	}
	script := fmt.Sprintf(tmpl, `"$1"`, `"$2"`)
	return exec.CommandContext(ctx, "bash", "-c", script, "mezon-send", channelID, content)
}

func detectMezonUserID(cliBin string) string {
	if cliBin == "" {
		cliBin = "mezon"
	}
	out, err := exec.Command(cliBin, "status").Output()
	if err != nil {
		return ""
	}
	var parsed struct {
		UserID string `json:"user_id"`
	}
	if json.Unmarshal(out, &parsed) == nil {
		return strings.TrimSpace(parsed.UserID)
	}
	return ""
}

func defaultHomeDir() string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return home
	}
	return "."
}

func defaultReposBaseDir() string {
	return filepath.Join(defaultHomeDir(), "src")
}

func defaultCacheFile(name string) string {
	return filepath.Join(defaultHomeDir(), ".cache", "mework", name)
}

func detectEmailActiveAccount() string {
	home := defaultHomeDir()
	data, err := os.ReadFile(filepath.Join(home, ".config", "mework", "email-accounts.json"))
	if err != nil {
		return ""
	}
	var parsed struct {
		ActiveAccountID string `json:"activeAccountId"`
		Accounts        []struct {
			ID string `json:"id"`
		} `json:"accounts"`
	}
	if json.Unmarshal(data, &parsed) == nil {
		if parsed.ActiveAccountID != "" {
			return parsed.ActiveAccountID
		}
		if len(parsed.Accounts) > 0 {
			return parsed.Accounts[0].ID
		}
	}
	return ""
}

// DecodeRuntimeSettings unmarshals core RuntimeSettings + plugin buckets,
// automatically migrating legacy flat plugin keys (pr_*, email_*, slack_*, github_username, repo_*)
// into `plugins[plugin_id][key]` so existing workflow-settings.json files remain compatible.
func DecodeRuntimeSettings(data []byte) (RuntimeSettings, error) {
	var rs RuntimeSettings
	if err := json.Unmarshal(data, &rs); err != nil {
		return rs, err
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		return rs, err
	}
	if _, ok := raw["enabled_plugins"]; ok {
		rs.hasEnabledPlugins = true
	}
	if rs.Plugins == nil {
		rs.Plugins = make(map[string]map[string]any)
	}

	legacyBuckets := map[string][]string{
		"pr_review": {
			"pr_review_prompt", "pr_command_template", "pr_check_interval",
			"pr_reply_template", "github_username", "repos_base_dir", "repo_map", "channel_repo_map",
		},
		"email_smtp": {
			"email_enabled", "email_poll_interval", "email_account", "email_mailbox",
			"email_classifier_provider", "email_fallback_to_openai", "email_instructions_file",
			"email_rules_file", "email_apply_labels", "email_auto_execute_cleanup",
			"email_fix_folders", "email_no_cache", "email_important_categories",
			"email_scan_limit", "email_min_confidence", "email_llm_base_url",
			"email_llm_model", "email_llm_batch_size", "email_llm_concurrency",
			"email_triage_prompt",
		},
		"slack_watcher": {
			"slack_enabled", "slack_token", "slack_api_base_url", "slack_channel_ids",
			"slack_poll_interval", "slack_require_mention", "slack_watch_user_id",
			"slack_keywords", "slack_ignore_bot_messages",
		},
	}

	for pid, keys := range legacyBuckets {
		bucket := rs.Plugins[pid]
		for _, k := range keys {
			val, exists := raw[k]
			if !exists {
				continue
			}
			if bucket == nil {
				bucket = make(map[string]any)
			}
			if _, alreadySet := bucket[k]; !alreadySet {
				bucket[k] = val
			}
		}
		if len(bucket) > 0 {
			rs.Plugins[pid] = bucket
		}
	}

	return rs, nil
}

func decodeRuntimeSettings(data []byte) (RuntimeSettings, error) {
	return DecodeRuntimeSettings(data)
}

func defaultEmailCacheFile() string {
	return filepath.Join(defaultHomeDir(), ".cache", "mework", "classifier-cache.json")
}

func getEnvFloatAny(defaultVal float64, keys ...string) float64 {
	for _, key := range keys {
		if valStr := os.Getenv(key); valStr != "" {
			if val, err := strconv.ParseFloat(valStr, 64); err == nil {
				return val
			}
			return defaultVal
		}
	}
	return defaultVal
}

func parseCSVList(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func parseKVMap(raw string) map[string]string {
	out := make(map[string]string)
	if strings.TrimSpace(raw) == "" {
		return out
	}
	for _, pair := range strings.Split(raw, ",") {
		pair = strings.TrimSpace(pair)
		if pair == "" {
			continue
		}
		k, v, ok := strings.Cut(pair, "=")
		if !ok {
			k, v, ok = strings.Cut(pair, ":")
		}
		if ok {
			k = strings.TrimSpace(k)
			v = strings.TrimSpace(v)
			if k != "" && v != "" {
				out[k] = v
			}
		}
	}
	return out
}

func getEnvBool(key string, defaultVal bool) bool {
	valStr := os.Getenv(key)
	if valStr == "" {
		return defaultVal
	}
	val, err := strconv.ParseBool(valStr)
	if err != nil {
		return defaultVal
	}
	return val
}

func getEnvBoolAny(defaultVal bool, keys ...string) bool {
	for _, key := range keys {
		if valStr := os.Getenv(key); valStr != "" {
			if val, err := strconv.ParseBool(valStr); err == nil {
				return val
			}
			return defaultVal
		}
	}
	return defaultVal
}

func getEnv(key, defaultVal string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return defaultVal
}

func getEnvAny(defaultVal string, keys ...string) string {
	for _, key := range keys {
		if val := os.Getenv(key); val != "" {
			return val
		}
	}
	return defaultVal
}

func getEnvInt(key string, defaultVal int) int {
	valStr := os.Getenv(key)
	if valStr == "" {
		return defaultVal
	}
	val, err := strconv.Atoi(valStr)
	if err != nil {
		return defaultVal
	}
	return val
}

func getEnvIntAny(defaultVal int, keys ...string) int {
	for _, key := range keys {
		if valStr := os.Getenv(key); valStr != "" {
			if val, err := strconv.Atoi(valStr); err == nil {
				return val
			}
			return defaultVal
		}
	}
	return defaultVal
}

func getEnvDuration(key string, defaultVal time.Duration) time.Duration {
	valStr := os.Getenv(key)
	if valStr == "" {
		return defaultVal
	}
	dur, err := time.ParseDuration(valStr)
	if err != nil {
		return defaultVal
	}
	return dur
}

func getEnvDurationAny(defaultVal time.Duration, keys ...string) time.Duration {
	for _, key := range keys {
		if valStr := os.Getenv(key); valStr != "" {
			if dur, err := time.ParseDuration(valStr); err == nil {
				return dur
			}
			return defaultVal
		}
	}
	return defaultVal
}

func loadDotEnv() {
	home, _ := os.UserHomeDir()
	candidates := []string{
		os.Getenv("ASSISTANT_ENV_FILE"),
		".env",
	}
	if home != "" {
		candidates = append(candidates,
			filepath.Join(home, ".config", "mework", ".env"),
		)
	}
	seen := make(map[string]bool)
	for _, path := range candidates {
		path = strings.TrimSpace(path)
		if path == "" || seen[path] {
			continue
		}
		seen[path] = true
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		for _, rawLine := range strings.Split(string(data), "\n") {
			line := strings.TrimSpace(rawLine)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			line = strings.TrimPrefix(line, "export ")
			eq := strings.IndexByte(line, '=')
			if eq <= 0 {
				continue
			}
			key := strings.TrimSpace(line[:eq])
			if key == "" {
				continue
			}
			if _, exists := os.LookupEnv(key); exists {
				continue
			}
			val := strings.TrimSpace(line[eq+1:])
			if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
				val = val[1 : len(val)-1]
			}
			_ = os.Setenv(key, val)
		}
	}
}
