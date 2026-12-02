package egress

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"time"

	"mework/internal/config"
	"mework/internal/engine"
)

type Notifier struct {
	cfg        *config.Config
	httpClient *http.Client
}

func NewNotifier(cfg *config.Config) *Notifier {
	return &Notifier{
		cfg: cfg,
		httpClient: &http.Client{
			Timeout: 15 * time.Second,
		},
	}
}

type NotificationPayload struct {
	JobID          string `json:"job_id"`
	IdempotencyKey string `json:"idempotency_key"`
	Pipeline       string `json:"pipeline"`
	Status         string `json:"status"`
	Result         string `json:"result,omitempty"`
	Error          string `json:"error,omitempty"`
	Timestamp      string `json:"timestamp"`
}

func (n *Notifier) Notify(job engine.Job, result string, runErr error) {
	status := "SUCCESS"
	errMsg := ""
	if runErr != nil {
		status = "FAILED"
		errMsg = runErr.Error()
	}

	summary := fmt.Sprintf("[Job: %s | Pipeline: %s | Status: %s]\n", job.ID, job.PipelineName, status)
	if runErr != nil {
		summary += fmt.Sprintf("Error: %s\n", errMsg)
	} else {
		summary += fmt.Sprintf("Result:\n%s\n", result)
	}

	log.Printf("[Notifier] %s", summary)

	if n.cfg.LogFilePath != "" {
		if f, err := os.OpenFile(n.cfg.LogFilePath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644); err == nil {
			_, _ = f.WriteString(fmt.Sprintf("=== %s ===\n%s\n", time.Now().Format(time.RFC3339), summary))
			_ = f.Close()
		}
	}

	if n.cfg.NotifierMode == "webhook" && n.cfg.MezonWebhookURL != "" {
		n.sendWebhook(job, status, result, errMsg)
	} else if n.cfg.NotifierMode == "cli" && n.cfg.MezonSendCmd != "" {
		channelID, _ := job.Payload["channel_id"].(string)
		if channelID == "" {
			channelID = "default"
		}
		n.runCLI(channelID, summary)
	}
}

func (n *Notifier) sendWebhook(job engine.Job, status, result, errMsg string) {
	payload := NotificationPayload{
		JobID:          job.ID,
		IdempotencyKey: job.IdempotencyKey,
		Pipeline:       job.PipelineName,
		Status:         status,
		Result:         result,
		Error:          errMsg,
		Timestamp:      time.Now().Format(time.RFC3339),
	}

	body, err := json.Marshal(payload)
	if err != nil {
		log.Printf("[Notifier] marshal webhook payload failed: %v", err)
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.cfg.MezonWebhookURL, bytes.NewReader(body))
	if err != nil {
		log.Printf("[Notifier] create request failed: %v", err)
		return
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := n.httpClient.Do(req)
	if err != nil {
		log.Printf("[Notifier] webhook post failed: %v", err)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		log.Printf("[Notifier] webhook returned status %d", resp.StatusCode)
	}
}

func (n *Notifier) runCLI(channelID, content string) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	cmd := config.SendCmd(ctx, n.cfg.MezonSendCmd, channelID, content)
	out, err := cmd.CombinedOutput()
	if err != nil {
		log.Printf("[Notifier] CLI command failed (%s): %v", string(out), err)
	}
}
