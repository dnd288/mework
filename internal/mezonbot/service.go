package mezonbot

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	mezon "github.com/quangledang23/mezon-sdk-go"
	"github.com/quangledang23/mezon-sdk-go/api"
	"github.com/quangledang23/mezon-sdk-go/rtapi"

	"mework/internal/config"
	"mework/internal/email"
	"mework/internal/engine"
	"mework/internal/eventbus"
	"mework/internal/githubpr"
	"mework/internal/slackwatch"
	"mework/internal/telemetry"
)

// ActionHandler executes an approval lifecycle action (e.g., approve, rework, dismiss, archive, spam).
type ActionHandler func(ctx context.Context, jobID string) (*ApprovalRecord, error)

// ErrApprovalActionNotFound indicates an unregistered approval action.
var ErrApprovalActionNotFound = errors.New("approval action not found")

type Service struct {
	cfg            *config.Config
	dispatcher     *engine.Dispatcher
	store          *engine.Store
	approvals      *ApprovalStore
	emailIngestor  *email.Ingestor
	mailClient     email.MailboxClient
	slackIngestor  *slackwatch.Ingestor
	telemetry      *telemetry.Client
	actionHandlers map[string]ActionHandler

	mu              sync.RWMutex
	shadowClient    *mezon.MezonClient
	assistantClient *mezon.MezonClient

	// Shadow Bot telemetry
	shadowState          string
	shadowStartedAt      time.Time
	shadowClansJoined    int
	shadowChannelsJoined int
	shadowMessagesSeen   int
	shadowPRTriggers     int
	shadowMailCmds       int
	shadowLastMsgAt      time.Time
	shadowLastMsgPreview string
	shadowLastErr        string
	shadowProfile        map[string]any
	shadowClansList      []map[string]any

	// Assistant Bot telemetry
	assistantState          string
	assistantStartedAt      time.Time
	assistantDMsSent        int
	assistantButtonClicks   int
	assistantLastActivityAt time.Time
	assistantLastErr        string
	assistantProfile        map[string]any
	assistantClansList      []map[string]any

	// Mezon Desktop CLI telemetry
	cliRepliesSent    int
	cliLastReplyAt    time.Time
	cliLastErr        string
	cliCachedAt       time.Time
	cliStatusCache    map[string]any
	cliAccount        map[string]any
	cliClans          []map[string]any
	cliChannels       map[string]map[string]any
	seenMsgIDs        map[string]bool
	stopChan          chan struct{}

	prFetcher       githubpr.Fetcher
	ghLoginResolver githubpr.LoginResolver
	ghLogin         string
}

func NewService(cfg *config.Config, dispatcher *engine.Dispatcher, store *engine.Store, approvals *ApprovalStore) *Service {
	svc := &Service{
		cfg:               cfg,
		dispatcher:        dispatcher,
		store:             store,
		approvals:         approvals,
		telemetry:         telemetry.NewClient(cfg.BlazoEndpoint, cfg.BlazoEnabled),
		actionHandlers:    make(map[string]ActionHandler),
		shadowState:       "STOPPED",
		assistantState:    "STOPPED",
		cliChannels:       make(map[string]map[string]any),
		seenMsgIDs:        make(map[string]bool),
		stopChan:          make(chan struct{}),
		prFetcher:         githubpr.FetchPRMetadata,
		ghLoginResolver:   githubpr.ResolveAuthenticatedLogin,
	}
	svc.actionHandlers["approve"] = svc.ApproveJob
	svc.actionHandlers["rework"] = svc.ReworkJob
	svc.actionHandlers["dismiss"] = svc.DismissJob
	svc.loadSeenMsgIDs()
	return svc
}

// RegisterApprovalAction registers a named action handler (e.g. plugin-specific actions like "archive" or "spam").
func (s *Service) RegisterApprovalAction(actionID string, fn ActionHandler) {
	if actionID == "" || fn == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.actionHandlers == nil {
		s.actionHandlers = make(map[string]ActionHandler)
	}
	s.actionHandlers[actionID] = fn
}

// RunApprovalAction dispatches a registered approval action by name and enriches the returned record.
func (s *Service) RunApprovalAction(ctx context.Context, jobID, actionID string) (*ApprovalRecord, error) {
	s.mu.RLock()
	fn := s.actionHandlers[strings.TrimSpace(actionID)]
	s.mu.RUnlock()
	if fn == nil {
		return nil, fmt.Errorf("%w: %s", ErrApprovalActionNotFound, actionID)
	}
	rec, err := fn(ctx, jobID)
	EnrichApprovalRecord(rec, s.cfg)
	return rec, err
}

func (s *Service) resolveGitHubLogin(ctx context.Context) string {
	if s.cfg != nil {
		if u := strings.TrimPrefix(strings.TrimSpace(s.cfg.GitHubUsername), "@"); u != "" {
			return u
		}
	}
	s.mu.RLock()
	cached := s.ghLogin
	resolver := s.ghLoginResolver
	s.mu.RUnlock()
	if cached != "" {
		return cached
	}
	if resolver == nil {
		return ""
	}
	login, err := resolver(ctx)
	if err != nil {
		return ""
	}
	login = strings.TrimPrefix(strings.TrimSpace(login), "@")
	if login != "" {
		s.mu.Lock()
		if s.ghLogin == "" {
			s.ghLogin = login
		}
		cached = s.ghLogin
		s.mu.Unlock()
		return cached
	}
	return ""
}

func (s *Service) fetchGitHubPR(ctx context.Context, prURL string) (*githubpr.PRMetadata, error) {
	if s.prFetcher == nil || strings.TrimSpace(prURL) == "" {
		return nil, nil
	}
	return s.prFetcher(ctx, prURL)
}

func (s *Service) seenMsgsFilePath() string {
	if s.cfg == nil || s.cfg.MezonShadowBotID == "" {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "seen-msgs.json"
	}
	return filepath.Join(home, ".cache", "mework", "seen-msgs.json")
}

func (s *Service) loadSeenMsgIDs() {
	p := s.seenMsgsFilePath()
	if p == "" {
		return
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return
	}
	var ids []string
	if json.Unmarshal(data, &ids) == nil {
		for _, id := range ids {
			if id != "" {
				s.seenMsgIDs[id] = true
			}
		}
	}
}

func (s *Service) saveSeenMsgIDsLocked() {
	p := s.seenMsgsFilePath()
	if p == "" {
		return
	}
	ids := make([]string, 0, len(s.seenMsgIDs))
	for id := range s.seenMsgIDs {
		ids = append(ids, id)
	}
	_ = os.MkdirAll(filepath.Dir(p), 0755)
	if b, err := json.Marshal(ids); err == nil {
		_ = os.WriteFile(p, b, 0644)
	}
}

func (s *Service) WithEmailIngestor(ing *email.Ingestor) *Service {
	s.emailIngestor = ing
	return s
}

func (s *Service) WithMailClient(client email.MailboxClient) *Service {
	s.mailClient = client
	return s
}

func (s *Service) WithSlackIngestor(ing *slackwatch.Ingestor) *Service {
	s.slackIngestor = ing
	return s
}

func (s *Service) WithTelemetry(client *telemetry.Client) *Service {
	if client != nil {
		s.telemetry = client
	}
	return s
}

// NotifySlackMessage records an incoming Slack channel message in the ApprovalStore
// and sends an optional plain DM notice to the owner if Mezon Bot is connected.
func (s *Service) NotifySlackMessage(msg slackwatch.IncomingMessage) {
	rec := &ApprovalRecord{
		JobID:            msg.JobID,
		IdempotencyKey:   msg.CorrelationID,
		PipelineName:     "slack_message",
		Status:           ApprovalPending,
		ChannelID:        msg.ChannelID,
		ChannelLabel:     "#" + msg.ChannelName,
		MessageID:        msg.MessageTS,
		SenderID:         msg.SenderID,
		SenderName:       msg.SenderName,
		SlackThreadTS:    msg.ThreadTS,
		SlackMessageText: msg.Text,
		SlackPermalink:   msg.Permalink,
		Payload: map[string]any{
			"correlation_id":     msg.CorrelationID,
			"flow_type":          "slack_message",
			"channel_id":         msg.ChannelID,
			"channel_label":      "#" + msg.ChannelName,
			"message_id":         msg.MessageTS,
			"slack_thread_ts":    msg.ThreadTS,
			"sender_id":          msg.SenderID,
			"sender_name":        msg.SenderName,
			"slack_message_text": msg.Text,
			"slack_permalink":    msg.Permalink,
			"workspace_name":     msg.WorkspaceName,
		},
		CreatedAt: msg.Timestamp,
		UpdatedAt: time.Now(),
	}
	s.approvals.Save(rec)

	if s.assistantClient != nil && s.cfg != nil && s.cfg.MezonOwnerID != "" {
		notice := fmt.Sprintf("💬 [Slack #%s] %s:\n%s", msg.ChannelName, msg.SenderName, msg.Text)
		if msg.Permalink != "" {
			notice += "\n" + msg.Permalink
		}
		go s.sendPlainDMToOwner(notice)
	}
}

func (s *Service) Approvals() *ApprovalStore {
	return s.approvals
}

// Start connects the configured Mezon Shadow Bot (ingress) and Assistant Bot (egress + interactive buttons).
func (s *Service) Start() {
	useSSL := s.cfg.MezonUseSSL

	// 1. Start Bot 1: Shadow Bot (Ingress listener)
	if s.cfg.MezonShadowBotID != "" && s.cfg.MezonShadowBotToken != "" && !strings.Contains(s.cfg.MezonShadowBotToken, "***") {
		s.mu.Lock()
		s.shadowState = "CONNECTING"
		s.shadowStartedAt = time.Now()
		s.shadowLastErr = ""
		s.mu.Unlock()

		client, err := mezon.NewMezonClient(mezon.ClientConfig{
			BotID:     s.cfg.MezonShadowBotID,
			Token:     s.cfg.MezonShadowBotToken,
			Host:      s.cfg.MezonHost,
			Port:      s.cfg.MezonPort,
			UseSSL:    &useSSL,
			Transport: mezon.TransportWebSocket,
		})
		if err != nil {
			s.mu.Lock()
			s.shadowState = "ERROR"
			s.shadowLastErr = err.Error()
			s.mu.Unlock()
			log.Printf("[MezonShadowBot] Invalid config: %v", err)
		} else {
			s.shadowClient = client
			s.shadowClient.OnChannelMessage(s.handleIncomingChannelMessage)
			go func() {
				if err := s.shadowClient.Login(); err != nil {
					s.mu.Lock()
					s.shadowState = "ERROR"
					s.shadowLastErr = err.Error()
					s.mu.Unlock()
					log.Printf("[MezonShadowBot] Login failed: %v", err)
					return
				}
				clans, chs := s.joinAllClanChannels(s.shadowClient, "MezonShadowBot")
				prof, clList := s.fetchBotSessionAndClans(s.cfg.MezonShadowBotID, s.cfg.MezonShadowBotToken, s.shadowClient)
				s.mu.Lock()
				s.shadowState = "CONNECTED"
				s.shadowClansJoined = clans
				s.shadowChannelsJoined = chs
				s.shadowProfile = prof
				s.shadowClansList = clList
				if s.assistantState == "REUSING_SHADOW" {
					s.assistantProfile = prof
					s.assistantClansList = clList
				}
				s.mu.Unlock()
				log.Printf("[MezonShadowBot] Connected & listening for PR triggers and *mail commands (bot_id=%s)", s.cfg.MezonShadowBotID)
			}()
		}
	} else if isTCPPortOpen("127.0.0.1:3179") {
		s.mu.Lock()
		s.shadowStartedAt = time.Now()
		s.shadowState = "CONNECTED"
		s.shadowLastErr = ""
		s.mu.Unlock()
		log.Printf("[MezonShadowBot] Listening to allowlisted channels via Mezon Desktop MCP Sync (127.0.0.1:3179)")
	} else {
		s.mu.Lock()
		s.shadowState = "NO_CREDENTIALS"
		s.mu.Unlock()
		log.Printf("[MezonShadowBot] MEZON_SHADOW_BOT_ID/TOKEN not set — shadow socket listener disabled")
	}

	// 2. Start Bot 2: Assistant / Notifier Bot (Sends summary DM + handles Approve/Archive/Rework buttons)
	if s.cfg.MezonBotID != "" && s.cfg.MezonBotToken != "" {
		s.mu.Lock()
		s.assistantStartedAt = time.Now()
		s.assistantLastErr = ""
		s.mu.Unlock()

		if s.shadowClient != nil && s.cfg.MezonBotID == s.cfg.MezonShadowBotID {
			s.assistantClient = s.shadowClient
			s.assistantClient.On(mezon.EventMessageButtonClick, s.handleButtonClick)
			s.mu.Lock()
			s.assistantState = "REUSING_SHADOW"
			s.mu.Unlock()
			log.Printf("[MezonAssistantBot] Reusing shadow bot client for interactive notifications (bot_id=%s)", s.cfg.MezonBotID)
		} else {
			s.mu.Lock()
			s.assistantState = "CONNECTING"
			s.mu.Unlock()
			client, err := mezon.NewMezonClient(mezon.ClientConfig{
				BotID:     s.cfg.MezonBotID,
				Token:     s.cfg.MezonBotToken,
				Host:      s.cfg.MezonHost,
				Port:      s.cfg.MezonPort,
				UseSSL:    &useSSL,
				Transport: mezon.TransportWebSocket,
			})
			if err != nil {
				s.mu.Lock()
				s.assistantState = "ERROR"
				s.assistantLastErr = err.Error()
				s.mu.Unlock()
				log.Printf("[MezonAssistantBot] Invalid config: %v", err)
			} else {
				s.assistantClient = client
				s.assistantClient.On(mezon.EventMessageButtonClick, s.handleButtonClick)
				// Also listen to *mail commands sent directly to Bot 2 (or channel messages if Shadow Bot isn't set)
				s.assistantClient.OnChannelMessage(func(msg *mezon.ChannelMessage) {
					if s.shadowClient == nil {
						s.handleIncomingChannelMessage(msg)
						return
					}
					// Even when Shadow Bot is active, allow *mail command in DM with Bot 2
					if msg != nil && isMailSyncCommand(ExtractMessageText(msg)) {
						s.handleMailCommand(ExtractMessageText(msg))
					}
				})
				go func() {
					if err := s.assistantClient.Login(); err != nil {
						s.mu.Lock()
						s.assistantState = "ERROR"
						s.assistantLastErr = err.Error()
						s.mu.Unlock()
						log.Printf("[MezonAssistantBot] Login failed: %v", err)
						return
					}
					if s.shadowClient == nil {
						clans, chs := s.joinAllClanChannels(s.assistantClient, "MezonAssistantBot")
						s.mu.Lock()
						s.shadowClansJoined = clans
						s.shadowChannelsJoined = chs
						s.mu.Unlock()
					}
					prof, clList := s.fetchBotSessionAndClans(s.cfg.MezonBotID, s.cfg.MezonBotToken, s.assistantClient)
					s.mu.Lock()
					s.assistantState = "CONNECTED"
					s.assistantProfile = prof
					s.assistantClansList = clList
					s.mu.Unlock()
					log.Printf("[MezonAssistantBot] Connected & ready for DM summaries + interactive buttons (bot_id=%s)", s.cfg.MezonBotID)
				}()
			}
		}
	} else if s.shadowClient != nil {
		s.assistantClient = s.shadowClient
		s.assistantClient.On(mezon.EventMessageButtonClick, s.handleButtonClick)
		s.mu.Lock()
		s.assistantStartedAt = time.Now()
		s.assistantState = "REUSING_SHADOW"
		s.mu.Unlock()
		log.Printf("[MezonAssistantBot] MEZON_BOT_ID empty — reusing Shadow Bot client for DM summaries + interactive buttons (bot_id=%s)", s.cfg.MezonShadowBotID)
	} else {
		s.mu.Lock()
		s.assistantState = "NO_CREDENTIALS"
		s.mu.Unlock()
		log.Printf("[MezonAssistantBot] MEZON_BOT_ID/TOKEN not set — interactive DM bot disabled")
	}

	s.mu.Lock()
	stopCh := s.stopChan
	s.mu.Unlock()
	go s.runMCPChannelSyncLoop(stopCh)
	go s.runSocketKeepaliveLoop(stopCh)
}

