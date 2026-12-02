package approval

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// Status represents an approval lifecycle state. Core provides domain-agnostic
// states below; plugins may introduce custom plugin-scoped statuses (e.g. "ARCHIVED").
type Status string

const (
	Pending   Status = "PENDING_APPROVAL"
	Executing Status = "EXECUTING"
	Sending   Status = "SENDING"
	Reworking Status = "REWORKING"
	Approved  Status = "APPROVED"
	Reworked  Status = "REWORKED"
	Dismissed Status = "DISMISSED"
	Failed    Status = "FAILED"
)

// IsBusyStatus reports whether status represents an in-flight core or plugin transition.
func IsBusyStatus(s Status) bool {
	switch s {
	case Executing, Sending, Reworking:
		return true
	}
	return strings.HasSuffix(string(s), "ING") && s != Pending
}

// ActionButton describes an interactive HITL action exposed to the Dashboard UI.
type ActionButton struct {
	ID              string   `json:"id"`
	Label           string   `json:"label"`
	Variant         string   `json:"variant,omitempty"` // "primary" | "secondary" | "danger"
	Confirm         bool     `json:"confirm,omitempty"`
	RequiresDraft   bool     `json:"requires_draft,omitempty"`
	AllowedStatuses []Status `json:"allowed_statuses,omitempty"`
}

// ErrConflict marks an action rejected by the approval state machine.
var ErrConflict = errors.New("approval state conflict")

