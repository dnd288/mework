package slackwatch

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"mework/internal/config"
	"mework/internal/eventbus"
)

const defaultSlackAPIBase = "https://slack.com/api"

// IncomingMessage represents a newly detected Slack channel message routed to the dashboard & approval inbox.
type IncomingMessage struct {
	JobID         string    `json:"job_id"`
	CorrelationID string    `json:"correlation_id"`
	ChannelID     string    `json:"channel_id"`
	ChannelName   string    `json:"channel_name"`
	MessageTS     string    `json:"message_ts"`
	ThreadTS      string    `json:"thread_ts"`
	SenderID      string    `json:"sender_id"`
	SenderName    string    `json:"sender_name"`
	Text          string    `json:"text"`
	Permalink     string    `json:"permalink,omitempty"`
	WorkspaceName string    `json:"workspace_name,omitempty"`
	Timestamp     time.Time `json:"timestamp"`
}

// SyncResult summarizes one Slack channel polling pass.
type SyncResult struct {
	ChannelsChecked int      `json:"channels_checked"`
	MessagesScanned int      `json:"messages_scanned"`
	MessagesMatched int      `json:"messages_matched"`
	QueuedJobIDs    []string `json:"queued_job_ids"`
	SkippedSeen     int      `json:"skipped_seen"`
	DurationMs      int64    `json:"duration_ms"`
}

type slackMessage struct {
	Type     string `json:"type"`
	Subtype  string `json:"subtype"`
	User     string `json:"user"`
	Username string `json:"username"`
	BotID    string `json:"bot_id"`
	Text     string `json:"text"`
	TS       string `json:"ts"`
	ThreadTS string `json:"thread_ts"`
}

type persistedState struct {
	ChannelLastTS map[string]string    `json:"channel_last_ts,omitempty"`
	SeenKeys      map[string]time.Time `json:"seen_keys,omitempty"`
}

// Ingestor polls Slack channels via conversations.history and emits new messages onto the EventBus.
type Ingestor struct {
	cfg        *config.Config
	httpClient *http.Client
	onMessage  func(IncomingMessage)

	syncMu sync.Mutex
	mu     sync.RWMutex

	channelLastTS map[string]string
	seenKeys      map[string]time.Time

	cachedToken   string
	workspaceName string
	workspaceURL  string
	selfUserID    string
	selfUserName  string
	channelNames  map[string]string
	userNames     map[string]string

	startedAt          time.Time
	nextSyncAt         time.Time
	isSyncing          bool
	syncRunsCount      int
	messagesSeen       int
	messagesMatched    int
	repliesSent        int
	lastSync           *SyncResult
	lastSyncAt         time.Time
	lastSyncErr        string
	lastMessagePreview string

	stopChan chan struct{}
	wg       sync.WaitGroup
}

func NewIngestor(cfg *config.Config, onMessage func(IncomingMessage)) *Ingestor {
	ing := &Ingestor{
		cfg:           cfg,
		httpClient:    &http.Client{Timeout: 15 * time.Second},
		onMessage:     onMessage,
		channelLastTS: make(map[string]string),
		seenKeys:      make(map[string]time.Time),
		channelNames:  make(map[string]string),
		userNames:     make(map[string]string),
		stopChan:      make(chan struct{}),
	}
	ing.loadSeenFile()
	return ing
}