func (s *Service) runSocketKeepaliveLoop(stopCh chan struct{}) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	var shadowDownSince time.Time
	var assistantDownSince time.Time

	for {
		select {
		case <-stopCh:
			return
		case <-ticker.C:
			s.mu.RLock()
			shadow := s.shadowClient
			assistant := s.assistantClient
			s.mu.RUnlock()

			if shadow != nil {
				sock := shadow.Socket()
				if sock != nil && sock.IsOpen() {
					shadowDownSince = time.Time{}
				} else if shadowDownSince.IsZero() {
					shadowDownSince = time.Now()
				} else if time.Since(shadowDownSince) >= 25*time.Second {
					log.Printf("[MezonShadowBot] Socket disconnected for %v — forcing fresh Login()", time.Since(shadowDownSince).Round(time.Second))
					shadow.Close()
					if err := shadow.Login(); err != nil {
						s.mu.Lock()
						s.shadowState = "ERROR"
						s.shadowLastErr = err.Error()
						s.mu.Unlock()
						log.Printf("[MezonShadowBot] Fresh Login() failed: %v", err)
					} else {
						clans, chs := s.joinAllClanChannels(shadow, "MezonShadowBot")
						clList := collectClientClans(shadow)
						s.mu.Lock()
						s.shadowState = "CONNECTED"
						s.shadowLastErr = ""
						s.shadowClansJoined = clans
						s.shadowChannelsJoined = chs
						s.shadowClansList = clList
						if s.assistantState == "REUSING_SHADOW" {
							s.assistantClansList = clList
						}
						s.mu.Unlock()
						log.Printf("[MezonShadowBot] Re-authenticated & reconnected cleanly")
					}
					shadowDownSince = time.Time{}
				}
			}

			if assistant != nil && assistant != shadow {
				sock := assistant.Socket()
				if sock != nil && sock.IsOpen() {
					assistantDownSince = time.Time{}
				} else if assistantDownSince.IsZero() {
					assistantDownSince = time.Now()
				} else if time.Since(assistantDownSince) >= 25*time.Second {
					log.Printf("[MezonAssistantBot] Socket disconnected for %v — forcing fresh Login()", time.Since(assistantDownSince).Round(time.Second))
					assistant.Close()
					if err := assistant.Login(); err != nil {
						s.mu.Lock()
						s.assistantState = "ERROR"
						s.assistantLastErr = err.Error()
						s.mu.Unlock()
						log.Printf("[MezonAssistantBot] Fresh Login() failed: %v", err)
					} else {
						if s.cfg.MezonOwnerID != "" {
							assistant.Users.Delete(s.cfg.MezonOwnerID)
						}
						s.mu.Lock()
						s.assistantState = "CONNECTED"
						s.assistantLastErr = ""
						s.mu.Unlock()
						log.Printf("[MezonAssistantBot] Re-authenticated & reconnected cleanly")
					}
					assistantDownSince = time.Time{}
				}
			}
		}
	}
}

func (s *Service) Stop() {
	s.mu.Lock()
	if s.stopChan != nil {
		close(s.stopChan)
		s.stopChan = make(chan struct{})
	}
	s.mu.Unlock()
	if s.shadowClient != nil {
		s.shadowClient.Close()
		s.shadowClient = nil
	}
	if s.assistantClient != nil && s.assistantClient != s.shadowClient {
		s.assistantClient.Close()
		s.assistantClient = nil
	}
}

func (s *Service) runMCPChannelSyncLoop(stopCh chan struct{}) {
	// Run a one-time startup catch-up after 5s, then fallback poll every 60s ONLY when WebSocket is disconnected.
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	initialCatchup := true
	for {
		select {
		case <-stopCh:
			return
		case <-timer.C:
			s.syncAllowlistedChannelsViaMCP(initialCatchup)
			initialCatchup = false
			timer.Reset(60 * time.Second)
		}
	}
}

func (s *Service) syncAllowlistedChannelsViaMCP(initialCatchup bool) {
	if !s.cfg.ShadowBotEnabled || len(s.cfg.MezonChannelAllowlist) == 0 {
		return
	}
	s.mu.RLock()
	wsConnected := s.shadowClient != nil && s.shadowState == "CONNECTED"
	s.mu.RUnlock()
	if wsConnected && !initialCatchup {
		// WebSocket is already receiving real-time messages; do not poll Desktop MCP
		return
	}
	if !isTCPPortOpen("127.0.0.1:3179") {
		return
	}
	cliBin := s.cfg.MezonCLIBin
	if cliBin == "" {
		cliBin = "mezon"
	}
	clanID := s.cfg.MezonTargetClanID
	if clanID == "" || clanID == "*" {
		s.mu.RLock()
		if len(s.cliClans) > 0 {
			clanID = fmt.Sprintf("%v", s.cliClans[0]["id"])
		}
		s.mu.RUnlock()
	}
	if clanID == "" || clanID == "*" {
		return
	}

	for _, chID := range s.cfg.MezonChannelAllowlist {
		if chID == "" {
			continue
		}
		argsJSON, _ := json.Marshal(map[string]any{
			"clan_id":    clanID,
			"channel_id": chID,
			"direction":  1,
			"limit":      8,
		})
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		out, err := exec.CommandContext(ctx, cliBin, "mcp", "call", "list_messages", "--args", string(argsJSON)).Output()
		cancel()
		if err != nil || len(out) == 0 {
			continue
		}
		type mcpMsgItem struct {
			ID         json.Number `json:"id"`
			Content    string      `json:"content"`
			SenderID   json.Number `json:"sender_id"`
			CreateTime int64       `json:"create_time"`
		}
		var items []mcpMsgItem
		dec := json.NewDecoder(bytes.NewReader(out))
		dec.UseNumber()
		if dec.Decode(&items) != nil || len(items) == 0 {
			continue
		}
		minTime := time.Now().Unix() - int64((12 * time.Hour).Seconds())
		// Process oldest-to-newest so conversational reply tracking works naturally
		for i := len(items) - 1; i >= 0; i-- {
			m := items[i]
			msgID := m.ID.String()
			senderID := m.SenderID.String()
			if msgID == "" || strings.TrimSpace(m.Content) == "" {
				continue
			}
			if m.CreateTime > 0 && m.CreateTime < minTime {
				continue
			}
			// Check seenMsgIDs BEFORE making any extra MCP calls
			s.mu.RLock()
			alreadySeen := s.seenMsgIDs[msgID]
			s.mu.RUnlock()
			if alreadySeen {
				continue
			}
			senderName := senderID
			rawContent, _ := json.Marshal(map[string]string{"t": m.Content})
			cm := &mezon.ChannelMessage{
				ClanID:      clanID,
				ChannelID:   chID,
				MessageID:   msgID,
				SenderID:    senderID,
				Username:    senderName,
				DisplayName: senderName,
				Content:     rawContent,
			}
			s.handleIncomingChannelMessage(cm)
		}
	}
}

// Reconnect stops any active Mezon bot connections and reconnects using the latest runtime config.
func (s *Service) Reconnect() {
	s.Stop()
	s.Start()
}

