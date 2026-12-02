package approval

import (
	"errors"
	"sync"
	"testing"
)

func TestStoreSaveDoesNotOverwrite(t *testing.T) {
	s := NewStore()
	s.Save(&Record{JobID: "j1", Status: Pending, Result: "first"})
	s.Save(&Record{JobID: "j1", Status: Approved, Result: "second"})

	rec, ok := s.Get("j1")
	if !ok {
		t.Fatal("expected record")
	}
	if rec.Status != Pending || rec.Result != "first" {
		t.Fatalf("unexpected record after duplicate Save: %+v", rec)
	}
}

func TestAcquireAndFinishActionRollback(t *testing.T) {
	s := NewStore()
	s.Save(&Record{JobID: "j1", Status: Pending, Result: "draft"})

	prev, err := s.AcquireAction("j1", Sending, Pending)
	if err != nil {
		t.Fatalf("AcquireAction failed: %v", err)
	}
	if prev.Status != Pending {
		t.Fatalf("expected previous status PENDING_APPROVAL, got %s", prev.Status)
	}

	if _, err := s.AcquireAction("j1", Sending, Pending); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict while sending, got %v", err)
	}

	restored := s.FinishAction(prev, Approved, "err-out", errors.New("boom"))
	if restored.Status != Pending || restored.Error != "boom" {
		t.Fatalf("expected rollback to Pending with error, got %+v", restored)
	}

	prev2, err := s.AcquireAction("j1", Sending, Pending)
	if err != nil {
		t.Fatalf("re-acquire failed: %v", err)
	}
	done := s.FinishAction(prev2, Approved, "sent-ok", nil)
	if done.Status != Approved || done.Error != "" || done.ReplyOutput != "sent-ok" {
		t.Fatalf("expected Approved record, got %+v", done)
	}
}

func TestConcurrentAcquireExactlyOnce(t *testing.T) {
	s := NewStore()
	s.Save(&Record{JobID: "j1", Status: Pending})

	const workers = 16
	var wg sync.WaitGroup
	var mu sync.Mutex
	acquired := 0
	conflicts := 0

	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.AcquireAction("j1", Sending, Pending)
			mu.Lock()
			if err == nil {
				acquired++
			} else if errors.Is(err, ErrConflict) {
				conflicts++
			}
			mu.Unlock()
		}()
	}
	wg.Wait()

	if acquired != 1 || conflicts != workers-1 {
		t.Fatalf("expected exactly 1 acquired and %d conflicts, got acquired=%d conflicts=%d", workers-1, acquired, conflicts)
	}
}
