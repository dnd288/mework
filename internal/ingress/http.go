package ingress

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"

	"mework/internal/config"
	"mework/internal/core"
	"mework/internal/dashboard"
	"mework/internal/email"
	"mework/internal/engine"
	"mework/internal/eventbus"
	"mework/internal/mezonbot"
	"mework/internal/slackwatch"
)

type WebhookRequest struct {
	Source    string         `json:"source"`
	ClanID    string         `json:"clan_id,omitempty"`
	ChannelID string         `json:"channel_id"`
	MessageID string         `json:"message_id"`
	Pipeline  string         `json:"pipeline"`
	Data      map[string]any `json:"data"`
}

type WebhookResponse struct {
	Status         string `json:"status"`
	JobID          string `json:"job_id,omitempty"`
	IdempotencyKey string `json:"idempotency_key"`
	Message        string `json:"message"`
	CachedResult   string `json:"cached_result,omitempty"`
}

type Server struct {
	cfg             *config.Config
	dispatcher      *engine.Dispatcher
	store           *engine.Store
	mezonService    *mezonbot.Service
	emailIngestor   *email.Ingestor
	slackIngestor   *slackwatch.Ingestor
	registry        *core.Registry
	mux             *http.ServeMux
	dashboardStream dashboardStream

	mu               sync.Mutex
	startedAt        time.Time
	webhooksReceived int
	lastWebhookAt    time.Time
}

func NewServer(dispatcher *engine.Dispatcher, store *engine.Store) *Server {
	s := &Server{
		dispatcher: dispatcher,
		store:      store,
		mux:        http.NewServeMux(),
		startedAt:  time.Now(),
	}
	s.registerRoutes()
	return s
}

func (s *Server) WithMezonService(cfg *config.Config, ms *mezonbot.Service) *Server {
	s.cfg = cfg
	s.mezonService = ms
	s.registerCoreCommands()
	return s
}

func (s *Server) WithEmailIngestor(ing *email.Ingestor) *Server {
	s.emailIngestor = ing
	return s
}

func (s *Server) WithSlackIngestor(ing *slackwatch.Ingestor) *Server {
	s.slackIngestor = ing
	return s
}

func (s *Server) WithRegistry(reg *core.Registry) *Server {
	s.registry = reg
	s.registerCoreCommands()
	return s
}

func (s *Server) registerCoreCommands() {
	if s.registry == nil {
		return
	}
	reconnectFn := func(_ context.Context, cmd string, _ map[string]any) (any, error) {
		if cmd != "reconnect" {
			return nil, fmt.Errorf("unknown command %q", cmd)
		}
		if s.mezonService == nil {
			return nil, fmt.Errorf("mezon service not initialized")
		}
		s.mezonService.Reconnect()
		return map[string]any{"status": "reconnecting", "mezon": s.mezonService.Status()}, nil
	}
	s.registry.RegisterCommand("mezon_shadow_bot", reconnectFn)
	s.registry.RegisterCommand("mezon_bot", reconnectFn)
	s.registry.RegisterCommand("mezon_cli", func(ctx context.Context, cmd string, _ map[string]any) (any, error) {
		outStr, err := s.runMezonCLICommand(ctx, cmd)
		if err != nil {
			return map[string]any{"output": outStr}, err
		}
		return map[string]any{"status": "ok", "output": outStr}, nil
	})
}

func (s *Server) Handler() http.Handler {
	return s.mux
}

