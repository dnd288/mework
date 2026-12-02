package engine

import (
	"sync"
	"time"
)

type JobStatus string

const (
	StatusPending JobStatus = "PENDING"
	StatusRunning JobStatus = "RUNNING"
	StatusSuccess JobStatus = "SUCCESS"
	StatusFailed  JobStatus = "FAILED"
)

type Record struct {
	Status    JobStatus
	Result    string
	Error     string
	UpdatedAt time.Time
}

type AcquireResult int

const (
	Acquired AcquireResult = iota
	AlreadyRunning
	CachedSuccess
)

type Store struct {
	mu  sync.RWMutex
	ttl time.Duration
	rec map[string]*Record
}

func NewStore(ttl time.Duration) *Store {
	return &Store{
		ttl: ttl,
		rec: make(map[string]*Record),
	}
}

func (s *Store) TryAcquire(key string) (AcquireResult, string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	entry, exists := s.rec[key]
	now := time.Now()

	if exists {
		if entry.Status == StatusRunning || entry.Status == StatusPending {
			return AlreadyRunning, ""
		}
		if entry.Status == StatusSuccess && now.Sub(entry.UpdatedAt) < s.ttl {
			return CachedSuccess, entry.Result
		}
	}

	s.rec[key] = &Record{
		Status:    StatusPending,
		UpdatedAt: now,
	}
	return Acquired, ""
}

func (s *Store) MarkRunning(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if entry, exists := s.rec[key]; exists {
		entry.Status = StatusRunning
		entry.UpdatedAt = time.Now()
	}
}

func (s *Store) MarkSuccess(key string, result string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.rec[key] = &Record{
		Status:    StatusSuccess,
		Result:    result,
		UpdatedAt: time.Now(),
	}
}

func (s *Store) MarkFailed(key string, errMsg string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.rec[key] = &Record{
		Status:    StatusFailed,
		Error:     errMsg,
		UpdatedAt: time.Now(),
	}
}

func (s *Store) Get(key string) (*Record, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	entry, exists := s.rec[key]
	if !exists {
		return nil, false
	}
	copied := *entry
	return &copied, true
}

// Invalidate removes a completed/failed record so a task can be reworked immediately.
// Returns false if the task is currently pending or running.
func (s *Store) Invalidate(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	entry, exists := s.rec[key]
	if !exists {
		return true
	}
	if entry.Status == StatusPending || entry.Status == StatusRunning {
		return false
	}
	delete(s.rec, key)
	return true
}