// Status returns detailed runtime telemetry for Shadow Bot, Assistant Bot, and Mezon Desktop CLI.
func (s *Service) Status() map[string]any {
	s.mu.RLock()
	shadowSt := s.shadowState
	if shadowSt == "CONNECTED" && s.shadowClient != nil {
		if sock := s.shadowClient.Socket(); sock == nil || !sock.IsOpen() {
			shadowSt = "RECONNECTING"
		}
	}
	if !s.cfg.ShadowBotEnabled && shadowSt == "CONNECTED" {
		shadowSt = "PAUSED"
	}
	shadowConnMode := "OFFLINE"
	if s.shadowClient != nil && shadowSt == "CONNECTED" {
		shadowConnMode = "WEBSOCKET_DIRECT"
	} else if shadowSt == "CONNECTED" {
		shadowConnMode = "DESKTOP_MCP_BRIDGE"
	}
	shadowTokenStatus := "MISSING"
	if s.cfg.MezonShadowBotToken != "" {
		if strings.Contains(s.cfg.MezonShadowBotToken, "***") {
			shadowTokenStatus = "MASKED_NEEDS_REENTRY"
		} else {
			shadowTokenStatus = "VALID_TOKEN"
		}
	}

	shadowMap := map[string]any{
		"state":                shadowSt,
		"connection_mode":      shadowConnMode,
		"token_status":         shadowTokenStatus,
		"enabled":              s.cfg.ShadowBotEnabled,
		"bot_id":               s.cfg.MezonShadowBotID,
		"has_token":            s.cfg.MezonShadowBotToken != "",
		"host":                 fmt.Sprintf("%s:%s", s.cfg.MezonHost, s.cfg.MezonPort),
		"use_ssl":              s.cfg.MezonUseSSL,
		"require_mention":      s.cfg.MezonRequireMention,
		"target_clan_id":       s.cfg.MezonTargetClanID,
		"channel_allowlist":    s.cfg.MezonChannelAllowlist,
		"clans_joined":         s.shadowClansJoined,
		"channels_joined":      s.shadowChannelsJoined,
		"messages_seen":        s.shadowMessagesSeen,
		"pr_triggers_matched":  s.shadowPRTriggers,
		"mail_cmds_received":   s.shadowMailCmds,
		"last_message_preview": s.shadowLastMsgPreview,
		"last_error":           s.shadowLastErr,
	}
	if s.shadowProfile != nil {
		shadowMap["profile"] = s.shadowProfile
	}
	if len(s.shadowClansList) > 0 {
		shadowMap["clans_list"] = s.shadowClansList
	}
	if !s.shadowStartedAt.IsZero() {
		shadowMap["started_at"] = s.shadowStartedAt.Format(time.RFC3339)
	}
	if !s.shadowLastMsgAt.IsZero() {
		shadowMap["last_message_at"] = s.shadowLastMsgAt.Format(time.RFC3339)
	}

	assistantSt := s.assistantState
	if assistantSt == "CONNECTED" && s.assistantClient != nil {
		if sock := s.assistantClient.Socket(); sock == nil || !sock.IsOpen() {
			assistantSt = "RECONNECTING"
		}
	}
	assistantConnMode := "OFFLINE"
	if assistantSt == "REUSING_SHADOW" {
		assistantConnMode = "REUSING_SHADOW_SESSION"
	} else if s.assistantClient != nil && assistantSt == "CONNECTED" {
		assistantConnMode = "WEBSOCKET_DIRECT"
	}
	assistantTokenStatus := "MISSING"
	if s.cfg.MezonBotToken != "" {
		if strings.Contains(s.cfg.MezonBotToken, "***") {
			assistantTokenStatus = "MASKED_NEEDS_REENTRY"
		} else {
			assistantTokenStatus = "VALID_TOKEN"
		}
	}

	assistantMap := map[string]any{
		"state":           assistantSt,
		"connection_mode": assistantConnMode,
		"token_status":    assistantTokenStatus,
		"bot_id":          s.cfg.MezonBotID,
		"has_token":       s.cfg.MezonBotToken != "",
		"host":            fmt.Sprintf("%s:%s", s.cfg.MezonHost, s.cfg.MezonPort),
		"use_ssl":         s.cfg.MezonUseSSL,
		"owner_id":        s.cfg.MezonOwnerID,
		"owner_username":  s.cfg.MezonOwnerUsername,
		"dms_sent":        s.assistantDMsSent,
		"button_clicks":   s.assistantButtonClicks,
		"last_error":      s.assistantLastErr,
	}
	if s.assistantProfile != nil {
		assistantMap["profile"] = s.assistantProfile
	}
	if len(s.assistantClansList) > 0 {
		assistantMap["clans_list"] = s.assistantClansList
	}
	if !s.assistantStartedAt.IsZero() {
		assistantMap["started_at"] = s.assistantStartedAt.Format(time.RFC3339)
	}
	if !s.assistantLastActivityAt.IsZero() {
		assistantMap["last_activity_at"] = s.assistantLastActivityAt.Format(time.RFC3339)
	}

	cliReplies := s.cliRepliesSent
	cliLastAt := s.cliLastReplyAt
	cliErr := s.cliLastErr
	botConnected := s.assistantClient != nil || s.shadowClient != nil
	s.mu.RUnlock()

	cliBin := strings.TrimSpace(s.cfg.MezonCLIBin)
	var resolvedCLI string
	var lookErr error
	if cliBin != "" {
		resolvedCLI, lookErr = exec.LookPath(cliBin)
	} else {
		lookErr = fmt.Errorf("mezon_cli_bin disabled")
	}
	desktopOnline := cliBin != "" && isTCPPortOpen("127.0.0.1:3179")

	cliState := "OFFLINE"
	if cliBin != "" && lookErr == nil && desktopOnline {
		cliState = "DESKTOP_MCP_ONLINE"
	} else if cliBin != "" && lookErr == nil {
		cliState = "CLI_READY"
	} else if botConnected {
		cliState = "BOT_REPLY_MODE"
	}

	cliMap := map[string]any{
		"state":              cliState,
		"binary":             orDefault(resolvedCLI, cliBin),
		"binary_found":       cliBin != "" && lookErr == nil,
		"desktop_mcp_port":   3179,
		"desktop_mcp_online": desktopOnline,
		"mcp_url":            "http://127.0.0.1:3179/mcp",
		"replies_sent":       cliReplies,
		"last_error":         cliErr,
	}
	if cliBin != "" && lookErr == nil {
		s.mu.RLock()
		needRefresh := time.Since(s.cliCachedAt) > 30*time.Second
		stCache := s.cliStatusCache
		acc := s.cliAccount
		clans := s.cliClans
		chMap := s.cliChannels
		s.mu.RUnlock()

		if needRefresh {
			newStCache := make(map[string]any)
			ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
			if out, err := exec.CommandContext(ctx, cliBin, "status").Output(); err == nil {
				var st struct {
					Version  string `json:"version"`
					Platform string `json:"platform"`
					Auth     string `json:"auth"`
					Route    string `json:"route"`
					UserID   string `json:"user_id"`
				}
				if json.Unmarshal(out, &st) == nil {
					newStCache["app_version"] = st.Version
					newStCache["platform"] = st.Platform
					newStCache["auth"] = st.Auth
					newStCache["route"] = st.Route
					newStCache["user_id"] = st.UserID
				}
			}
			cancel()

			ctx2, cancel2 := context.WithTimeout(context.Background(), 400*time.Millisecond)
			if out, err := exec.CommandContext(ctx2, cliBin, "mcp", "status").Output(); err == nil {
				var mst struct {
					Running  bool   `json:"running"`
					Port     int    `json:"port"`
					ReadOnly bool   `json:"read_only"`
					URL      string `json:"url"`
				}
				if json.Unmarshal(out, &mst) == nil {
					newStCache["mcp_running"] = mst.Running
					newStCache["mcp_read_only"] = mst.ReadOnly
					if mst.URL != "" {
						newStCache["mcp_url"] = mst.URL
					}
				}
			}
			cancel2()
			stCache = newStCache
		}
		for k, v := range stCache {
			cliMap[k] = v
		}

		if desktopOnline && needRefresh {
			ctx3, cancel3 := context.WithTimeout(context.Background(), 500*time.Millisecond)
			if out, err := exec.CommandContext(ctx3, cliBin, "mcp", "call", "get_account").Output(); err == nil {
				var parsed map[string]any
				dec := json.NewDecoder(bytes.NewReader(out))
				dec.UseNumber()
				if dec.Decode(&parsed) == nil {
					stringifyNumberIDs(parsed)
					acc = parsed
				}
			}
			cancel3()

			ctx4, cancel4 := context.WithTimeout(context.Background(), 500*time.Millisecond)
			if out, err := exec.CommandContext(ctx4, cliBin, "mcp", "call", "list_clans").Output(); err == nil {
				var parsed []map[string]any
				dec := json.NewDecoder(bytes.NewReader(out))
				dec.UseNumber()
				if dec.Decode(&parsed) == nil {
					filtered := make([]map[string]any, 0, len(parsed))
					for _, item := range parsed {
						stringifyNumberIDs(item)
						if isIgnoredClanID(clanIDFromMap(item)) {
							continue
						}
						filtered = append(filtered, item)
					}
					clans = filtered
				}
			}
			cancel4()

			targetClan := s.cfg.MezonTargetClanID
			if targetClan != "" && targetClan != "*" {
				ctx5, cancel5 := context.WithTimeout(context.Background(), 600*time.Millisecond)
				chArgs, _ := json.Marshal(map[string]any{"clan_id": targetClan})
				if out, err := exec.CommandContext(ctx5, cliBin, "mcp", "call", "list_channels", "--args", string(chArgs)).Output(); err == nil {
					var parsedChs []map[string]any
					dec := json.NewDecoder(bytes.NewReader(out))
					dec.UseNumber()
					if dec.Decode(&parsedChs) == nil {
						newChMap := make(map[string]map[string]any, len(parsedChs))
						for _, chItem := range parsedChs {
							stringifyNumberIDs(chItem)
							if idStr, ok := chItem["id"].(string); ok && idStr != "" {
								newChMap[idStr] = chItem
							}
						}
						chMap = newChMap
					}
				}
				cancel5()
			}
		}
		if needRefresh {
			s.mu.Lock()
			s.cliCachedAt = time.Now()
			s.cliStatusCache = stCache
			s.cliAccount = acc
			s.cliClans = clans
			s.cliChannels = chMap
			s.mu.Unlock()
		}
		if acc != nil {
			cliMap["account"] = acc
			// Enrich Shadow Bot & Assistant Bot with MCP account / owner info when applicable
			if shadowMap["profile"] == nil && shadowConnMode == "DESKTOP_MCP_BRIDGE" {
				shadowMap["profile"] = map[string]any{
					"auth_type":         "Mezon Desktop MCP Session (Đọc tin nhắn trực tiếp từ app Desktop)",
					"account_user_id":   acc["user_id"],
					"username":          acc["username"],
					"display_name":      acc["display_name"],
					"email":             acc["email"],
					"avatar_url":        acc["avatar_url"],
					"status":            acc["status"],
					"configured_bot_id": s.cfg.MezonShadowBotID,
				}
			}
			assistantMap["owner_profile"] = map[string]any{
				"user_id":      acc["user_id"],
				"username":     acc["username"],
				"display_name": acc["display_name"],
				"email":        acc["email"],
				"avatar_url":   acc["avatar_url"],
				"status":       acc["status"],
			}
		}
		if clans != nil {
			cliMap["clans"] = clans
			if shadowMap["clans_list"] == nil && shadowConnMode == "DESKTOP_MCP_BRIDGE" {
				shadowMap["clans_list"] = clans
				shadowMap["clans_joined"] = len(clans)
			}
			targetClan := s.cfg.MezonTargetClanID
			for _, cl := range clans {
				if fmt.Sprintf("%v", cl["id"]) == targetClan {
					shadowMap["target_clan_name"] = cl["name"]
					break
				}
			}
		}
		if len(chMap) > 0 {
			if shadowMap["channels_joined"] == 0 && shadowConnMode == "DESKTOP_MCP_BRIDGE" {
				shadowMap["channels_joined"] = len(chMap)
			}
			var allowlistDetails []map[string]any
			for _, chID := range s.cfg.MezonChannelAllowlist {
				if info, ok := chMap[chID]; ok {
					allowlistDetails = append(allowlistDetails, info)
				} else {
					allowlistDetails = append(allowlistDetails, map[string]any{
						"id":    chID,
						"label": "channel-" + chID,
					})
				}
			}
			shadowMap["allowlist_channels_detail"] = allowlistDetails
		}
	}
	if !cliLastAt.IsZero() {
		cliMap["last_reply_at"] = cliLastAt.Format(time.RFC3339)
	}

	return map[string]any{
		"shadow_bot":    shadowMap,
		"assistant_bot": assistantMap,
		"mezon_cli":     cliMap,
	}
}