func (s *Server) registerRoutes() {
	dashboard.RegisterRoutes(s.mux)
	s.mux.HandleFunc("GET /health", s.handleHealth)
	s.mux.HandleFunc("GET /api/v1/version", s.handleVersion)
	s.mux.HandleFunc("GET /api/v1/catalog", s.handleCatalog)
	s.mux.HandleFunc("GET /api/v1/dashboard/state", s.handleDashboardState)
	s.mux.HandleFunc("GET /api/v1/dashboard/stream", s.handleDashboardStream)
	s.mux.HandleFunc("GET /api/v1/dashboard/runs/{run_id}", s.handleDashboardRunDetail)
	s.mux.HandleFunc("PUT /api/v1/dashboard/config", s.handleUpdateDashboardConfig)
	s.mux.HandleFunc("PUT /api/v1/events/rules", s.handleUpdateEventRule)
	s.mux.HandleFunc("POST /api/v1/plugins/{id}/commands/{command}", s.handlePluginCommand)
	s.mux.HandleFunc("POST /api/v1/ingestors/reconnect", s.handleReconnectIngestors)
	s.mux.HandleFunc("POST /api/v1/ingestors/mezon-cli/{action}", s.handleMezonCLIAction)
	s.mux.HandleFunc("POST /api/v1/webhook", s.handleWebhook)
	s.mux.HandleFunc("POST /api/v1/email/sync", s.handleEmailSync)
	s.mux.HandleFunc("POST /api/v1/slack/sync", s.handleSlackSync)
	s.mux.HandleFunc("GET /api/v1/approvals", s.handleListApprovals)
	s.mux.HandleFunc("POST /api/v1/approvals/test-dm", s.handleTestApprovalDM)
	s.mux.HandleFunc("PUT /api/v1/approvals/{job_id}/draft", s.handleUpdateApprovalDraft)
	s.mux.HandleFunc("POST /api/v1/approvals/{job_id}/actions/{action}", s.handleApprovalAction)
	s.mux.HandleFunc("POST /api/v1/approvals/{job_id}/approve", s.handleApproveJob)
	s.mux.HandleFunc("POST /api/v1/approvals/{job_id}/archive", s.handleArchiveJob)
	s.mux.HandleFunc("POST /api/v1/approvals/{job_id}/spam", s.handleMarkSpamJob)
	s.mux.HandleFunc("POST /api/v1/approvals/{job_id}/rework", s.handleReworkJob)
	s.mux.HandleFunc("POST /api/v1/approvals/{job_id}/dismiss", s.handleDismissJob)
}

func (s *Server) handleVersion(w http.ResponseWriter, _ *http.Request) {
	info := core.CurrentVersionInfo()
	writeJSON(w, http.StatusOK, map[string]any{
		"status":             "ok",
		"core_version":       info.CoreVersion,
		"plugin_api_version": info.PluginAPIVersion,
		"commit":             info.Commit,
		"build_date":         info.BuildDate,
		"go_version":         info.GoVersion,
	})
}

