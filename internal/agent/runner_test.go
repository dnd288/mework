package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func writeFakeAgent(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "fake-agent.sh")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRunSuccessAndStderr(t *testing.T) {
	bin := writeFakeAgent(t, "echo 'review ok'\necho 'minor warn' >&2\n")
	res, err := Run(context.Background(), Request{
		Binary:     bin,
		Prompt:     "test",
		Timeout:    5 * time.Second,
		StreamJSON: false,
	}, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.TrimSpace(res.Output) != "review ok" {
		t.Fatalf("unexpected output: %q", res.Output)
	}
	if res.Stderr != "minor warn" {
		t.Fatalf("unexpected stderr: %q", res.Stderr)
	}
}

func TestRunOnCheckTickAbort(t *testing.T) {
	bin := writeFakeAgent(t, "sleep 5\necho 'should not finish'\n")
	errAbort := errors.New("aborted by check")
	var ticks atomic.Int32

	_, err := Run(context.Background(), Request{
		Binary:        bin,
		Prompt:        "test",
		Timeout:       5 * time.Second,
		CheckInterval: 40 * time.Millisecond,
		OnCheckTick: func(context.Context, time.Duration, int) error {
			if ticks.Add(1) >= 2 {
				return errAbort
			}
			return nil
		},
	}, nil)
	if !errors.Is(err, errAbort) {
		t.Fatalf("expected errAbort, got %v", err)
	}
}

func TestRunTimeout(t *testing.T) {
	bin := writeFakeAgent(t, "sleep 3\n")
	_, err := Run(context.Background(), Request{
		Binary:  bin,
		Prompt:  "test",
		Timeout: 120 * time.Millisecond,
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected timeout error, got %v", err)
	}
}