func (s *Service) fetchBotSessionAndClans(botID, token string, client *mezon.MezonClient) (map[string]any, []map[string]any) {
	prof := map[string]any{
		"auth_type": "Mezon Bot SDK WebSocket Session",
		"bot_id":    botID,
	}
	var clansList []map[string]any

	scheme := "https://"
	if !s.cfg.MezonUseSSL {
		scheme = "http://"
	}
	basePath := fmt.Sprintf("%s%s:%s", scheme, s.cfg.MezonHost, s.cfg.MezonPort)
	tempApi := mezon.NewMezonApi(token, basePath, 6*time.Second)
	if sessApi, err := tempApi.MezonAuthenticate(botID, token); err == nil && sessApi != nil {
		if sessApi.UserId != 0 {
			prof["session_user_id"] = strconv.FormatInt(sessApi.UserId, 10)
		}
		prof["api_url"] = sessApi.ApiUrl
		prof["ws_url"] = sessApi.WsUrl

		// Decode JWT claims from sessApi.Token
		if parts := strings.Split(sessApi.Token, "."); len(parts) == 3 {
			if rawClaims, decErr := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "=")); decErr == nil {
				var jwtMap map[string]any
				dec := json.NewDecoder(bytes.NewReader(rawClaims))
				dec.UseNumber()
				if dec.Decode(&jwtMap) == nil {
					stringifyNumberIDs(jwtMap)
					prof["jwt_claims"] = jwtMap
					if uid, ok := jwtMap["uid"].(string); ok && uid != "" && uid != "0" {
						prof["session_user_id"] = uid
						prof["account_user_id"] = uid
					}
					if usn, ok := jwtMap["usn"].(string); ok && usn != "" {
						prof["username"] = usn
					}
					if tid, ok := jwtMap["tid"].(string); ok && tid != "" {
						prof["session_tid"] = tid
					}
					if expVal, ok := jwtMap["exp"].(int64); ok && expVal > 0 {
						prof["token_expires_at"] = time.Unix(expVal, 0).Format(time.RFC3339)
					}
					if vrs, ok := jwtMap["vrs"].(map[string]any); ok {
						if appName, ok := vrs["appname"].(string); ok && appName != "" {
							prof["app_name"] = appName
						}
						if creator, ok := vrs["creator"].(string); ok && creator != "" {
							prof["creator_id"] = creator
						}
						if sh, ok := vrs["shadow"].(string); ok {
							prof["is_shadow"] = strings.EqualFold(sh, "true")
						}
					}
				}
			}
		}

		apiBase := basePath
		if sessApi.ApiUrl != "" {
			if h, p, ssl, perr := mezon.ParseURLToHostAndSSL(sessApi.ApiUrl); perr == nil {
				sc := "http://"
				if ssl {
					sc = "https://"
				}
				apiBase = fmt.Sprintf("%s%s:%s", sc, h, p)
			}
		}
		authedApi := mezon.NewMezonApi(token, apiBase, 6*time.Second)
		if client != nil && client.Socket() != nil {
			authedApi.AttachSocket(client.Socket())
		}

		var acc api.Account
		if authedApi.Call(sessApi.Token, "GetAccount", nil, &acc) == nil && acc.GetUser() != nil {
			u := acc.GetUser()
			if u.GetId() != 0 {
				prof["account_user_id"] = strconv.FormatInt(u.GetId(), 10)
			}
			if u.GetUsername() != "" {
				prof["username"] = u.GetUsername()
			}
			if u.GetDisplayName() != "" {
				prof["display_name"] = u.GetDisplayName()
			}
			if u.GetAvatarUrl() != "" {
				prof["avatar_url"] = u.GetAvatarUrl()
			}
			if acc.GetEmail() != "" {
				prof["email"] = acc.GetEmail()
			}
			if u.GetMezonId() != "" {
				prof["mezon_id"] = u.GetMezonId()
			}
			prof["status"] = firstNonEmpty(u.GetStatus(), u.GetUserStatus(), "Online")
			prof["online"] = u.GetOnline()
			if u.GetAboutMe() != "" {
				prof["about_me"] = u.GetAboutMe()
			}
		}

		if botIDInt, err := strconv.ParseInt(botID, 10, 64); err == nil && botIDInt > 0 {
			var appInfo api.App
			if authedApi.Call(sessApi.Token, "GetApp", &api.AppId{Id: botIDInt}, &appInfo) == nil && appInfo.GetId() != 0 {
				prof["app_id"] = strconv.FormatInt(appInfo.GetId(), 10)
				prof["app_name"] = appInfo.GetAppname()
				prof["creator_id"] = strconv.FormatInt(appInfo.GetCreatorId(), 10)
				prof["is_shadow"] = appInfo.GetIsShadow()
				prof["app_logo"] = appInfo.GetApplogo()
				prof["app_about"] = appInfo.GetAbout()
			}
		}
	}

	clansList = collectClientClans(client)
	return prof, clansList
}

// isNegativeClanID reports whether clanID parses as a negative integer (1-1 private DM pseudo-clans).
func isNegativeClanID(clanID string) bool {
	trimmed := strings.TrimSpace(clanID)
	if !strings.HasPrefix(trimmed, "-") {
		return false
	}
	n, err := strconv.ParseInt(trimmed, 10, 64)
	return err == nil && n < 0
}

// isIgnoredClanID reports whether clanID should be excluded from clan lists and channel joins.
func isIgnoredClanID(clanID string) bool {
	trimmed := strings.TrimSpace(clanID)
	return trimmed == "" || trimmed == "0" || isNegativeClanID(trimmed)
}

func clanIDFromMap(m map[string]any) string {
	if m == nil {
		return ""
	}
	v, ok := m["id"]
	if !ok || v == nil {
		return ""
	}
	return fmt.Sprintf("%v", v)
}

func collectClientClans(client *mezon.MezonClient) []map[string]any {
	if client == nil || client.Clans == nil {
		return nil
	}
	var clansList []map[string]any
	for _, cl := range client.Clans.Values() {
		if cl == nil || isIgnoredClanID(cl.ID) {
			continue
		}
		chCount := 0
		if cl.Channels != nil {
			chCount = len(cl.Channels.Values())
		}
		clansList = append(clansList, map[string]any{
			"id":             cl.ID,
			"name":           cl.Name,
			"channels_count": chCount,
		})
	}
	sort.Slice(clansList, func(i, j int) bool {
		ni := strings.ToLower(fmt.Sprintf("%v", clansList[i]["name"]))
		nj := strings.ToLower(fmt.Sprintf("%v", clansList[j]["name"]))
		if ni != nj {
			return ni < nj
		}
		return fmt.Sprintf("%v", clansList[i]["id"]) < fmt.Sprintf("%v", clansList[j]["id"])
	})
	return clansList
}