// Start launches the background Slack polling loop. It dynamically observes Config changes.
func (ing *Ingestor) Start() {
	ing.mu.Lock()
	ing.startedAt = time.Now()
	settings := ing.cfg.GetSlackSettings()
	ing.mu.Unlock()

	if settings.Enabled && settings.Token != "" && len(settings.ChannelIDs) > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		if _, err := ing.SyncNow(ctx, 20, true); err != nil {
			log.Printf("[SlackWatch] Initial baseline sync failed: %v", err)
		}
		cancel()
	} else {
		log.Printf("[SlackWatch] Standby (enabled=%v, token_set=%v, channels=%d)",
			settings.Enabled, settings.Token != "", len(settings.ChannelIDs))
	}

	ing.wg.Add(1)
	go func() {
		defer ing.wg.Done()
		var lastPoll time.Time
		if !ing.lastSyncAt.IsZero() {
			lastPoll = ing.lastSyncAt
		}

		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()

		for {
			select {
			case <-ing.stopChan:
				return
			case now := <-ticker.C:
				s := ing.cfg.GetSlackSettings()
				if !s.Enabled || s.Token == "" || len(s.ChannelIDs) == 0 {
					ing.mu.Lock()
					ing.nextSyncAt = time.Time{}
					ing.mu.Unlock()
					continue
				}
				interval := s.PollInterval
				if interval < 5*time.Second {
					interval = 30 * time.Second
				}
				if !lastPoll.IsZero() && now.Sub(lastPoll) < interval {
					ing.mu.Lock()
					ing.nextSyncAt = lastPoll.Add(interval)
					ing.mu.Unlock()
					continue
				}

				lastPoll = now
				ing.mu.Lock()
				ing.nextSyncAt = now.Add(interval)
				ing.mu.Unlock()

				ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
				res, err := ing.SyncNow(ctx, 25, true)
				cancel()
				if err != nil {
					log.Printf("[SlackWatch] Periodic poll failed: %v", err)
				} else if res != nil && res.MessagesMatched > 0 {
					log.Printf("[SlackWatch] Poll matched %d new Slack message(s) across %d channel(s)",
						res.MessagesMatched, res.ChannelsChecked)
				}
			}
		}
	}()
}

func (ing *Ingestor) Stop() {
	select {
	case <-ing.stopChan:
		return
	default:
		close(ing.stopChan)
	}
	ing.wg.Wait()
}

// RecordReplySent increments the sent reply counter after an approved Slack thread reply succeeds.
func (ing *Ingestor) RecordReplySent() {
	ing.mu.Lock()
	ing.repliesSent++
	ing.mu.Unlock()
}