func (s *Server) handleCatalog(w http.ResponseWriter, _ *http.Request) {
	var manifests []core.PluginManifest
	if s.registry != nil {
		manifests = s.registry.ListManifests()
	}
	if len(manifests) == 0 {
		manifests = core.BuiltinManifests()
	}
	info := core.CurrentVersionInfo()
	writeJSON(w, http.StatusOK, map[string]any{
		"status":             "ok",
		"core_version":       info.CoreVersion,
		"plugin_api_version": info.PluginAPIVersion,
		"connectors":         manifests,
	})
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	activeJobs := s.dispatcher.ListActiveJobs()
	resp := map[string]any{
		"status":      "ok",
		"version":     core.CurrentVersionInfo(),
		"active_jobs": activeJobs,
		"count":       len(activeJobs),
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleWebhook(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.webhooksReceived++
	s.lastWebhookAt = time.Now()
	s.mu.Unlock()

	var req WebhookRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, WebhookResponse{
			Status:  "error",
			Message: fmt.Sprintf("invalid JSON payload: %v", err),
		})
		return
	}

	if req.Pipeline == "" {
		writeJSON(w, http.StatusBadRequest, WebhookResponse{
			Status:  "error",
			Message: "pipeline field is required",
		})
		return
	}

	project, _ := req.Data["project"].(string)
	repoPath, _ := req.Data["repo_path"].(string)
	if repoPath == "" && s.cfg != nil {
		if resolvedPath, resolvedProject, err := mezonbot.ResolveRepoPath(s.cfg, project, req.ChannelID); err == nil {
			repoPath = resolvedPath
			if project == "" {
				project = resolvedProject
			}
			if req.Data == nil {
				req.Data = make(map[string]any)
			}
			req.Data["repo_path"] = repoPath
			req.Data["project"] = project
		}
	}
	if project == "" {
		project = "default"
	}

	targetID := ""
	if pr, ok := req.Data["pr_number"]; ok {
		targetID = fmt.Sprintf("%v", pr)
	} else if req.MessageID != "" {
		targetID = req.MessageID
	} else {
		targetID = "latest"
	}

	idempotencyKey := fmt.Sprintf("%s:%s:%s", req.Pipeline, project, targetID)

	acquireState, cachedResult := s.store.TryAcquire(idempotencyKey)
	switch acquireState {
	case engine.AlreadyRunning:
		writeJSON(w, http.StatusOK, WebhookResponse{
			Status:         "skipped",
			IdempotencyKey: idempotencyKey,
			Message:        "task is already pending or running",
		})
		return
	case engine.CachedSuccess:
		writeJSON(w, http.StatusOK, WebhookResponse{
			Status:         "cached",
			IdempotencyKey: idempotencyKey,
			Message:        "task completed within TTL, returning cached result",
			CachedResult:   cachedResult,
		})
		return
	}

	jobID := fmt.Sprintf("%s-%d", req.Pipeline, time.Now().UnixNano())

	payload := make(map[string]any, len(req.Data)+4)
	for k, v := range req.Data {
		payload[k] = v
	}
	payload["source"] = req.Source
	if req.ClanID != "" {
		payload["clan_id"] = req.ClanID
	}
	payload["channel_id"] = req.ChannelID
	payload["message_id"] = req.MessageID

	corrID := eventbus.CorrelationIDForJob(req.Pipeline, payload)
	payload["correlation_id"] = corrID
	if _, hasFlow := payload["flow_type"]; !hasFlow {
		payload["flow_type"] = req.Pipeline
	}
	payload["job_id"] = jobID
	payload["context_state"] = "RUNNING_PROCESS"

	job := engine.Job{
		ID:             jobID,
		IdempotencyKey: idempotencyKey,
		PipelineName:   req.Pipeline,
		Payload:        payload,
		CreatedAt:      time.Now(),
	}

	if err := s.dispatcher.Submit(job); err != nil {
		s.store.MarkFailed(idempotencyKey, err.Error())
		writeJSON(w, http.StatusServiceUnavailable, WebhookResponse{
			Status:         "error",
			IdempotencyKey: idempotencyKey,
			Message:        fmt.Sprintf("submit job failed: %v", err),
		})
		return
	}

	source := orDefaultStr(req.Source, "webhook")
	topic := source + ".onReceived"
	ruleID := "rule_webhook_" + req.Pipeline
	action := "dispatcher.submit"
	summary := fmt.Sprintf("Event [%s] %s (%s) ➔ Queued %s", topic, req.Pipeline, targetID, project)
	eventbus.Default().Publish(topic, corrID, source, ruleID, action, summary, payload)

	writeJSON(w, http.StatusAccepted, WebhookResponse{
		Status:         "accepted",
		JobID:          jobID,
		IdempotencyKey: idempotencyKey,
		Message:        "job accepted for processing",
	})
}

func (s *Server) handleListApprovals(w http.ResponseWriter, r *http.Request) {
	if s.mezonService == nil {
		writeJSON(w, http.StatusOK, map[string]any{"approvals": []any{}})
		return
	}
	list := s.mezonService.Approvals().List()
	for _, rec := range list {
		mezonbot.EnrichApprovalRecord(rec, s.cfg)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"count":     len(list),
		"approvals": list,
	})
}

func (s *Server) handleTestApprovalDM(w http.ResponseWriter, r *http.Request) {
	if s.mezonService == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "error", "message": "mezon service not initialized"})
		return
	}
	var opts mezonbot.TestApprovalDMOptions
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&opts)
	}
	rec, err := s.mezonService.SendTestApprovalDM(&opts)
	mezonbot.EnrichApprovalRecord(rec, s.cfg)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"status": "error", "message": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":   "ok",
		"approval": rec,
	})
}

func approvalErrorStatus(err error, fallback int) int {
	if errors.Is(err, mezonbot.ErrApprovalConflict) {
		return http.StatusConflict
	}
	if errors.Is(err, mezonbot.ErrApprovalActionNotFound) {
		return http.StatusNotFound
	}
	return fallback
}