func isTCPPortOpen(addr string) bool {
	conn, err := net.DialTimeout("tcp", addr, 250*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func stringifyNumberIDs(m map[string]any) {
	for k, v := range m {
		switch val := v.(type) {
		case json.Number:
			if strings.Contains(strings.ToLower(k), "id") || len(val.String()) >= 15 {
				m[k] = val.String()
			} else if i, err := val.Int64(); err == nil {
				m[k] = i
			} else if f, err := val.Float64(); err == nil {
				m[k] = f
			}
		case map[string]any:
			stringifyNumberIDs(val)
		}
	}
}

func (s *Service) joinAllClanChannels(client *mezon.MezonClient, tag string) (int, int) {
	if client == nil || client.Socket() == nil || client.Clans == nil {
		return 0, 0
	}
	targetClan := s.cfg.MezonTargetClanID
	clansCount := 0
	chsCount := 0
	for _, clan := range client.Clans.Values() {
		if clan == nil || isIgnoredClanID(clan.ID) {
			continue
		}
		clansCount++
		if targetClan != "" && targetClan != "*" && clan.ID != targetClan {
			continue
		}
		if clan.Channels == nil {
			continue
		}
		for _, ch := range clan.Channels.Values() {
			if ch == nil || ch.ID == "" {
				continue
			}
			if !IsChannelAllowed(s.cfg.MezonChannelAllowlist, ch.ID) {
				continue
			}
			chType := ch.ChannelType
			if chType == 0 {
				chType = int(mezon.ChannelTypeChannel)
			}
			_, _ = client.Socket().JoinChat(clan.ID, ch.ID, chType, !ch.IsPrivate)
			chsCount++
		}
	}
	log.Printf("[%s] Joined %d allowlisted channels across %d clans", tag, chsCount, clansCount)
	return clansCount, chsCount
}

// handleIncomingChannelMessage processes real-time channel messages captured by the Shadow Bot.
func (s *Service) handleIncomingChannelMessage(msg *mezon.ChannelMessage) {
	if msg == nil {
		return
	}
	if isNegativeClanID(msg.ClanID) {
		return
	}

	if msg.SenderID != "" {
		if msg.SenderID == s.cfg.MezonShadowBotID || msg.SenderID == s.cfg.MezonBotID {
			return
		}
	}

	text := ExtractMessageText(msg)
	if text == "" {
		return
	}

	preview := text
	if len(preview) > 80 {
		preview = preview[:80] + "..."
	}
	s.mu.Lock()
	if msg.MessageID != "" {
		if s.seenMsgIDs[msg.MessageID] {
			s.mu.Unlock()
			return
		}
		s.seenMsgIDs[msg.MessageID] = true
		s.saveSeenMsgIDsLocked()
	}
	s.shadowMessagesSeen++
	s.shadowLastMsgAt = time.Now()
	s.shadowLastMsgPreview = preview
	s.mu.Unlock()

	// 1. Check if this is a manual `*mail` / `!mail` / `/mail` command (only when email_smtp plugin is enabled)
	if isMailSyncCommand(text) {
		if s.cfg != nil && !s.cfg.IsPluginEnabled("email_smtp") {
			return
		}
		s.mu.Lock()
		s.shadowMailCmds++
		s.mu.Unlock()
		s.handleMailCommand(text)
		return
	}

	if !s.cfg.ShadowBotEnabled {
		return
	}
	if s.cfg != nil && !s.cfg.IsPluginEnabled("pr_review") {
		return
	}

	hasPRCandidate := reGitHubPR.MatchString(text) || reGitLabMR.MatchString(text) || reAzurePR.MatchString(text) || reBitbucketPR.MatchString(text) || reReviewIntent.MatchString(text)

	targetClan := s.cfg.MezonTargetClanID
	if targetClan != "" && targetClan != "*" && msg.ClanID != "" && msg.ClanID != "0" && msg.ClanID != targetClan {
		if hasPRCandidate {
			log.Printf("[MezonShadowBot] Ignored PR message %s in clan %s (expected target_clan=%s)", msg.MessageID, msg.ClanID, targetClan)
		}
		return
	}

	if !IsChannelAllowed(s.cfg.MezonChannelAllowlist, msg.ChannelID) {
		if hasPRCandidate {
			log.Printf("[MezonShadowBot] Ignored PR message %s in channel %s (not in allowlist %v)", msg.MessageID, msg.ChannelID, s.cfg.MezonChannelAllowlist)
		}
		return
	}

	isOwnerSender := s.cfg.MezonOwnerID != "" && msg.SenderID == s.cfg.MezonOwnerID
	targetIDs := []string{s.cfg.MezonOwnerID, s.cfg.MezonShadowBotID, s.cfg.MezonBotID}
	var mentioned bool
	var matchReason string
	if isOwnerSender {
		botTargetIDs := []string{s.cfg.MezonShadowBotID, s.cfg.MezonBotID}
		mentioned, matchReason = MatchTargetReason(msg, text, botTargetIDs, "")
	} else {
		mentioned, matchReason = MatchTargetReason(msg, text, targetIDs, s.cfg.MezonOwnerUsername)
	}

	ghMetaByURL := make(map[string]*githubpr.PRMetadata)
	requestedURLs := make(map[string]bool)
	restrictToRequestedURLs := false
	if s.cfg.MezonRequireMention && !mentioned {
		if !isOwnerSender && hasPRCandidate && reGitHubPR.MatchString(text) && !HasOtherUserMentions(msg, targetIDs, s.cfg.MezonOwnerUsername) {
			ghURLs := ExtractGitHubPRURLs(text)
			if len(ghURLs) > 0 {
				ghCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				ghLogin := s.resolveGitHubLogin(ghCtx)
				for _, prURL := range ghURLs {
					meta, ghErr := s.fetchGitHubPR(ghCtx, prURL)
					if ghErr != nil || meta == nil {
						continue
					}
					ghMetaByURL[prURL] = meta
					if !meta.IsOpen() {
						log.Printf("[MezonShadowBot] Ignored closed/merged PR link in message %s (PR #%d is %s, not OPEN)",
							msg.MessageID, meta.Number, meta.State)
						continue
					}
					if ghLogin != "" && meta.HasRequestedReviewer(ghLogin) {
						requestedURLs[prURL] = true
					}
				}
				cancel()
				if len(requestedURLs) > 0 {
					mentioned = true
					matchReason = "github:review_requested:" + ghLogin
					restrictToRequestedURLs = true
				}
			}
		}
		if !mentioned {
			if hasPRCandidate {
				log.Printf("[MezonShadowBot] Ignored PR message %s in channel %s (require_mention=true, no mention/reply to %s and not requested on GitHub; mentions=%d refs=%d in %q)",
					msg.MessageID, msg.ChannelID, s.cfg.MezonOwnerUsername, len(msg.Mentions), len(msg.References), preview)
			}
			return
		}
	}

	if reHelpCommand.MatchString(text) {
		s.sendReviewFeedback(msg, "Review: *review <project> <PR number> [branch], or *review #<PR number> in a mapped channel. You can also send a PR URL and mention the owner/bot. Mail: *mail [limit]. Review results arrive as an owner approval card; nothing is sent to the requester until approved.")
		return
	}

	triggers, err := ParsePRTriggers(s.cfg, msg.ChannelID, text)
	if err != nil {
		log.Printf("[MezonShadowBot] Detected PR trigger in channel %s (msg %s) but repo resolution failed: %v", msg.ChannelID, msg.MessageID, err)
		s.sendReviewFeedback(msg, fmt.Sprintf("Cannot queue review: %v", err))
		return
	}
	if len(triggers) == 0 {
		return
	}

	senderName := firstNonEmpty(msg.Username, msg.ClanNick, msg.DisplayName, msg.SenderID)
	channelLabel := strings.TrimSpace(msg.ChannelLabel)
	channelType := 0
	if s.shadowClient != nil && msg.ChannelID != "" {
		if ch, chErr := s.shadowClient.Channels.Fetch(msg.ChannelID); chErr == nil && ch != nil {
			if channelLabel == "" && strings.TrimSpace(ch.Name) != "" {
				channelLabel = strings.TrimSpace(ch.Name)
			}
			channelType = ch.ChannelType
		}
	}

	for idx, trigger := range triggers {
		if restrictToRequestedURLs && !requestedURLs[trigger.PRURL] {
			continue
		}

		if trigger.PRURL != "" && matchReason != "command:review" && reGitHubPR.MatchString(trigger.PRURL) {
			ghMeta := ghMetaByURL[trigger.PRURL]
			if ghMeta == nil {
				ghCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				ghMeta, _ = s.fetchGitHubPR(ghCtx, trigger.PRURL)
				cancel()
				if ghMeta != nil {
					ghMetaByURL[trigger.PRURL] = ghMeta
				}
			}
			if ghMeta != nil {
				if !ghMeta.IsOpen() {
					log.Printf("[MezonShadowBot] Ignored PR message %s in channel %s (PR %s #%d is %s, not OPEN; matched_by=%s)",
						msg.MessageID, msg.ChannelID, trigger.Project, trigger.PRNumber, ghMeta.State, matchReason)
					continue
				}
				ghCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				ghLogin := s.resolveGitHubLogin(ghCtx)
				cancel()
				if ghLogin != "" && ghMeta.IsAuthoredBy(ghLogin) {
					log.Printf("[MezonShadowBot] Ignored PR message %s in channel %s (PR %s #%d is authored by owner %s; matched_by=%s)",
						msg.MessageID, msg.ChannelID, trigger.Project, trigger.PRNumber, ghLogin, matchReason)
					continue
				}
			}
		}

		idempotencyKey := fmt.Sprintf("pr_review:%s:%d", trigger.Project, trigger.PRNumber)
		acquireState, _ := s.store.TryAcquire(idempotencyKey)
		switch acquireState {
		case engine.AlreadyRunning:
			log.Printf("[MezonShadowBot] Skipping duplicate PR trigger %s (already running)", idempotencyKey)
			continue
		case engine.CachedSuccess:
			log.Printf("[MezonShadowBot] Skipping PR trigger %s (cached within TTL)", idempotencyKey)
			continue
		}

		jobID := fmt.Sprintf("pr_review-%d", time.Now().UnixNano())
		if len(triggers) > 1 {
			jobID = fmt.Sprintf("pr_review-%d-%d", time.Now().UnixNano(), idx+1)
		}

		payload := map[string]any{
			"source":              "mezon_shadow",
			"clan_id":             orDefault(msg.ClanID, "0"),
			"channel_id":          msg.ChannelID,
			"channel_label":       channelLabel,
			"channel_type":        channelType,
			"message_id":          msg.MessageID,
			"mode":                int(msg.Mode),
			"is_public":           msg.IsPublic,
			"topic_id":            msg.TopicID,
			"sender_id":           msg.SenderID,
			"sender_name":         senderName,
			"sender_username":     msg.Username,
			"sender_avatar":       msg.Avatar,
			"sender_clan_nick":    msg.ClanNick,
			"sender_display_name": msg.DisplayName,
			"raw_content":         string(msg.Content),
			"has_attachment":      len(msg.Attachments) > 0,
			"project":             trigger.Project,
			"repo_path":           trigger.RepoPath,
			"pr_number":           trigger.PRNumber,
			"branch":              trigger.Branch,
			"pr_url":              trigger.PRURL,
			"trigger_text":        trigger.RawText,
			"matched_by":          matchReason,
			"mentions_count":      len(msg.Mentions),
			"references_count":    len(msg.References),
		}

		corrID := fmt.Sprintf("corr:pr:%s:%d", trigger.Project, trigger.PRNumber)
		payload["correlation_id"] = corrID
		payload["job_id"] = jobID
		payload["context_state"] = "RUNNING_PROCESS"

		job := engine.Job{
			ID:             jobID,
			IdempotencyKey: idempotencyKey,
			PipelineName:   "pr_review",
			Payload:        payload,
			CreatedAt:      time.Now(),
		}

		if err := s.dispatcher.Submit(job); err != nil {
			s.store.MarkFailed(idempotencyKey, err.Error())
			log.Printf("[MezonShadowBot] Failed to submit job %s: %v", jobID, err)
			s.sendReviewFeedback(msg, fmt.Sprintf("Review was not queued: %v", err))
			continue
		}

		eventbus.Default().Publish(
			"shadow_bot.onMessage",
			corrID,
			"mezon_shadow_bot",
			"rule_pr_1_trigger_claude",
			"agent_runner.runProcess",
			fmt.Sprintf("Shadow Bot bắt được PR %s #%d từ @%s ➔ Chạy Agent PR Review", trigger.Project, trigger.PRNumber, senderName),
			payload,
		)

		s.mu.Lock()
		s.shadowPRTriggers++
		s.mu.Unlock()

		log.Printf("[MezonShadowBot] Queued job %s (project=%s pr=#%d repo=%s from=@%s channel=%s msg=%s matched_by=%s)",
			jobID, trigger.Project, trigger.PRNumber, trigger.RepoPath, senderName, msg.ChannelID, msg.MessageID, matchReason)
	}
}

// Feedback is sent ONLY via Assistant Bot (Bot 2) DM to the owner, NEVER through Shadow Bot or into public channels.
func (s *Service) sendReviewFeedback(_ *mezon.ChannelMessage, text string) {
	s.sendPlainDMToOwner(text)
}

func isMailSyncCommand(text string) bool {
	lower := strings.ToLower(strings.TrimSpace(text))
	return lower == "*mail" || lower == "!mail" || lower == "/mail" ||
		strings.HasPrefix(lower, "*mail ") || strings.HasPrefix(lower, "!mail ") || strings.HasPrefix(lower, "/mail ")
}

func (s *Service) handleMailCommand(text string) {
	if s.emailIngestor == nil {
		s.sendPlainDMToOwner("Mail sync is not configured. Configure Email (IMAP/SMTP) before using *mail.")
		return
	}
	limit := s.cfg.GetEmailSettings().ScanLimit
	parts := strings.Fields(strings.TrimSpace(text))
	if len(parts) >= 2 {
		if n, err := strconv.Atoi(parts[len(parts)-1]); err == nil && n > 0 {
			limit = n
		}
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		res, err := s.emailIngestor.SyncAndIngest(ctx, limit)
		if err != nil {
			s.sendPlainDMToOwner(fmt.Sprintf("⚠️ Quét hộp thư Email (IMAP/SMTP) thất bại: %v", err))
			return
		}
		summary := fmt.Sprintf("📬 **Kết quả quét Email (IMAP/SMTP) (%d emails | %dms)**\n• Đã phân loại qua API và gửi thông báo cho %d email quan trọng (bỏ qua %d email đã xử lý).",
			res.TotalClassified, res.DurationMs, len(res.QueuedJobIDs), res.SkippedSeen)
		s.sendPlainDMToOwner(summary)
	}()
}

func (s *Service) sendDMToOwner(content mezon.Content, logContext string) (*mezon.Message, error) {
	if s.assistantClient == nil || s.cfg.MezonOwnerID == "" {
		return nil, fmt.Errorf("assistant client or owner_id not configured")
	}
	var sentMsg *mezon.Message
	var err error
	for attempt := 1; attempt <= 5; attempt++ {
		if sock := s.assistantClient.Socket(); sock == nil || !sock.IsOpen() {
			s.assistantClient.Close()
			if loginErr := s.assistantClient.Login(); loginErr != nil && logContext != "" {
				log.Printf("[MezonAssistantBot] Reconnect Login() failed before SendDM (%s): %v", logContext, loginErr)
			}
			// Login() replaces c.socket; drop cached User so Users.Fetch binds to the live socket.
			s.assistantClient.Users.Delete(s.cfg.MezonOwnerID)
		}
		var user *mezon.User
		user, err = s.assistantClient.Users.Fetch(s.cfg.MezonOwnerID)
		if err == nil && user != nil {
			sentMsg, err = user.SendDM(content, 0, nil)
			if err == nil {
				return sentMsg, nil
			}
		}
		if attempt < 5 {
			waitDur := time.Duration(attempt*2) * time.Second
			if logContext != "" {
				log.Printf("[MezonAssistantBot] SendDM attempt %d/5 failed for %s (%v), retrying in %s...", attempt, logContext, err, waitDur)
			}
			if err != nil && strings.Contains(err.Error(), "socket connection has not been established") {
				s.assistantClient.Users.Delete(s.cfg.MezonOwnerID)
				s.assistantClient.Close()
				if loginErr := s.assistantClient.Login(); loginErr != nil && logContext != "" {
					log.Printf("[MezonAssistantBot] Reconnect Login() failed during SendDM retry (%s): %v", logContext, loginErr)
				}
				s.assistantClient.Users.Delete(s.cfg.MezonOwnerID)
			}
			time.Sleep(waitDur)
		}
	}
	return nil, err
}

func (s *Service) sendDMMessagesToOwner(msgs []ChannelMessageContent, logContext string) (*mezon.Message, error) {
	if len(msgs) == 0 {
		return nil, fmt.Errorf("no DM message content to send")
	}
	var lastMsg *mezon.Message
	for i, msgContent := range msgs {
		if i > 0 {
			time.Sleep(150 * time.Millisecond)
		}
		ctxLabel := logContext
		if len(msgs) > 1 {
			ctxLabel = fmt.Sprintf("%s part %d/%d", logContext, i+1, len(msgs))
		}
		sent, err := s.sendDMToOwner(msgContent, ctxLabel)
		if err != nil {
			return lastMsg, err
		}
		lastMsg = sent
	}
	return lastMsg, nil
}

func (s *Service) sendPlainDMToOwner(text string) {
	if s.assistantClient == nil || s.assistantClient == s.shadowClient || s.cfg.MezonOwnerID == "" {
		return
	}
	chunks := SplitTextByMaxBytes(text, 2800)
	if len(chunks) == 0 {
		return
	}
	for i, chunk := range chunks {
		if i > 0 {
			time.Sleep(150 * time.Millisecond)
		}
		_, _ = s.sendDMToOwner(mezon.Text(chunk), "")
	}
}

// TestApprovalDMOptions optionally binds a test DM card to a real trigger channel/message.
type TestApprovalDMOptions struct {
	ClanID         string `json:"clan_id,omitempty"`
	ChannelID      string `json:"channel_id,omitempty"`
	ChannelLabel   string `json:"channel_label,omitempty"`
	MessageID      string `json:"message_id,omitempty"`
	SenderID       string `json:"sender_id,omitempty"`
	SenderUsername string `json:"sender_username,omitempty"`
	TriggerText    string `json:"trigger_text,omitempty"`
	Mode           int    `json:"mode,omitempty"`
	IsPublic       *bool  `json:"is_public,omitempty"`
}

// SendTestApprovalDM sends an interactive test approval card to the owner's DM
// using a realistic PR review summary + verdict layout.
// When opts leaves ChannelID/MessageID empty, approving replies safely inside the DM itself.
func (s *Service) SendTestApprovalDM(opts *TestApprovalDMOptions) (*ApprovalRecord, error) {
	now := time.Now()
	jobID := fmt.Sprintf("test_btn-%d", now.UnixNano())
	rawSample := `===PR_SUMMARY===
PR #42 nâng cấp worker pool và bổ sung validation cho webhook handler.
===VERDICT===
REQUEST_CHANGES
===COMMENTS_OVERVIEW===
Tổng cộng 5 inline comments (1 Blocker, 2 Major, 2 Minor):
• Blocker: Thiếu verify HMAC-SHA256 khi header rỗng ở chế độ strict.
• Major: Race condition trên map cache; chưa đóng HTTP response body trong retry loop.
🔗 https://github.com/acme/demo-app/pull/42#pullrequestreview-1001
===MEZON_REPLY===
[TEST] Mình đã review PR #42 (Request Changes — 1 Blocker, 2 Majors, 2 Minors). Cần bổ sung HMAC check strict và fix race trên map cache nhé. Chi tiết inline comments ở đây: https://github.com/acme/demo-app/pull/42#pullrequestreview-1001`

	clanID := "0"
	channelID := ""
	channelLabel := "code-review"
	messageID := ""
	senderID := s.cfg.MezonOwnerID
	senderUser := "alice.dev"
	triggerText := "Test PR summary + verdict + editable form button card"
	mode := int(mezon.StreamModeDM)
	isPublic := false
	hasExplicitTarget := opts != nil && strings.TrimSpace(opts.ChannelID) != ""
	if opts != nil {
		if strings.TrimSpace(opts.ClanID) != "" {
			clanID = strings.TrimSpace(opts.ClanID)
		}
		if strings.TrimSpace(opts.ChannelID) != "" {
			channelID = strings.TrimSpace(opts.ChannelID)
			if opts.Mode == 0 {
				mode = int(mezon.StreamModeChannel)
			}
			if opts.IsPublic == nil {
				isPublic = true
			}
		}
		if strings.TrimSpace(opts.ChannelLabel) != "" {
			channelLabel = strings.TrimSpace(opts.ChannelLabel)
		}
		if strings.TrimSpace(opts.MessageID) != "" {
			messageID = strings.TrimSpace(opts.MessageID)
		}
		if strings.TrimSpace(opts.SenderID) != "" {
			senderID = strings.TrimSpace(opts.SenderID)
		}
		if strings.TrimSpace(opts.SenderUsername) != "" {
			senderUser = strings.TrimSpace(opts.SenderUsername)
		}
		if strings.TrimSpace(opts.TriggerText) != "" {
			triggerText = strings.TrimSpace(opts.TriggerText)
		}
		if opts.Mode > 0 {
			mode = opts.Mode
		}
		if opts.IsPublic != nil {
			isPublic = *opts.IsPublic
		}
	}

	prSummary, prVerdict, prCommentsOverview, prReplyDraft := ParsePRReviewOutput(rawSample)
	rec := &ApprovalRecord{
		JobID:              jobID,
		IdempotencyKey:     "test_btn:" + jobID,
		PipelineName:       "pr_review",
		Status:             ApprovalPending,
		ClanID:             clanID,
		ChannelID:          channelID,
		ChannelLabel:       channelLabel,
		MessageID:          messageID,
		SenderID:           senderID,
		SenderName:         senderUser,
		Project:            "demo-app",
		PRNumber:           42,
		Branch:             "feat/webhook-validation",
		PRURL:              "https://github.com/acme/demo-app/pull/42",
		PRSummary:          prSummary,
		PRVerdict:          prVerdict,
		PRCommentsOverview: prCommentsOverview,
		PRReplyDraft:       prReplyDraft,
		Result:             rawSample,
		Payload: map[string]any{
			"source":          "test_dm",
			"mode":            mode,
			"is_public":       isPublic,
			"sender_username": senderUser,
			"trigger_text":    triggerText,
		},
		CreatedAt: now,
		UpdatedAt: now,
	}
	s.approvals.Save(rec)

	msgs := BuildApprovalMessages(rec, "")
	sentMsg, err := s.sendDMMessagesToOwner(msgs, "test-dm "+jobID)
	if err != nil {
		return nil, err
	}
	if sentMsg != nil {
		rec, _ = s.approvals.Update(jobID, func(r *ApprovalRecord) {
			if !hasExplicitTarget {
				r.ChannelID = sentMsg.ChannelID
				r.MessageID = sentMsg.ID
			}
			r.SummaryChannelID = sentMsg.ChannelID
			r.SummaryMessageID = sentMsg.ID
		})
	}
	return rec, nil
}

// NotifyJobCompleted records the job in ApprovalStore and sends an interactive DM summary via Bot 2.
func (s *Service) NotifyJobCompleted(job engine.Job, result string, runErr error) {
	rec := NewApprovalRecordFromJob(job, result, runErr)
	isPRNotOpen := errors.Is(runErr, githubpr.ErrPRNotOpen)
	if isPRNotOpen {
		rec.Status = ApprovalDismissed
	}
	s.approvals.Save(rec)

	corrID := eventbus.CorrelationIDForJob(job.PipelineName, job.Payload)
	evtPayload := map[string]any{
		"job_id":        job.ID,
		"claude_output": rec.Result,
		"context_state": "DM_SENT_READY",
	}
	if runErr != nil {
		evtPayload["error"] = runErr.Error()
		if isPRNotOpen {
			evtPayload["context_state"] = "SKIPPED_CLOSED"
		} else {
			evtPayload["context_state"] = "FAILED"
		}
	}
	if logs, ok := job.Payload["check_logs"].([]string); ok {
		evtPayload["check_logs"] = logs
	}
	if job.PipelineName == "email_triage" {
		evtPayload["email_summary"] = rec.EmailSummary
		evtPayload["email_draft_reply"] = rec.EmailDraftReply
		evtSummary := fmt.Sprintf("Đã phân loại email %q qua API ➔ Gửi DM cho %s (bấm nút nếu cần tạo Draft)", rec.EmailSubject, s.cfg.MezonOwnerUsername)
		if strings.EqualFold(rec.EmailCategory, "EVENT_NOTICE") && rec.EmailDraftReply == "" {
			evtSummary = fmt.Sprintf("Thông báo sự kiện %q ➔ Gửi DM FYI cho %s", rec.EmailSubject, s.cfg.MezonOwnerUsername)
		} else if rec.EmailDraftReply != "" {
			evtSummary = fmt.Sprintf("Agent đã tạo xong Draft Reply cho email %q ➔ Gửi DM cho %s", rec.EmailSubject, s.cfg.MezonOwnerUsername)
		}
		eventbus.Default().Publish(
			"email_smtp.onDraftCreated",
			corrID,
			"email_smtp",
			"rule_mail_2_notify_and_send",
			"mezon_bot.sendDMWithButtons",
			evtSummary,
			evtPayload,
		)
	} else if isPRNotOpen {
		eventbus.Default().Publish(
			"agent_runner.onProcessCompleted",
			corrID,
			"agent_runner",
			"rule_pr_2_notify_dm",
			"mezon_bot.skipClosedPR",
			fmt.Sprintf("Bỏ qua review PR %s #%d vì PR đã đóng/merge", rec.Project, rec.PRNumber),
			evtPayload,
		)
		log.Printf("[MezonAssistantBot] Skipped review DM card for job %s: %v", job.ID, runErr)
		s.sendPlainDMToOwner(fmt.Sprintf("ℹ️ Đã bỏ qua review PR %s #%d vì PR không còn ở trạng thái OPEN (%v).", rec.Project, rec.PRNumber, runErr))
		return
	} else {
		eventbus.Default().Publish(
			"agent_runner.onProcessCompleted",
			corrID,
			"agent_runner",
			"rule_pr_2_notify_dm",
			"mezon_bot.sendDMWithButtons",
			fmt.Sprintf("Agent hoàn thành review PR %s #%d ➔ Gửi DM kèm 3 nút cho %s", rec.Project, rec.PRNumber, s.cfg.MezonOwnerUsername),
			evtPayload,
		)
	}

	if s.assistantClient == nil || s.cfg.MezonOwnerID == "" {
		return
	}

	msgs := BuildApprovalMessages(rec, "")
	sentMsg, err := s.sendDMMessagesToOwner(msgs, "job "+job.ID)
	if err != nil {
		log.Printf("[MezonAssistantBot] Failed to send summary DM to %s for job %s after retries: %v", s.cfg.MezonOwnerID, job.ID, err)
		return
	}

	if sentMsg != nil && sentMsg.ID != "" {
		s.mu.Lock()
		s.assistantDMsSent++
		s.assistantLastActivityAt = time.Now()
		s.mu.Unlock()
		s.approvals.Update(job.ID, func(r *ApprovalRecord) {
			r.SummaryChannelID = sentMsg.ChannelID
			r.SummaryMessageID = sentMsg.ID
		})
		log.Printf("[MezonAssistantBot] Sent interactive %s summary DM to owner %s (job=%s dm_msg=%s)",
			job.PipelineName, s.cfg.MezonOwnerID, job.ID, sentMsg.ID)
	}
}

// handleButtonClick handles interactive button clicks (Approve / Archive / Rework / Dismiss) on Bot 2's messages.
func (s *Service) handleButtonClick(data any) {
	click, ok := data.(*rtapi.MessageButtonClicked)
	if !ok || click == nil {
		return
	}

	s.mu.Lock()
	s.assistantButtonClicks++
	s.assistantLastActivityAt = time.Now()
	s.mu.Unlock()

	clickUserID := strconv.FormatInt(click.GetUserId(), 10)
	if s.cfg.MezonOwnerID != "" && clickUserID != "0" && clickUserID != s.cfg.MezonOwnerID {
		log.Printf("[MezonAssistantBot] Ignoring button click from non-owner user %s (expected %s)", clickUserID, s.cfg.MezonOwnerID)
		return
	}

	btnID := click.GetButtonId()
	ctx := context.Background()

	switch {
	case strings.HasPrefix(btnID, ButtonPrefixApprove):
		jobID := strings.TrimPrefix(btnID, ButtonPrefixApprove)
		s.applyInlineReplyOverride(jobID, click.GetExtraData())
		if _, err := s.ApproveJob(ctx, jobID); err != nil {
			log.Printf("[MezonAssistantBot] Approve failed for job %s: %v", jobID, err)
			s.sendPlainDMToOwner(fmt.Sprintf("Approve %s failed: %v", jobID, err))
		}

	case strings.HasPrefix(btnID, ButtonPrefixArchive):
		jobID := strings.TrimPrefix(btnID, ButtonPrefixArchive)
		if _, err := s.ArchiveJob(ctx, jobID); err != nil {
			log.Printf("[MezonAssistantBot] Archive failed for job %s: %v", jobID, err)
			s.sendPlainDMToOwner(fmt.Sprintf("Archive %s failed: %v", jobID, err))
		}

	case strings.HasPrefix(btnID, ButtonPrefixSpam):
		jobID := strings.TrimPrefix(btnID, ButtonPrefixSpam)
		if _, err := s.MarkSpamJob(ctx, jobID); err != nil {
			log.Printf("[MezonAssistantBot] MarkSpam failed for job %s: %v", jobID, err)
			s.sendPlainDMToOwner(fmt.Sprintf("Mark Spam %s failed: %v", jobID, err))
		}

	case strings.HasPrefix(btnID, ButtonPrefixRework):
		jobID := strings.TrimPrefix(btnID, ButtonPrefixRework)
		if _, err := s.ReworkJob(ctx, jobID); err != nil {
			log.Printf("[MezonAssistantBot] Rework failed for job %s: %v", jobID, err)
			s.sendPlainDMToOwner(fmt.Sprintf("Rework %s failed: %v", jobID, err))
		}

	case strings.HasPrefix(btnID, ButtonPrefixDismiss):
		jobID := strings.TrimPrefix(btnID, ButtonPrefixDismiss)
		if _, err := s.DismissJob(ctx, jobID); err != nil {
			log.Printf("[MezonAssistantBot] Dismiss failed for job %s: %v", jobID, err)
			s.sendPlainDMToOwner(fmt.Sprintf("Dismiss %s failed: %v", jobID, err))
		}
	}
}

// ApproveJob routes approval based on pipeline:
// - `pr_review`: calls `mezon mcp call reply_to_message` to reply as the real human user.
// - `email_triage`: sends the drafted email reply natively via SMTP.
func (s *Service) ApproveJob(ctx context.Context, jobID string) (*ApprovalRecord, error) {
	rec, err := s.approvals.AcquireAction(jobID, ApprovalSending, ApprovalPending)
	if err != nil {
		return rec, err
	}

	if rec.PipelineName == "email_triage" {
		return s.approveEmailJob(ctx, rec)
	}
	if rec.PipelineName == "slack_message" {
		return s.approveSlackJob(ctx, rec)
	}
	return s.approvePRJob(ctx, rec)
}

func (s *Service) approveSlackJob(ctx context.Context, rec *ApprovalRecord) (*ApprovalRecord, error) {
	replyText := strings.TrimSpace(rec.DraftContent)
	if replyText == "" {
		replyText = strings.TrimSpace(rec.Result)
	}
	if replyText == "" {
		err := fmt.Errorf("reply text is empty")
		return s.approvals.FinishAction(rec, ApprovalApproved, "", err), err
	}
	slackCfg := s.cfg.GetSlackSettings()
	threadTS := firstNonEmpty(rec.SlackThreadTS, rec.MessageID)

	start := time.Now()
	out, err := slackwatch.PostThreadReply(ctx, slackCfg.APIBaseURL, slackCfg.Token, rec.ChannelID, threadTS, replyText)
	end := time.Now()

	tracker := s.telemetry.StartRun(ctx, rec.JobID, fmt.Sprintf("slack_message:%s", rec.ChannelID), map[string]any{
		"pipeline":   rec.PipelineName,
		"channel_id": rec.ChannelID,
		"thread_ts":  threadTS,
	})
	tracker.RecordSpan(ctx, "tool.slack_reply", telemetry.SpanTypeTool, start, end, map[string]any{
		"tool.name":  "slack_reply",
		"channel_id": rec.ChannelID,
		"thread_ts":  threadTS,
		"cli_output": out,
	}, err)

	if err != nil {
		return s.approvals.FinishAction(rec, ApprovalApproved, out, err), err
	}

	if s.slackIngestor != nil {
		s.slackIngestor.RecordReplySent()
	}

	updated := s.approvals.FinishAction(rec, ApprovalApproved, out, nil)
	corrID := eventbus.CorrelationIDForJob(rec.PipelineName, rec.Payload)
	eventbus.Default().Publish(
		"slack.onReplySent",
		corrID,
		"slack_watcher",
		"rule_slack_2_reply_thread",
		"slack_watcher.postThreadReply",
		fmt.Sprintf("Đã gửi phản hồi tới Slack %s (thread %s)", firstNonEmpty(rec.ChannelLabel, rec.ChannelID), threadTS),
		map[string]any{
			"flow_type":        "slack_message",
			"cli_reply_output": out,
			"context_state":    "REPLIED",
		},
	)
	log.Printf("[SlackWatch] Approved & replied to Slack channel %s thread %s (job=%s)", rec.ChannelID, threadTS, rec.JobID)
	return updated, nil
}

func (s *Service) approvePRJob(ctx context.Context, rec *ApprovalRecord) (*ApprovalRecord, error) {
	useCLI := (s.cfg != nil && s.cfg.MezonSendCmd != "") || (s.assistantClient == nil && s.shadowClient == nil)

	start := time.Now()
	var out string
	var err error
	spanName := "tool.mezon_bot_reply"
	toolName := "mezon_bot_reply"
	viaLabel := "Mezon Bot"
	if useCLI {
		spanName = "tool.mezon_cli_reply"
		toolName = "mezon_cli_reply"
		viaLabel = "mezon-cli"
		out, err = ReplyViaMezonCLI(ctx, s.cfg, rec)
	} else {
		out, err = s.replyViaMezonBot(ctx, rec)
	}
	end := time.Now()

	tracker := s.telemetry.StartRun(ctx, rec.JobID, fmt.Sprintf("pr_review:%s", rec.Project), map[string]any{
		"pipeline": rec.PipelineName,
		"project":  rec.Project,
	})
	tracker.RecordSpan(ctx, spanName, telemetry.SpanTypeTool, start, end, map[string]any{
		"tool.name":  toolName,
		"clan_id":    rec.ClanID,
		"channel_id": rec.ChannelID,
		"message_id": rec.MessageID,
		"cli_output": out,
	}, err)

	if err != nil {
		s.mu.Lock()
		s.cliLastErr = err.Error()
		s.mu.Unlock()
		updated := s.approvals.FinishAction(rec, ApprovalApproved, out, err)
		s.updateSummaryMessage(updated, fmt.Sprintf("⚠️ Gửi reply qua %s thất bại: %v", viaLabel, err))
		return updated, err
	}

	s.mu.Lock()
	s.cliRepliesSent++
	s.cliLastReplyAt = time.Now()
	s.cliLastErr = ""
	s.mu.Unlock()

	updated := s.approvals.FinishAction(rec, ApprovalApproved, out, nil)
	corrID := eventbus.CorrelationIDForJob(rec.PipelineName, rec.Payload)
	eventbus.Default().Publish(
		"mezon_bot.onButtonClick",
		corrID,
		"mezon_bot",
		"rule_pr_3_reply_requester",
		toolName+".replyToMessage",
		fmt.Sprintf("Bấm nút [Trả lời người request] ➔ %s đã reply vào msg %s", viaLabel, rec.MessageID),
		map[string]any{
			"button_action":    "reply_requester",
			"cli_reply_output": out,
			"context_state":    "REPLIED",
		},
	)
	s.updateSummaryMessage(updated, fmt.Sprintf("✅ Đã gửi reply vào channel qua %s thành công!", viaLabel))
	log.Printf("[MezonAssistantBot] Approved & replied via %s for job %s (channel=%s msg=%s)", viaLabel, rec.JobID, rec.ChannelID, rec.MessageID)
	return updated, nil
}

func (s *Service) replyViaMezonBot(_ context.Context, rec *ApprovalRecord) (string, error) {
	if rec.ChannelID == "" {
		return "", fmt.Errorf("missing trigger channel_id in job payload")
	}
	replyText, err := FormatPRReplyText(s.cfg, rec)
	if err != nil {
		return "", err
	}

	clanID := firstNonEmpty(rec.ClanID, s.cfg.MezonTargetClanID, "0")
	mode := int(mezon.StreamModeChannel)
	if rec.Payload != nil {
		switch v := rec.Payload["mode"].(type) {
		case int:
			if v > 0 {
				mode = v
			}
		case int32:
			if v > 0 {
				mode = int(v)
			}
		case float64:
			if int(v) > 0 {
				mode = int(v)
			}
		}
	}
	isPublic := true
	if rec.Payload != nil {
		if b, ok := rec.Payload["is_public"].(bool); ok {
			isPublic = b
		}
	}
	channelType := 0
	if rec.Payload != nil {
		switch v := rec.Payload["channel_type"].(type) {
		case int:
			channelType = v
		case float64:
			channelType = int(v)
		}
	}
	topicID := strVal(rec.Payload, "topic_id", "")

	// For clan channel replies, prefer Shadow Bot (the bot joined to the trigger clan/channel);
	// for DM replies (clan_id=0 / StreamModeDM), prefer Assistant Bot.
	var clients []*mezon.MezonClient
	isDM := clanID == "0" || mode == int(mezon.StreamModeDM)
	if isDM {
		if s.assistantClient != nil {
			clients = append(clients, s.assistantClient)
		}
		if s.shadowClient != nil && s.shadowClient != s.assistantClient {
			clients = append(clients, s.shadowClient)
		}
	} else {
		if s.shadowClient != nil {
			clients = append(clients, s.shadowClient)
		}
		if s.assistantClient != nil && s.assistantClient != s.shadowClient {
			clients = append(clients, s.assistantClient)
		}
	}
	if len(clients) == 0 {
		return "", fmt.Errorf("no connected Mezon bot client available")
	}

	var refs []mezon.MessageRef
	if isNumericID(rec.MessageID) {
		refContentJSON := strVal(rec.Payload, "raw_content", "")
		if refContentJSON == "" {
			if triggerText := strVal(rec.Payload, "trigger_text", ""); triggerText != "" {
				if raw, mErr := json.Marshal(map[string]string{"t": triggerText}); mErr == nil {
					refContentJSON = string(raw)
				}
			}
		}
		hasAttachment := false
		if rec.Payload != nil {
			if ha, ok := rec.Payload["has_attachment"].(bool); ok {
				hasAttachment = ha
			}
		}
		refs = []mezon.MessageRef{{
			MessageRefID:             rec.MessageID,
			HasAttachment:            hasAttachment,
			MessageSenderID:          rec.SenderID,
			MessageSenderUsername:    firstNonEmpty(strVal(rec.Payload, "sender_username", ""), rec.SenderName),
			MessageSenderAvatar:      strVal(rec.Payload, "sender_avatar", ""),
			MessageSenderClanNick:    strVal(rec.Payload, "sender_clan_nick", ""),
			MessageSenderDisplayName: firstNonEmpty(strVal(rec.Payload, "sender_display_name", ""), rec.SenderName),
			Content:                  refContentJSON,
		}}
	}

	sendChunk := func(chunkText string, withRefs bool) (string, error) {
		// If the trigger message is cached on the target client, use native Message.Reply()
		// for the first chunk so every reference/channel/topic field matches Mezon's exact reply semantics.
		if withRefs && isNumericID(rec.MessageID) {
			for _, client := range clients {
				if client == nil || client.Channels == nil {
					continue
				}
				if ch, chErr := client.Channels.Fetch(rec.ChannelID); chErr == nil && ch != nil {
					if origMsg, ok := ch.Messages.Get(rec.MessageID); ok && origMsg != nil {
						if sent, replyErr := origMsg.Reply(mezon.Text(chunkText), nil); replyErr == nil && sent != nil {
							return sent.ID, nil
						}
					}
					if channelType == 0 && ch.ChannelType != 0 {
						channelType = ch.ChannelType
						isPublic = !ch.IsPrivate
					}
				}
			}
		} else {
			for _, client := range clients {
				if client == nil || client.Channels == nil || channelType != 0 {
					continue
				}
				if ch, chErr := client.Channels.Fetch(rec.ChannelID); chErr == nil && ch != nil && ch.ChannelType != 0 {
					channelType = ch.ChannelType
					isPublic = !ch.IsPrivate
					break
				}
			}
		}

		var chunkRefs []mezon.MessageRef
		if withRefs {
			chunkRefs = refs
		}

		var lastErr error
		for _, client := range clients {
			sock := client.Socket()
			if sock == nil {
				continue
			}
			for _, pubTry := range []bool{isPublic, !isPublic} {
				ack, sendErr := sock.WriteChatMessage(mezon.ReplyMessageData{
					ClanID:      clanID,
					ChannelID:   rec.ChannelID,
					ChannelType: channelType,
					Mode:        mode,
					IsPublic:    pubTry,
					Content:     mezon.Text(chunkText),
					References:  chunkRefs,
					TopicID:     topicID,
				})
				if sendErr == nil {
					if ack != nil && ack.MessageId != 0 {
						return strconv.FormatInt(ack.MessageId, 10), nil
					}
					return "0", nil
				}
				lastErr = sendErr
			}
		}

		if lastErr == nil {
			lastErr = fmt.Errorf("bot socket not initialized")
		}
		return "", lastErr
	}

	chunks := SplitTextByMaxBytes(replyText, MaxReplyChunkBytes)
	if len(chunks) == 0 {
		chunks = []string{replyText}
	}
	sentIDs := make([]string, 0, len(chunks))
	for i, chunk := range chunks {
		if i > 0 {
			time.Sleep(150 * time.Millisecond)
		}
		msgID, sendErr := sendChunk(chunk, i == 0)
		if sendErr != nil {
			if len(sentIDs) > 0 {
				return strings.Join(sentIDs, ","), fmt.Errorf("mezon bot reply failed on part %d/%d: %w", i+1, len(chunks), sendErr)
			}
			return "", fmt.Errorf("mezon bot reply failed: %w", sendErr)
		}
		sentIDs = append(sentIDs, msgID)
	}
	if len(sentIDs) == 1 {
		return fmt.Sprintf("replied via mezon bot to msg %s (message_id=%s)", rec.MessageID, sentIDs[0]), nil
	}
	return fmt.Sprintf("replied via mezon bot to msg %s (%d parts: %s)", rec.MessageID, len(sentIDs), strings.Join(sentIDs, ",")), nil
}

func (s *Service) activeMailClient() email.MailboxClient {
	if s.mailClient != nil {
		return s.mailClient
	}
	account := ""
	if s.cfg != nil {
		account = s.cfg.GetEmailSettings().Account
	}
	return email.NewIMAPClient(account)
}

func (s *Service) approveEmailJob(ctx context.Context, rec *ApprovalRecord) (*ApprovalRecord, error) {
	start := time.Now()
	var (
		out string
		err error
	)
	if s.mailClient != nil {
		out, err = email.SendReplyWithClient(ctx, s.mailClient, rec.EmailReplyTo, rec.EmailSubject, rec.EmailDraftReply)
	} else if s.emailIngestor != nil {
		out, err = s.emailIngestor.SendReply(ctx, rec.EmailReplyTo, rec.EmailSubject, rec.EmailDraftReply)
	} else {
		out, err = email.SendReplyWithClient(ctx, s.activeMailClient(), rec.EmailReplyTo, rec.EmailSubject, rec.EmailDraftReply)
	}
	end := time.Now()

	tracker := s.telemetry.StartRun(ctx, rec.JobID, fmt.Sprintf("email_triage:%s", strings.ToLower(rec.EmailCategory)), map[string]any{
		"pipeline": rec.PipelineName,
		"email_id": rec.EmailID,
	})
	tracker.RecordSpan(ctx, "tool.mail_send", telemetry.SpanTypeTool, start, end, map[string]any{
		"tool.name":  "mail_send",
		"to":         rec.EmailReplyTo,
		"subject":    rec.EmailSubject,
		"cli_output": out,
	}, err)

	if err != nil {
		updated := s.approvals.FinishAction(rec, ApprovalApproved, out, err)
		s.updateSummaryMessage(updated, fmt.Sprintf("⚠️ Gửi email qua SMTP thất bại: %v", err))
		return updated, err
	}

	updated := s.approvals.FinishAction(rec, ApprovalApproved, out, nil)
	s.updateSummaryMessage(updated, fmt.Sprintf("✅ Đã gửi email phản hồi tới %s thành công!", rec.EmailReplyTo))
	log.Printf("[MezonAssistantBot] Approved & sent email reply via SMTP for job %s (to=%s)", rec.JobID, rec.EmailReplyTo)
	return updated, nil
}

// ArchiveJob archives an email message natively via IMAP MOVE.
func (s *Service) ArchiveJob(ctx context.Context, jobID string) (*ApprovalRecord, error) {
	rec, err := s.approvals.AcquireAction(jobID, ApprovalArchiving, ApprovalPending, ApprovalFailed, ApprovalApproved)
	if err != nil {
		return rec, err
	}
	if rec.EmailID == "" {
		err := fmt.Errorf("job %q does not have an email_id to archive", jobID)
		return s.approvals.FinishAction(rec, ApprovalArchived, "", err), err
	}

	start := time.Now()
	var out string
	if s.mailClient != nil {
		out, err = email.ArchiveWithClient(ctx, s.mailClient, rec.EmailID)
	} else if s.emailIngestor != nil {
		out, err = s.emailIngestor.Archive(ctx, rec.EmailID)
	} else {
		out, err = email.ArchiveWithClient(ctx, s.activeMailClient(), rec.EmailID)
	}
	end := time.Now()

	tracker := s.telemetry.StartRun(ctx, rec.JobID, fmt.Sprintf("email_triage:%s", strings.ToLower(rec.EmailCategory)), map[string]any{
		"pipeline": rec.PipelineName,
		"email_id": rec.EmailID,
	})
	tracker.RecordSpan(ctx, "tool.mail_archive", telemetry.SpanTypeTool, start, end, map[string]any{
		"tool.name":  "mail_archive",
		"email_id":   rec.EmailID,
		"cli_output": out,
	}, err)

	if err != nil {
		updated := s.approvals.FinishAction(rec, ApprovalArchived, out, err)
		s.updateSummaryMessage(updated, fmt.Sprintf("⚠️ Archive email thất bại: %v", err))
		return updated, err
	}

	updated := s.approvals.FinishAction(rec, ApprovalArchived, out, nil)
	s.updateSummaryMessage(updated, fmt.Sprintf("📦 Đã chuyển email %s vào thư mục Archive!", rec.EmailID))
	log.Printf("[MezonAssistantBot] Archived email %s for job %s", rec.EmailID, jobID)
	return updated, nil
}

// MarkSpamJob moves an email to Spam, adds sender to blocklist, and marks the approval record as SPAM.
func (s *Service) MarkSpamJob(ctx context.Context, jobID string) (*ApprovalRecord, error) {
	rec, err := s.approvals.AcquireAction(jobID, ApprovalMarkingSpam, ApprovalPending, ApprovalFailed, ApprovalApproved)
	if err != nil {
		return rec, err
	}
	if rec.EmailID == "" {
		err := fmt.Errorf("job %q does not have an email_id to mark spam", jobID)
		return s.approvals.FinishAction(rec, ApprovalSpam, "", err), err
	}

	start := time.Now()
	var out string
	if s.mailClient != nil {
		var rulesFile string
		var cache *email.ClassificationCache
		if s.cfg != nil {
			em := s.cfg.GetEmailSettings()
			rulesFile = em.RulesFile
			if em.CacheFile != "" {
				cache = email.NewClassificationCache(em.CacheFile)
			}
		}
		out, err = email.MarkSpamWithClient(ctx, s.mailClient, cache, rulesFile, rec.EmailID, rec.EmailReplyTo)
	} else if s.emailIngestor != nil {
		out, err = s.emailIngestor.MarkSpam(ctx, rec.EmailID, rec.EmailReplyTo)
	} else {
		var rulesFile string
		var cache *email.ClassificationCache
		if s.cfg != nil {
			em := s.cfg.GetEmailSettings()
			rulesFile = em.RulesFile
			if em.CacheFile != "" {
				cache = email.NewClassificationCache(em.CacheFile)
			}
		}
		out, err = email.MarkSpamWithClient(ctx, s.activeMailClient(), cache, rulesFile, rec.EmailID, rec.EmailReplyTo)
	}
	end := time.Now()

	tracker := s.telemetry.StartRun(ctx, rec.JobID, fmt.Sprintf("email_triage:%s", strings.ToLower(rec.EmailCategory)), map[string]any{
		"pipeline": rec.PipelineName,
		"email_id": rec.EmailID,
	})
	tracker.RecordSpan(ctx, "tool.mail_spam", telemetry.SpanTypeTool, start, end, map[string]any{
		"tool.name":  "mail_spam",
		"email_id":   rec.EmailID,
		"sender":     rec.EmailReplyTo,
		"cli_output": out,
	}, err)

	if err != nil {
		updated := s.approvals.FinishAction(rec, ApprovalSpam, out, err)
		s.updateSummaryMessage(updated, fmt.Sprintf("⚠️ Đánh dấu Spam thất bại: %v", err))
		return updated, err
	}

	updated := s.approvals.FinishAction(rec, ApprovalSpam, out, nil)
	corrID := eventbus.CorrelationIDForJob(rec.PipelineName, rec.Payload)
	eventbus.Default().Publish(
		"mezon_bot.onButtonClick",
		corrID,
		"mezon_bot",
		"rule_mail_3_mark_spam",
		"email.markSpam",
		fmt.Sprintf("Bấm nút [🚫 Mark Spam] ➔ Chuyển email %s vào Spam & cập nhật blocklist", rec.EmailID),
		map[string]any{
			"button_action": "spam",
			"email_id":      rec.EmailID,
			"sender":        rec.EmailReplyTo,
			"context_state": "SPAM",
		},
	)
	s.updateSummaryMessage(updated, fmt.Sprintf("🚫 Đã chuyển email %s vào Spam (label AI_Spam)!", rec.EmailID))
	log.Printf("[MezonAssistantBot] Marked email %s as Spam for job %s", rec.EmailID, jobID)
	return updated, nil
}

// ReworkJob invalidates the idempotency cache and queues a fresh run.
func (s *Service) ReworkJob(ctx context.Context, jobID string) (*ApprovalRecord, error) {
	rec, err := s.approvals.AcquireAction(jobID, ApprovalReworking, ApprovalPending, ApprovalFailed)
	if err != nil {
		return rec, err
	}
	fail := func(err error) (*ApprovalRecord, error) {
		updated := s.approvals.FinishAction(rec, ApprovalReworked, "", err)
		s.updateSummaryMessage(updated, fmt.Sprintf("Rework failed: %v", err))
		return updated, err
	}

	if !s.store.Invalidate(rec.IdempotencyKey) {
		return fail(fmt.Errorf("task %s is currently running", rec.IdempotencyKey))
	}
	acquireState, _ := s.store.TryAcquire(rec.IdempotencyKey)
	if acquireState != engine.Acquired {
		return fail(fmt.Errorf("could not re-acquire idempotency lock for %s", rec.IdempotencyKey))
	}

	newJobID := fmt.Sprintf("%s-%d", rec.PipelineName, time.Now().UnixNano())
	newPayload := make(map[string]any, len(rec.Payload)+2)
	for k, v := range rec.Payload {
		newPayload[k] = v
	}
	newPayload["rework_of"] = jobID
	if rec.PipelineName == "email_triage" {
		newPayload["generate_draft"] = true
	}

	newJob := engine.Job{
		ID:             newJobID,
		IdempotencyKey: rec.IdempotencyKey,
		PipelineName:   rec.PipelineName,
		Payload:        newPayload,
		CreatedAt:      time.Now(),
	}

	if err := s.dispatcher.Submit(newJob); err != nil {
		s.store.MarkFailed(rec.IdempotencyKey, err.Error())
		return fail(fmt.Errorf("submit rework job failed: %w", err))
	}

	updated, _ := s.approvals.Update(jobID, func(r *ApprovalRecord) {
		r.Status = ApprovalReworked
		r.ReworkJobID = newJobID
	})
	corrID := eventbus.CorrelationIDForJob(rec.PipelineName, rec.Payload)
	evtSummary := fmt.Sprintf("Bấm nút [Làm lại] ➔ Publish lại sự kiện chạy Agent (Job: %s)", newJobID)
	statusNote := fmt.Sprintf("🔄 Đã kích hoạt chạy lại (Job mới: %s)", newJobID)
	if rec.PipelineName == "email_triage" {
		if rec.EmailDraftReply == "" {
			evtSummary = fmt.Sprintf("Bấm nút [✍️ Tạo Draft Reply] ➔ Kích hoạt Agent soạn thảo email trả lời (Job: %s)", newJobID)
			statusNote = fmt.Sprintf("🤖 Đang chạy Agent tạo Draft Reply (Job mới: %s)...", newJobID)
		} else {
			evtSummary = fmt.Sprintf("Bấm nút [🔄 Soạn lại Draft] ➔ Chạy lại Agent tạo Draft Reply mới (Job: %s)", newJobID)
			statusNote = fmt.Sprintf("🔄 Đã kích hoạt chạy lại Agent soạn Draft (Job mới: %s)", newJobID)
		}
	}
	eventbus.Default().Publish(
		"mezon_bot.onButtonClick",
		corrID,
		"mezon_bot",
		"rule_pr_4_rerun_claude",
		"agent_runner.runProcess",
		evtSummary,
		map[string]any{
			"button_action":  "rerun",
			"generate_draft": rec.PipelineName == "email_triage",
			"job_id":         newJobID,
			"context_state":  "RUNNING_PROCESS",
		},
	)
	s.updateSummaryMessage(updated, statusNote)
	log.Printf("[MezonAssistantBot] Rework triggered for job %s -> new job %s", jobID, newJobID)
	return updated, nil
}

// DismissJob marks the summary as dismissed and removes the action buttons.
func (s *Service) DismissJob(_ context.Context, jobID string) (*ApprovalRecord, error) {
	updated, err := s.approvals.Mutate(jobID, func(r *ApprovalRecord) error {
		if err := requireApprovalStatus(r, ApprovalPending, ApprovalFailed); err != nil {
			return err
		}
		r.Status = ApprovalDismissed
		return nil
	})
	if err != nil {
		return updated, err
	}
	corrID := eventbus.CorrelationIDForJob(updated.PipelineName, updated.Payload)
	eventbus.Default().Publish(
		"mezon_bot.onButtonClick",
		corrID,
		"mezon_bot",
		"rule_pr_5_ignore",
		"context.markIgnored",
		fmt.Sprintf("Bấm nút [Ignore] ➔ Đóng Context %s, không gửi phản hồi", corrID),
		map[string]any{
			"button_action": "ignore",
			"context_state": "IGNORED",
		},
	)
	s.updateSummaryMessage(updated, "🗑️ Đã bỏ qua mục này.")
	log.Printf("[MezonAssistantBot] Dismissed job %s", jobID)
	return updated, nil
}

func (s *Service) applyInlineReplyOverride(jobID, rawExtra string) {
	rawExtra = strings.TrimSpace(rawExtra)
	if rawExtra == "" {
		return
	}
	var extra map[string]any
	if json.Unmarshal([]byte(rawExtra), &extra) != nil {
		return
	}
	edited, ok := extra["reply_content"].(string)
	if !ok || strings.TrimSpace(edited) == "" {
		return
	}
	edited = strings.TrimSpace(edited)
	_, _ = s.approvals.Mutate(jobID, func(r *ApprovalRecord) error {
		if err := requireApprovalStatus(r, ApprovalPending); err != nil {
			return err
		}
		r.DraftContent = edited
		if r.PipelineName == "email_triage" {
			r.EmailDraftReply = edited
		} else {
			r.PRReplyDraft = edited
		}
		EnrichApprovalRecord(r, s.cfg)
		return nil
	})
}

// UpdateDraft updates the draft reply (for email_triage) or review/reply text before approval.
func (s *Service) UpdateDraft(jobID, draft string) (*ApprovalRecord, error) {
	trimmed := strings.TrimSpace(draft)
	updated, err := s.approvals.Mutate(jobID, func(r *ApprovalRecord) error {
		if err := requireApprovalStatus(r, ApprovalPending); err != nil {
			return err
		}
		r.DraftContent = trimmed
		if r.PipelineName == "email_triage" {
			r.EmailDraftReply = trimmed
		} else if r.PRReplyDraft != "" || r.PRSummary != "" {
			r.PRReplyDraft = trimmed
		} else {
			r.Result = trimmed
		}
		EnrichApprovalRecord(r, s.cfg)
		return nil
	})
	if err != nil {
		EnrichApprovalRecord(updated, s.cfg)
		return updated, err
	}
	s.updateSummaryMessage(updated, "✏️ Draft đã được chỉnh sửa từ Workflow Dashboard.")
	return updated, nil
}

func (s *Service) updateSummaryMessage(rec *ApprovalRecord, statusNote string) {
	if rec == nil || s.assistantClient == nil || s.assistantClient.Socket() == nil {
		return
	}
	if rec.SummaryChannelID == "" || rec.SummaryMessageID == "" {
		return
	}
	content := BuildApprovalMessageContent(rec, statusNote)
	_, err := s.assistantClient.Socket().UpdateChannelMessage(mezon.UpdateMessageData{
		ClanID:      "0",
		ChannelID:   rec.SummaryChannelID,
		ChannelType: int(mezon.ChannelTypeDM),
		Mode:        int(mezon.StreamModeDM),
		IsPublic:    false,
		MessageID:   rec.SummaryMessageID,
		Content:     content,
		HideEditted: true,
	})
	if err != nil {
		log.Printf("[MezonAssistantBot] Update summary DM message %s failed: %v", rec.SummaryMessageID, err)
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