// SyncNow executes one polling pass across all configured Slack channels.
func (ing *Ingestor) SyncNow(ctx context.Context, limit int, baselineIfEmpty bool) (*SyncResult, error) {
	ing.syncMu.Lock()
	defer ing.syncMu.Unlock()

	start := time.Now()
	settings := ing.cfg.GetSlackSettings()
	if strings.TrimSpace(settings.Token) == "" {
		err := fmt.Errorf("missing SLACK_TOKEN")
		ing.recordSyncError(err)
		return nil, err
	}
	if len(settings.ChannelIDs) == 0 {
		err := fmt.Errorf("no Slack channels configured (SLACK_CHANNEL_IDS is empty)")
		ing.recordSyncError(err)
		return nil, err
	}
	if limit <= 0 || limit > 100 {
		limit = 25
	}

	ing.mu.Lock()
	ing.isSyncing = true
	ing.mu.Unlock()
	defer func() {
		ing.mu.Lock()
		ing.isSyncing = false
		ing.mu.Unlock()
	}()

	apiBase := normalizeAPIBase(settings.APIBaseURL)
	if err := ing.ensureAuthInfo(ctx, apiBase, settings.Token); err != nil {
		ing.recordSyncError(err)
		return nil, err
	}

	result := &SyncResult{
		QueuedJobIDs: make([]string, 0),
	}

	for _, channelID := range settings.ChannelIDs {
		channelID = strings.TrimSpace(channelID)
		if channelID == "" {
			continue
		}
		result.ChannelsChecked++

		channelName := ing.resolveChannelName(ctx, apiBase, settings.Token, channelID)

		ing.mu.RLock()
		lastTS := ing.channelLastTS[channelID]
		ing.mu.RUnlock()

		if lastTS == "" && baselineIfEmpty {
			msgs, err := ing.fetchHistory(ctx, apiBase, settings.Token, channelID, "", 1)
			if err != nil {
				ing.recordSyncError(err)
				return nil, fmt.Errorf("channel %s baseline: %w", channelID, err)
			}
			baseline := "0"
			if len(msgs) > 0 && msgs[0].TS != "" {
				baseline = msgs[0].TS
			}
			ing.mu.Lock()
			ing.channelLastTS[channelID] = baseline
			ing.mu.Unlock()
			continue
		}

		oldest := ""
		if lastTS != "" && lastTS != "0" {
			oldest = lastTS
		}
		msgs, err := ing.fetchHistory(ctx, apiBase, settings.Token, channelID, oldest, limit)
		if err != nil {
			ing.recordSyncError(err)
			return nil, fmt.Errorf("channel %s history: %w", channelID, err)
		}

		sort.Slice(msgs, func(i, j int) bool {
			return compareSlackTS(msgs[i].TS, msgs[j].TS) < 0
		})

		maxTS := lastTS
		for _, msg := range msgs {
			result.MessagesScanned++
			if compareSlackTS(msg.TS, maxTS) > 0 {
				maxTS = msg.TS
			}
			if msg.TS == "" {
				continue
			}

			seenKey := channelID + ":" + msg.TS
			ing.mu.RLock()
			_, alreadySeen := ing.seenKeys[seenKey]
			selfUID := ing.selfUserID
			wsName := ing.workspaceName
			wsURL := ing.workspaceURL
			ing.mu.RUnlock()

			if alreadySeen {
				result.SkippedSeen++
				continue
			}

			if !shouldAcceptSlackMessage(msg, settings, selfUID) {
				ing.markSeen(seenKey)
				continue
			}

			senderName := ing.resolveUserName(ctx, apiBase, settings.Token, msg)
			cleanText := strings.TrimSpace(msg.Text)
			threadTS := msg.ThreadTS
			if threadTS == "" {
				threadTS = msg.TS
			}
			jobID := fmt.Sprintf("slack-%s-%s", sanitizeToken(channelID), sanitizeToken(msg.TS))
			corrID := fmt.Sprintf("corr:slack:%s:%s", channelID, msg.TS)
			permalink := buildSlackPermalink(wsURL, channelID, msg.TS)
			msgTime := parseSlackTSTime(msg.TS)

			incoming := IncomingMessage{
				JobID:         jobID,
				CorrelationID: corrID,
				ChannelID:     channelID,
				ChannelName:   channelName,
				MessageTS:     msg.TS,
				ThreadTS:      threadTS,
				SenderID:      msg.User,
				SenderName:    senderName,
				Text:          cleanText,
				Permalink:     permalink,
				WorkspaceName: wsName,
				Timestamp:     msgTime,
			}

			ing.markSeen(seenKey)
			result.MessagesMatched++
			result.QueuedJobIDs = append(result.QueuedJobIDs, jobID)

			summary := fmt.Sprintf("[Slack #%s] %s: %s", channelName, senderName, truncatePreview(cleanText, 90))
			eventbus.Default().Publish(
				"slack.onMessage",
				corrID,
				"slack_watcher",
				"rule_slack_1_on_message",
				"approval_inbox.enqueue",
				summary,
				map[string]any{
					"flow_type":          "slack_message",
					"job_id":             jobID,
					"context_state":      "PENDING_APPROVAL",
					"context_title":      summary,
					"channel_id":         channelID,
					"channel_label":      "#" + channelName,
					"message_id":         msg.TS,
					"slack_thread_ts":    threadTS,
					"sender_id":          msg.User,
					"sender_name":        senderName,
					"slack_message_text": cleanText,
					"slack_permalink":    permalink,
					"workspace_name":     wsName,
				},
			)

			ing.mu.Lock()
			ing.messagesMatched++
			ing.lastMessagePreview = summary
			ing.mu.Unlock()

			if ing.onMessage != nil {
				ing.onMessage(incoming)
			}
		}

		if maxTS != "" && maxTS != lastTS {
			ing.mu.Lock()
			ing.channelLastTS[channelID] = maxTS
			ing.mu.Unlock()
		}
	}

	result.DurationMs = time.Since(start).Milliseconds()

	ing.mu.Lock()
	ing.messagesSeen += result.MessagesScanned
	ing.syncRunsCount++
	ing.lastSync = result
	ing.lastSyncAt = time.Now()
	ing.lastSyncErr = ""
	ing.mu.Unlock()

	ing.saveSeenFile()
	return result, nil
}