func (s *Server) handleApprovalAction(w http.ResponseWriter, r *http.Request) {
	if s.mezonService == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "error", "message": "mezon service not initialized"})
		return
	}
	jobID := r.PathValue("job_id")
	action := r.PathValue("action")
	rec, err := s.mezonService.RunApprovalAction(r.Context(), jobID, action)
	mezonbot.EnrichApprovalRecord(rec, s.cfg)
	if err != nil {
		writeJSON(w, approvalErrorStatus(err, http.StatusBadGateway), map[string]any{
			"status":  "error",
			"message": err.Error(),
			"record":  rec,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok",
		"action": action,
		"record": rec,
	})
}

func (s *Server) handlePluginCommand(w http.ResponseWriter, r *http.Request) {
	if s.registry == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "error", "message": "plugin registry not initialized"})
		return
	}
	pluginID := r.PathValue("id")
	cmd := r.PathValue("command")
	var params map[string]any
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&params)
	}
	res, err := s.registry.InvokeCommand(r.Context(), pluginID, cmd, params)
	if err != nil {
		status := http.StatusBadGateway
		if strings.Contains(err.Error(), "not found") || strings.Contains(err.Error(), "unknown") {
			status = http.StatusNotFound
		}
		writeJSON(w, status, map[string]any{
			"status":  "error",
			"message": err.Error(),
			"result":  res,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"plugin":  pluginID,
		"command": cmd,
		"result":  res,
	})
}

func (s *Server) handleApproveJob(w http.ResponseWriter, r *http.Request) {
	if s.mezonService == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "error", "message": "mezon service not initialized"})
		return
	}
	jobID := r.PathValue("job_id")
	rec, err := s.mezonService.ApproveJob(r.Context(), jobID)
	mezonbot.EnrichApprovalRecord(rec, s.cfg)
	if err != nil {
		writeJSON(w, approvalErrorStatus(err, http.StatusBadGateway), map[string]any{
			"status":  "error",
			"message": err.Error(),
			"record":  rec,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "approved",
		"record": rec,
	})
}

func (s *Server) handleReworkJob(w http.ResponseWriter, r *http.Request) {
	if s.mezonService == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "error", "message": "mezon service not initialized"})
		return
	}
	jobID := r.PathValue("job_id")
	rec, err := s.mezonService.ReworkJob(r.Context(), jobID)
	mezonbot.EnrichApprovalRecord(rec, s.cfg)
	if err != nil {
		writeJSON(w, approvalErrorStatus(err, http.StatusBadRequest), map[string]any{
			"status":  "error",
			"message": err.Error(),
			"record":  rec,
		})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"status": "reworked",
		"record": rec,
	})
}

func (s *Server) handleEmailSync(w http.ResponseWriter, r *http.Request) {
	if s.emailIngestor == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "error", "message": "email ingestor not initialized"})
		return
	}
	var req struct {
		Limit   int  `json:"limit"`
		NoCache bool `json:"no_cache"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	res, err := s.emailIngestor.SyncAndIngestWithOptions(r.Context(), req.Limit, req.NoCache)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"status":  "error",
			"message": err.Error(),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok",
		"result": res,
	})
}

func (s *Server) handleSlackSync(w http.ResponseWriter, r *http.Request) {
	if s.slackIngestor == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "error", "message": "slack ingestor not initialized"})
		return
	}
	var req struct {
		Limit           int  `json:"limit"`
		BaselineIfEmpty bool `json:"baseline_if_empty"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}
	res, err := s.slackIngestor.SyncNow(r.Context(), req.Limit, req.BaselineIfEmpty)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"status":  "error",
			"message": err.Error(),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok",
		"result": res,
	})
}

func (s *Server) handleArchiveJob(w http.ResponseWriter, r *http.Request) {
	if s.mezonService == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "error", "message": "mezon service not initialized"})
		return
	}
	jobID := r.PathValue("job_id")
	rec, err := s.mezonService.ArchiveJob(r.Context(), jobID)
	mezonbot.EnrichApprovalRecord(rec, s.cfg)
	if err != nil {
		writeJSON(w, approvalErrorStatus(err, http.StatusBadGateway), map[string]any{
			"status":  "error",
			"message": err.Error(),
			"record":  rec,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "archived",
		"record": rec,
	})
}