type Record struct {
	JobID          string         `json:"job_id"`
	IdempotencyKey string         `json:"idempotency_key"`
	PipelineName   string         `json:"pipeline_name"`
	Status         Status         `json:"status"`
	Payload        map[string]any `json:"payload"`

	// Generic presentation & plugin action metadata consumed by the core Dashboard UI
	IsProcessing bool           `json:"is_processing,omitempty"`
	Title        string         `json:"title,omitempty"`
	Subtitle     string         `json:"subtitle,omitempty"`
	Badge        string         `json:"badge,omitempty"`
	BadgeTone    string         `json:"badge_tone,omitempty"`
	Summary      string         `json:"summary,omitempty"`
	DraftContent string         `json:"draft_content,omitempty"`
	Destination  string         `json:"destination,omitempty"`
	ExternalURL  string         `json:"external_url,omitempty"`
	Metadata     map[string]any `json:"metadata,omitempty"`
	Actions      []ActionButton `json:"actions,omitempty"`

	// Source trigger metadata (from Shadow Bot, Pollers, or Webhook)
	ClanID       string `json:"clan_id,omitempty"`
	ChannelID    string `json:"channel_id,omitempty"`
	ChannelLabel string `json:"channel_label,omitempty"`
	MessageID    string `json:"message_id,omitempty"`
	SenderID     string `json:"sender_id,omitempty"`
	SenderName   string `json:"sender_name,omitempty"`

	// Plugin-internal typed fields retained with json:"-" so plugin packages remain type-safe
	// without leaking domain-specific JSON schema into Core API responses.
	Project            string `json:"-"`
	RepoPath           string `json:"-"`
	PRNumber           int    `json:"-"`
	Branch             string `json:"-"`
	PRURL              string `json:"-"`
	PRSummary          string `json:"-"`
	PRVerdict          string `json:"-"`
	PRCommentsOverview string `json:"-"`
	PRReplyDraft       string `json:"-"`

	EmailID         string `json:"-"`
	EmailMessageID  string `json:"-"`
	EmailCategory   string `json:"-"`
	EmailPriority   string `json:"-"`
	EmailSubject    string `json:"-"`
	EmailFrom       string `json:"-"`
	EmailReplyTo    string `json:"-"`
	EmailReason     string `json:"-"`
	EmailSummary    string `json:"-"`
	EmailDraftReply string `json:"-"`

	SlackThreadTS    string `json:"-"`
	SlackMessageText string `json:"-"`
	SlackPermalink   string `json:"-"`

	// Output
	Result string `json:"result,omitempty"`
	Error  string `json:"error,omitempty"`

	// Bot 2 DM message tracking (for in-place interactive message update)
	SummaryChannelID string    `json:"summary_channel_id,omitempty"`
	SummaryMessageID string    `json:"summary_message_id,omitempty"`
	ReplyOutput      string    `json:"reply_output,omitempty"`
	ReworkJobID      string    `json:"rework_job_id,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

func cloneRecord(r *Record) *Record {
	if r == nil {
		return nil
	}
	cp := *r
	if r.Metadata != nil {
		cp.Metadata = make(map[string]any, len(r.Metadata))
		for k, v := range r.Metadata {
			cp.Metadata[k] = v
		}
	}
	if r.Actions != nil {
		cp.Actions = make([]ActionButton, len(r.Actions))
		for i, a := range r.Actions {
			ca := a
			ca.AllowedStatuses = append([]Status(nil), a.AllowedStatuses...)
			cp.Actions[i] = ca
		}
	}
	return &cp
}

// Store is a concurrency-safe in-memory store for approval records and transitions.
type Store struct {
	mu      sync.RWMutex
	records map[string]*Record
}

func NewStore() *Store {
	return &Store{
		records: make(map[string]*Record),
	}
}

func (s *Store) Save(rec *Record) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Completion notifications must not reset an existing approval or an active send.
	if _, exists := s.records[rec.JobID]; exists {
		return
	}
	s.records[rec.JobID] = cloneRecord(rec)
}

func (s *Store) Get(jobID string) (*Record, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.records[jobID]
	if !ok {
		return nil, false
	}
	return cloneRecord(rec), true
}

func (s *Store) Update(jobID string, fn func(rec *Record)) (*Record, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.records[jobID]
	if !ok {
		return nil, false
	}
	fn(rec)
	rec.UpdatedAt = time.Now()
	return cloneRecord(rec), true
}

func (s *Store) List() []*Record {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*Record, 0, len(s.records))
	for _, r := range s.records {
		out = append(out, cloneRecord(r))
	}
	return out
}

// Mutate checks and changes a record under the same lock. The returned snapshot
// is also captured under that lock, so callers never send a stale draft.
func (s *Store) Mutate(jobID string, fn func(*Record) error) (*Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.records[jobID]
	if !ok {
		return nil, fmt.Errorf("approval record %q not found", jobID)
	}
	err := fn(rec)
	if err == nil {
		rec.UpdatedAt = time.Now()
	}
	return cloneRecord(rec), err
}

// RequireStatus verifies rec.Status matches one of allowed, returning ErrConflict otherwise.
func RequireStatus(rec *Record, allowed ...Status) error {
	for _, status := range allowed {
		if rec.Status == status {
			return nil
		}
	}
	return fmt.Errorf("%w: approval %q is %s; action unavailable", ErrConflict, rec.JobID, rec.Status)
}

// AcquireAction reserves the record and returns its pre-action snapshot. All
// external side effects use that snapshot; failures restore its retryable state.
func (s *Store) AcquireAction(jobID string, processing Status, allowed ...Status) (*Record, error) {
	var previous Status
	rec, err := s.Mutate(jobID, func(r *Record) error {
		if err := RequireStatus(r, allowed...); err != nil {
			return err
		}
		previous = r.Status
		r.Status = processing
		r.Error = ""
		return nil
	})
	if err == nil {
		rec.Status = previous
	}
	return rec, err
}

// FinishAction commits the final status on success or restores previous status on failure.
func (s *Store) FinishAction(previous *Record, status Status, output string, actionErr error) *Record {
	rec, _ := s.Update(previous.JobID, func(r *Record) {
		r.Status = status
		r.ReplyOutput = output
		r.Error = ""
		if actionErr != nil {
			r.Status = previous.Status
			r.Error = actionErr.Error()
			r.ReplyOutput = actionErr.Error()
		}
	})
	return rec
}