// Status returns live connector telemetry for the dashboard snapshot.
func (ing *Ingestor) Status() map[string]any {
	settings := ing.cfg.GetSlackSettings()

	ing.mu.RLock()
	defer ing.mu.RUnlock()

	state := "POLLING_ACTIVE"
	switch {
	case !settings.Enabled:
		state = "PAUSED"
	case ing.isSyncing:
		state = "SYNCING"
	case strings.TrimSpace(settings.Token) == "":
		state = "NO_CREDENTIALS"
	case len(settings.ChannelIDs) == 0:
		state = "NO_CHANNELS"
	case ing.lastSyncErr != "":
		state = "ERROR"
	}

	channelsDetail := make([]map[string]any, 0, len(settings.ChannelIDs))
	for _, cid := range settings.ChannelIDs {
		name := ing.channelNames[cid]
		if name == "" {
			name = cid
		}
		channelsDetail = append(channelsDetail, map[string]any{
			"id":      cid,
			"name":    name,
			"last_ts": ing.channelLastTS[cid],
		})
	}

	out := map[string]any{
		"state":                state,
		"enabled":              settings.Enabled,
		"poll_interval":        settings.PollInterval.String(),
		"workspace_name":       ing.workspaceName,
		"user_name":            ing.selfUserName,
		"user_id":              ing.selfUserID,
		"channels_count":       len(settings.ChannelIDs),
		"channels_detail":      channelsDetail,
		"require_mention":      settings.RequireMention,
		"keywords":             settings.Keywords,
		"ignore_bot_messages":  settings.IgnoreBotMessages,
		"messages_seen":        ing.messagesSeen,
		"messages_matched":     ing.messagesMatched,
		"replies_sent":         ing.repliesSent,
		"sync_runs_count":      ing.syncRunsCount,
		"last_message_preview": ing.lastMessagePreview,
		"last_error":           ing.lastSyncErr,
	}
	if !ing.startedAt.IsZero() {
		out["started_at"] = ing.startedAt.Format(time.RFC3339)
	}
	if !ing.lastSyncAt.IsZero() {
		out["last_sync_at"] = ing.lastSyncAt.Format(time.RFC3339)
	}
	if !ing.nextSyncAt.IsZero() {
		out["next_sync_at"] = ing.nextSyncAt.Format(time.RFC3339)
	}
	if ing.lastSync != nil {
		out["last_sync_result"] = ing.lastSync
	}
	return out
}

// PostThreadReply posts a reply into a Slack channel thread via chat.postMessage.
func PostThreadReply(ctx context.Context, apiBaseURL, token, channelID, threadTS, text string) (string, error) {
	token = strings.TrimSpace(token)
	channelID = strings.TrimSpace(channelID)
	text = strings.TrimSpace(text)
	if token == "" {
		return "", fmt.Errorf("missing SLACK_TOKEN")
	}
	if channelID == "" {
		return "", fmt.Errorf("missing Slack channel_id")
	}
	if text == "" {
		return "", fmt.Errorf("Slack reply content is empty")
	}

	bodyMap := map[string]any{
		"channel": channelID,
		"text":    text,
	}
	if strings.TrimSpace(threadTS) != "" {
		bodyMap["thread_ts"] = strings.TrimSpace(threadTS)
	}
	rawBody, err := json.Marshal(bodyMap)
	if err != nil {
		return "", err
	}

	endpoint := normalizeAPIBase(apiBaseURL) + "/chat.postMessage"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json; charset=utf-8")

	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("slack chat.postMessage request failed: %w", err)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("read slack response: %w", err)
	}
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("slack chat.postMessage HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
	}

	var parsed struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
		TS    string `json:"ts"`
	}
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		return "", fmt.Errorf("decode slack chat.postMessage response: %w", err)
	}
	if !parsed.OK {
		return "", fmt.Errorf("slack chat.postMessage failed: %s", firstNonEmpty(parsed.Error, "unknown_error"))
	}
	return fmt.Sprintf("posted to Slack channel %s (ts=%s)", channelID, parsed.TS), nil
}

func (ing *Ingestor) ensureAuthInfo(ctx context.Context, apiBase, token string) error {
	ing.mu.RLock()
	cached := ing.cachedToken == token && ing.selfUserID != ""
	ing.mu.RUnlock()
	if cached {
		return nil
	}

	var resp struct {
		OK     bool   `json:"ok"`
		Error  string `json:"error"`
		Team   string `json:"team"`
		User   string `json:"user"`
		UserID string `json:"user_id"`
		URL    string `json:"url"`
	}
	if err := ing.slackGet(ctx, apiBase+"/auth.test", token, nil, &resp); err != nil {
		return err
	}
	if !resp.OK {
		return fmt.Errorf("slack auth.test failed: %s", firstNonEmpty(resp.Error, "unknown_error"))
	}

	ing.mu.Lock()
	ing.cachedToken = token
	ing.workspaceName = resp.Team
	ing.workspaceURL = strings.TrimRight(resp.URL, "/")
	ing.selfUserID = resp.UserID
	ing.selfUserName = resp.User
	ing.mu.Unlock()
	return nil
}