func (s *Server) handleMarkSpamJob(w http.ResponseWriter, r *http.Request) {
	if s.mezonService == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "error", "message": "mezon service not initialized"})
		return
	}
	jobID := r.PathValue("job_id")
	rec, err := s.mezonService.MarkSpamJob(r.Context(), jobID)
	mezonbot.EnrichApprovalRecord(rec, s.cfg)
	if err != nil {
		writeJSON(w, approvalErrorStatus(err, http.StatusBadGateway), map[string]any{
			"status":  "error",
			"message": err.Error(),
			"record":  rec,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "spam",
		"record": rec,
	})
}

func (s *Server) handleDismissJob(w http.ResponseWriter, r *http.Request) {
	if s.mezonService == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "error", "message": "mezon service not initialized"})
		return
	}
	jobID := r.PathValue("job_id")
	rec, err := s.mezonService.DismissJob(r.Context(), jobID)
	mezonbot.EnrichApprovalRecord(rec, s.cfg)
	if err != nil {
		writeJSON(w, approvalErrorStatus(err, http.StatusNotFound), map[string]any{
			"status":  "error",
			"message": err.Error(),
			"record":  rec,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "dismissed",
		"record": rec,
	})
}

func (s *Server) handleUpdateApprovalDraft(w http.ResponseWriter, r *http.Request) {
	if s.mezonService == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "error", "message": "mezon service not initialized"})
		return
	}
	jobID := r.PathValue("job_id")
	var req struct {
		Draft string `json:"draft"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"status": "error", "message": err.Error()})
		return
	}
	rec, err := s.mezonService.UpdateDraft(jobID, req.Draft)
	mezonbot.EnrichApprovalRecord(rec, s.cfg)
	if err != nil {
		writeJSON(w, approvalErrorStatus(err, http.StatusNotFound), map[string]any{"status": "error", "message": err.Error(), "record": rec})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "updated",
		"record": rec,
	})
}

func (s *Server) handleDashboardState(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.dashboardSnapshot(r.Context()))
}

func (s *Server) dashboardSnapshot(ctx context.Context) map[string]any {
	activeJobs := []engine.ActiveJobInfo{}
	pipelines := []string{}
	if s.dispatcher != nil {
		activeJobs = s.dispatcher.ListActiveJobs()
		pipelines = s.dispatcher.ListPipelines()
	}
	sort.Slice(activeJobs, func(i, j int) bool { return activeJobs[i].ID < activeJobs[j].ID })

	var approvals []*mezonbot.ApprovalRecord
	if s.mezonService != nil {
		approvals = s.mezonService.Approvals().List()
		for _, rec := range approvals {
			mezonbot.EnrichApprovalRecord(rec, s.cfg)
		}
	} else {
		approvals = []*mezonbot.ApprovalRecord{}
	}
	sort.Slice(approvals, func(i, j int) bool { return approvals[i].JobID < approvals[j].JobID })

	var runtimeCfg config.RuntimeSettings
	if s.cfg != nil {
		runtimeCfg = s.cfg.ExportRuntimeSettings()
	}

	mezonStatus := map[string]any{}
	if s.mezonService != nil {
		mezonStatus = s.mezonService.Status()
	}

	s.mu.Lock()
	whCount := s.webhooksReceived
	whLast := s.lastWebhookAt
	started := s.startedAt
	s.mu.Unlock()

	httpPort := "8080"
	if s.cfg != nil && s.cfg.HTTPPort != "" {
		httpPort = s.cfg.HTTPPort
	}
	webhookMetrics := map[string]any{
		"port":              httpPort,
		"webhooks_received": whCount,
		"started_at":        started.Format(time.RFC3339),
	}
	if !whLast.IsZero() {
		webhookMetrics["last_webhook_at"] = whLast.Format(time.RFC3339)
	}

	ingestors := s.buildStandardIngestors(ctx, mezonStatus, runtimeCfg, activeJobs, webhookMetrics)

	blazoOnline := false
	blazoRuns := []any{}
	if runtimeCfg.BlazoEnabled && runtimeCfg.BlazoEndpoint != "" {
		runs, ok := fetchBlazoRuns(ctx, runtimeCfg.BlazoEndpoint)
		blazoOnline = ok
		if runs != nil {
			blazoRuns = runs
		}
	}

	contexts := eventbus.Default().ListContexts()
	sort.Slice(contexts, func(i, j int) bool {
		if contexts[i].UpdatedAt.Equal(contexts[j].UpdatedAt) {
			return contexts[i].CorrelationID < contexts[j].CorrelationID
		}
		return contexts[i].UpdatedAt.After(contexts[j].UpdatedAt)
	})

	return map[string]any{
		"status":               "ok",
		"config":               runtimeCfg,
		"pipelines":            pipelines,
		"active_jobs":          activeJobs,
		"approvals":            approvals,
		"ingestors":            ingestors,
		"blazo_online":         blazoOnline,
		"blazo_runs":           blazoRuns,
		"event_rules":          eventbus.Default().ListRules(),
		"event_stream":         eventbus.Default().ListEvents(),
		"correlation_contexts": contexts,
	}
}

func (s *Server) buildStandardIngestors(
	ctx context.Context,
	mezonStatus map[string]any,
	runtimeCfg config.RuntimeSettings,
	activeJobs []engine.ActiveJobInfo,
	webhookMetrics map[string]any,
) map[string]any {
	ing := make(map[string]any)

	// 1. Core: Shadow Bot
	sbMap, _ := mezonStatus["shadow_bot"].(map[string]any)
	sbState := mapStr(sbMap, "state", "NO_CREDENTIALS")
	sbOnline := sbState == "CONNECTED" || sbState == "ONLINE" || sbState == "MCP_BRIDGE_ACTIVE"
	sbErr := mapStr(sbMap, "last_error", "")
	sbTone := "amber"
	if sbOnline {
		sbTone = "emerald"
	} else if sbErr != "" {
		sbTone = "rose"
	}
	ownerName := runtimeCfg.MezonOwnerUsername
	if prof, ok := sbMap["profile"].(map[string]any); ok {
		if u := mapStr(prof, "username", ""); u != "" {
			ownerName = u
		}
	}
	if ownerName == "" {
		ownerName = "owner"
	}
	ing["mezon_shadow_bot"] = map[string]any{
		"state":      sbState,
		"label":      sbState,
		"tone":       sbTone,
		"enabled":    runtimeCfg.ShadowBotEnabled,
		"online":     sbOnline,
		"warning":    !sbOnline && sbErr == "",
		"short_meta": fmt.Sprintf("@%s · %v tin", ownerName, sbMap["messages_seen"]),
		"last_error": sbErr,
		"metrics":    sbMap,
	}

	// 2. Core: Assistant Bot
	abMap, _ := mezonStatus["assistant_bot"].(map[string]any)
	abState := mapStr(abMap, "state", "NO_CREDENTIALS")
	abOnline := abState == "CONNECTED" || abState == "ONLINE" || abState == "REUSING_SHADOW"
	abLabel := abState
	if abState == "REUSING_SHADOW" {
		abLabel = "Shadow Shared"
	}
	abErr := mapStr(abMap, "last_error", "")
	abTone := "amber"
	if abOnline {
		abTone = "emerald"
	} else if abErr != "" {
		abTone = "rose"
	}
	ing["mezon_bot"] = map[string]any{
		"state":      abState,
		"label":      abLabel,
		"tone":       abTone,
		"enabled":    true,
		"online":     abOnline,
		"warning":    !abOnline && abErr == "",
		"short_meta": fmt.Sprintf("DMs đã gửi: %v", abMap["dms_sent"]),
		"last_error": abErr,
		"metrics":    abMap,
	}

	// 3. Core: Mezon CLI
	mcMap, _ := mezonStatus["mezon_cli"].(map[string]any)
	mcRunning, _ := mcMap["mcp_running"].(bool)
	mcState := mapStr(mcMap, "state", "BOT_REPLY_MODE")
	mcLabel := mcState
	mcTone := "amber"
	if mcRunning {
		mcLabel = "MCP Running"
		mcTone = "emerald"
	}
	ing["mezon_cli"] = map[string]any{
		"state":      mcState,
		"label":      mcLabel,
		"tone":       mcTone,
		"enabled":    true,
		"online":     mcRunning,
		"warning":    !mcRunning,
		"short_meta": fmt.Sprintf("Replies: %v · Clans: %v", mcMap["replies_sent"], mcMap["clans_count"]),
		"last_error": mapStr(mcMap, "last_error", ""),
		"metrics":    mcMap,
	}

	// 4. Core: Agent Runner
	agentBin := orDefaultStr(runtimeCfg.AgentBinary, "claude")
	ing["agent_runner"] = map[string]any{
		"state":      "READY",
		"label":      fmt.Sprintf("Ready (%s)", agentBin),
		"tone":       "emerald",
		"enabled":    true,
		"online":     true,
		"short_meta": fmt.Sprintf("Binary: %s · %d active", agentBin, len(activeJobs)),
		"metrics": map[string]any{
			"agent_bin":     agentBin,
			"active_jobs":   len(activeJobs),
			"blazo_enabled": runtimeCfg.BlazoEnabled,
			"blazo_url":     runtimeCfg.BlazoEndpoint,
		},
	}

	// 5. Core: Webhook
	whCount := webhookMetrics["webhooks_received"]
	whPort := webhookMetrics["port"]
	ing["webhook"] = map[string]any{
		"state":      "LISTENING",
		"label":      "LISTENING",
		"tone":       "emerald",
		"enabled":    true,
		"online":     true,
		"short_meta": fmt.Sprintf("Port :%v · %v events", whPort, whCount),
		"metrics":    webhookMetrics,
	}

	// 6. Optional Plugin: PR Review
	if s.cfg != nil && s.cfg.IsPluginEnabled("pr_review") {
		repoCount := len(s.cfg.RepoMap)
		chCount := len(s.cfg.ChannelRepoMap)
		ing["pr_review"] = map[string]any{
			"state":      "ACTIVE",
			"label":      "Ready",
			"tone":       "emerald",
			"enabled":    true,
			"online":     true,
			"short_meta": fmt.Sprintf("%d repo maps · %d channel maps", repoCount, chCount),
			"metrics": map[string]any{
				"github_username":   s.cfg.GitHubUsername,
				"repos_base_dir":    s.cfg.ReposBaseDir,
				"repo_map_count":    repoCount,
				"channel_map_count": chCount,
			},
		}
	}

	// 7. Optional Plugin: Email IMAP / SMTP
	if s.emailIngestor != nil {
		emMap := s.emailIngestor.LastSyncStatus()
		emEnabled, _ := emMap["enabled"].(bool)
		emErr := mapStr(emMap, "last_sync_error", "")
		emTone := "emerald"
		emLabel := "Polling (Go)"
		if !emEnabled {
			emTone = "amber"
			emLabel = "Paused"
		} else if emErr != "" {
			emTone = "rose"
			emLabel = "Error"
		}
		ing["email_smtp"] = map[string]any{
			"state":      emLabel,
			"label":      emLabel,
			"tone":       emTone,
			"enabled":    emEnabled,
			"online":     emEnabled && emErr == "",
			"warning":    !emEnabled,
			"short_meta": fmt.Sprintf("%s · %v cached", orDefaultStr(mapStr(emMap, "account_email", ""), "unconfigured"), emMap["cached_messages_count"]),
			"last_error": emErr,
			"metrics":    emMap,
		}
	}

	// 8. Optional Plugin: Slack Watcher
	if s.slackIngestor != nil {
		slMap := s.slackIngestor.Status()
		slEnabled, _ := slMap["enabled"].(bool)
		slState := mapStr(slMap, "state", "PAUSED")
		slErr := mapStr(slMap, "last_error", "")
		slOnline := slEnabled && (slState == "POLLING_ACTIVE" || slState == "SYNCING")
		slTone := "neutral"
		slLabel := "Paused"
		if slEnabled && slState != "PAUSED" {
			slLabel = slState
			if slOnline {
				slTone = "emerald"
			} else if slErr != "" {
				slTone = "rose"
			} else {
				slTone = "amber"
			}
		}
		ws := mapStr(slMap, "workspace_name", "")
		shortMeta := fmt.Sprintf("%v channels", slMap["channels_count"])
		if ws != "" {
			shortMeta = fmt.Sprintf("%s · %v ch", ws, slMap["channels_count"])
		}
		ing["slack_watcher"] = map[string]any{
			"state":      slState,
			"label":      slLabel,
			"tone":       slTone,
			"enabled":    slEnabled,
			"online":     slOnline,
			"warning":    slEnabled && !slOnline && slErr == "",
			"short_meta": shortMeta,
			"last_error": slErr,
			"metrics":    slMap,
		}
	}

	// 9. Any custom plugins registered via extensions/
	if s.registry != nil {
		for pid, rep := range s.registry.AllStatuses(ctx) {
			if _, exists := ing[pid]; !exists {
				ing[pid] = rep
			}
		}
	}

	return ing
}

func mapStr(m map[string]any, key, fallback string) string {
	if m == nil {
		return fallback
	}
	if s, ok := m[key].(string); ok && strings.TrimSpace(s) != "" {
		return s
	}
	return fallback
}

func (s *Server) handleUpdateEventRule(w http.ResponseWriter, r *http.Request) {
	var rule eventbus.EventRule
	if err := json.NewDecoder(r.Body).Decode(&rule); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"status": "error", "message": err.Error()})
		return
	}
	if !eventbus.Default().UpdateRule(rule) {
		writeJSON(w, http.StatusNotFound, map[string]any{"status": "error", "message": "rule not found"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok",
		"rules":  eventbus.Default().ListRules(),
	})
}

func orDefaultStr(v, def string) string {
	if strings.TrimSpace(v) != "" {
		return v
	}
	return def
}

func (s *Server) handleDashboardRunDetail(w http.ResponseWriter, r *http.Request) {
	runID := r.PathValue("run_id")
	if s.cfg == nil || s.cfg.BlazoEndpoint == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "error", "message": "blazo endpoint not configured"})
		return
	}
	endpoint := strings.TrimRight(s.cfg.BlazoEndpoint, "/") + "/api/runs/" + runID
	ctx, cancel := context.WithTimeout(r.Context(), 1200*time.Millisecond)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"status": "error", "message": err.Error()})
		return
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"status": "error", "message": err.Error()})
		return
	}
	defer resp.Body.Close()

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func (s *Server) handleUpdateDashboardConfig(w http.ResponseWriter, r *http.Request) {
	if s.cfg == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "error", "message": "config not initialized"})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"status": "error", "message": fmt.Sprintf("read body failed: %v", err)})
		return
	}
	rs, err := config.DecodeRuntimeSettings(body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"status": "error", "message": fmt.Sprintf("invalid JSON: %v", err)})
		return
	}
	if err := s.cfg.ApplyRuntimeSettings(rs, true); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"status": "error", "message": fmt.Sprintf("persist settings failed: %v", err)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok",
		"config": s.cfg.ExportRuntimeSettings(),
	})
}

func (s *Server) handleReconnectIngestors(w http.ResponseWriter, _ *http.Request) {
	if s.mezonService == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "error", "message": "mezon service not initialized"})
		return
	}
	s.mezonService.Reconnect()
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "reconnecting",
		"mezon":  s.mezonService.Status(),
	})
}

func (s *Server) runMezonCLICommand(parentCtx context.Context, action string) (string, error) {
	cliBin := "mezon"
	if s.cfg != nil && s.cfg.MezonCLIBin != "" {
		cliBin = s.cfg.MezonCLIBin
	}

	var args []string
	switch action {
	case "mcp-start":
		args = []string{"mcp", "start"}
	case "mcp-stop":
		args = []string{"mcp", "stop"}
	case "refresh":
		args = []string{"refresh"}
	default:
		return "", fmt.Errorf("unknown action %q", action)
	}

	ctx, cancel := context.WithTimeout(parentCtx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, cliBin, args...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func (s *Server) handleMezonCLIAction(w http.ResponseWriter, r *http.Request) {
	action := r.PathValue("action")
	outStr, err := s.runMezonCLICommand(r.Context(), action)
	if err != nil {
		status := http.StatusBadGateway
		if strings.Contains(err.Error(), "unknown action") {
			status = http.StatusBadRequest
		}
		writeJSON(w, status, map[string]any{"status": "error", "message": err.Error(), "output": outStr})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok",
		"output": outStr,
	})
}

func fetchBlazoRuns(parentCtx context.Context, blazoEndpoint string) ([]any, bool) {
	endpoint := strings.TrimRight(blazoEndpoint, "/") + "/api/runs"
	ctx, cancel := context.WithTimeout(parentCtx, 800*time.Millisecond)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return nil, false
	}

	var parsed struct {
		Runs []any `json:"runs"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return nil, true
	}
	return parsed.Runs, true
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}