func (ing *Ingestor) resolveChannelName(ctx context.Context, apiBase, token, channelID string) string {
	ing.mu.RLock()
	name := ing.channelNames[channelID]
	ing.mu.RUnlock()
	if name != "" {
		return name
	}

	q := url.Values{}
	q.Set("channel", channelID)
	var resp struct {
		OK      bool `json:"ok"`
		Channel struct {
			Name string `json:"name"`
		} `json:"channel"`
	}
	if err := ing.slackGet(ctx, apiBase+"/conversations.info", token, q, &resp); err == nil && resp.OK && resp.Channel.Name != "" {
		ing.mu.Lock()
		ing.channelNames[channelID] = resp.Channel.Name
		ing.mu.Unlock()
		return resp.Channel.Name
	}
	return channelID
}

func (ing *Ingestor) resolveUserName(ctx context.Context, apiBase, token string, msg slackMessage) string {
	if msg.User == "" {
		return firstNonEmpty(msg.Username, msg.BotID, "unknown")
	}

	ing.mu.RLock()
	cached := ing.userNames[msg.User]
	ing.mu.RUnlock()
	if cached != "" {
		return cached
	}

	q := url.Values{}
	q.Set("user", msg.User)
	var resp struct {
		OK   bool `json:"ok"`
		User struct {
			Name     string `json:"name"`
			RealName string `json:"real_name"`
			Profile  struct {
				DisplayName string `json:"display_name"`
				RealName    string `json:"real_name"`
			} `json:"profile"`
		} `json:"user"`
	}
	if err := ing.slackGet(ctx, apiBase+"/users.info", token, q, &resp); err == nil && resp.OK {
		resolved := firstNonEmpty(resp.User.Profile.DisplayName, resp.User.RealName, resp.User.Profile.RealName, resp.User.Name, msg.User)
		ing.mu.Lock()
		ing.userNames[msg.User] = resolved
		ing.mu.Unlock()
		return resolved
	}
	return firstNonEmpty(msg.Username, msg.User)
}

func (ing *Ingestor) fetchHistory(ctx context.Context, apiBase, token, channelID, oldest string, limit int) ([]slackMessage, error) {
	q := url.Values{}
	q.Set("channel", channelID)
	q.Set("limit", strconv.Itoa(limit))
	if oldest != "" {
		q.Set("oldest", oldest)
		q.Set("inclusive", "false")
	}

	var resp struct {
		OK       bool           `json:"ok"`
		Error    string         `json:"error"`
		Messages []slackMessage `json:"messages"`
	}
	if err := ing.slackGet(ctx, apiBase+"/conversations.history", token, q, &resp); err != nil {
		return nil, err
	}
	if !resp.OK {
		return nil, fmt.Errorf("slack conversations.history failed: %s", firstNonEmpty(resp.Error, "unknown_error"))
	}
	return resp.Messages, nil
}

func (ing *Ingestor) slackGet(ctx context.Context, endpoint, token string, query url.Values, out any) error {
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := ing.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		return fmt.Errorf("slack HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return json.Unmarshal(body, out)
}

func shouldAcceptSlackMessage(msg slackMessage, settings config.SlackSettings, selfUserID string) bool {
	if strings.TrimSpace(msg.Text) == "" {
		return false
	}
	if isIgnoredSlackSubtype(msg.Subtype) {
		return false
	}
	if settings.IgnoreBotMessages && (msg.BotID != "" || msg.Subtype == "bot_message") {
		return false
	}
	if selfUserID != "" && msg.User == selfUserID {
		return false
	}

	if !settings.RequireMention && len(settings.Keywords) == 0 {
		return true
	}

	lowerText := strings.ToLower(msg.Text)
	if settings.RequireMention {
		watchUID := firstNonEmpty(settings.WatchUserID, selfUserID)
		if watchUID != "" && strings.Contains(msg.Text, "<@"+watchUID+">") {
			return true
		}
		if owner := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(settings.OwnerUsername)), "@"); owner != "" {
			if strings.Contains(lowerText, "@"+owner) {
				return true
			}
		}
	}
	for _, kw := range settings.Keywords {
		kw = strings.ToLower(strings.TrimSpace(kw))
		if kw != "" && strings.Contains(lowerText, kw) {
			return true
		}
	}
	return false
}

func isIgnoredSlackSubtype(subtype string) bool {
	switch subtype {
	case "", "thread_broadcast", "file_share", "me_message":
		return false
	case "bot_message":
		return false // handled explicitly by IgnoreBotMessages
	default:
		return true
	}
}

func (ing *Ingestor) recordSyncError(err error) {
	if err == nil {
		return
	}
	ing.mu.Lock()
	ing.lastSyncErr = err.Error()
	ing.mu.Unlock()
}

func (ing *Ingestor) markSeen(key string) {
	ing.mu.Lock()
	ing.seenKeys[key] = time.Now()
	ing.mu.Unlock()
}

func (ing *Ingestor) loadSeenFile() {
	path := ing.cfg.GetSlackSettings().SeenFile
	if path == "" {
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var st persistedState
	if err := json.Unmarshal(raw, &st); err != nil {
		return
	}
	ing.mu.Lock()
	for k, v := range st.ChannelLastTS {
		if k != "" && v != "" {
			ing.channelLastTS[k] = v
		}
	}
	cutoff := time.Now().Add(-7 * 24 * time.Hour)
	for k, ts := range st.SeenKeys {
		if ts.After(cutoff) {
			ing.seenKeys[k] = ts
		}
	}
	ing.mu.Unlock()
}

func (ing *Ingestor) saveSeenFile() {
	path := ing.cfg.GetSlackSettings().SeenFile
	if path == "" {
		return
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		_ = os.MkdirAll(dir, 0755)
	}

	cutoff := time.Now().Add(-7 * 24 * time.Hour)
	ing.mu.Lock()
	st := persistedState{
		ChannelLastTS: make(map[string]string, len(ing.channelLastTS)),
		SeenKeys:      make(map[string]time.Time, len(ing.seenKeys)),
	}
	for k, v := range ing.channelLastTS {
		st.ChannelLastTS[k] = v
	}
	for k, ts := range ing.seenKeys {
		if ts.After(cutoff) {
			st.SeenKeys[k] = ts
		} else {
			delete(ing.seenKeys, k)
		}
	}
	ing.mu.Unlock()

	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return
	}
	tmp := path + ".tmp"
	if os.WriteFile(tmp, data, 0644) == nil {
		_ = os.Rename(tmp, path)
	}
}

func normalizeAPIBase(base string) string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base == "" {
		return defaultSlackAPIBase
	}
	return base
}

func compareSlackTS(a, b string) int {
	if a == b {
		return 0
	}
	if a == "" {
		return -1
	}
	if b == "" {
		return 1
	}
	fa, errA := strconv.ParseFloat(a, 64)
	fb, errB := strconv.ParseFloat(b, 64)
	if errA == nil && errB == nil {
		if fa < fb {
			return -1
		}
		if fa > fb {
			return 1
		}
		return 0
	}
	return strings.Compare(a, b)
}

func parseSlackTSTime(ts string) time.Time {
	secStr, _, _ := strings.Cut(ts, ".")
	if sec, err := strconv.ParseInt(secStr, 10, 64); err == nil && sec > 0 {
		return time.Unix(sec, 0)
	}
	return time.Now()
}

func buildSlackPermalink(workspaceURL, channelID, ts string) string {
	if workspaceURL == "" || channelID == "" || ts == "" {
		return ""
	}
	return fmt.Sprintf("%s/archives/%s/p%s", strings.TrimRight(workspaceURL, "/"), channelID, strings.ReplaceAll(ts, ".", ""))
}

func sanitizeToken(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

func truncatePreview(s string, max int) string {
	runes := []rune(strings.TrimSpace(s))
	if len(runes) <= max {
		return string(runes)
	}
	return string(runes[:max]) + "…"
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
