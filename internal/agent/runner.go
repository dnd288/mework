package agent

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"mework/internal/telemetry"
)

// Request describes a single CLI coding agent invocation.
type Request struct {
	Binary        string
	Prompt        string
	WorkDir       string
	Timeout       time.Duration
	StreamJSON    bool
	BlazoEndpoint string
	CheckInterval time.Duration
	OnCheckTick   func(ctx context.Context, elapsed time.Duration, checkNum int) error
}

// Result contains the captured stdout/stderr and timing from an agent invocation.
type Result struct {
	Output  string
	Stderr  string
	Elapsed time.Duration
}

// Run executes the configured coding agent binary with Blazo stream parsing,
// optional periodic health/precondition checks, and timeout management.
func Run(ctx context.Context, req Request, tracker *telemetry.RunTracker) (Result, error) {
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}

	agentCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	args := telemetry.BuildAgentCommandArgs(req.Binary, req.Prompt, req.StreamJSON)
	cmd := exec.CommandContext(agentCtx, req.Binary, args...)
	if req.WorkDir != "" {
		cmd.Dir = req.WorkDir
	}
	cmd.WaitDelay = 2 * time.Second
	if req.BlazoEndpoint != "" {
		cmd.Env = append(os.Environ(),
			"BLAZO_ENDPOINT="+req.BlazoEndpoint,
			"OTEL_EXPORTER_OTLP_ENDPOINT="+req.BlazoEndpoint,
		)
	}

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return Result{}, fmt.Errorf("create stdout pipe: %w", err)
	}
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf

	startTime := time.Now()
	if err := cmd.Start(); err != nil {
		return Result{}, fmt.Errorf("start agent binary %q: %w", req.Binary, err)
	}

	var tickMu sync.Mutex
	var tickErr error
	doneCh := make(chan struct{})
	tickerDone := make(chan struct{})

	if req.OnCheckTick != nil {
		interval := req.CheckInterval
		if interval <= 0 {
			interval = 30 * time.Second
		}
		go func() {
			defer close(tickerDone)
			ticker := time.NewTicker(interval)
			defer ticker.Stop()
			checkNum := 0
			for {
				select {
				case <-doneCh:
					return
				case t := <-ticker.C:
					checkNum++
					if err := req.OnCheckTick(agentCtx, t.Sub(startTime), checkNum); err != nil {
						tickMu.Lock()
						if tickErr == nil {
							tickErr = err
						}
						tickMu.Unlock()
						cancel()
						return
					}
				}
			}
		}()
	} else {
		close(tickerDone)
	}

	parsedOut, streamErr := telemetry.ProcessAgentStream(agentCtx, stdoutPipe, tracker)
	waitErr := cmd.Wait()
	close(doneCh)
	<-tickerDone

	elapsed := time.Since(startTime).Round(time.Millisecond)
	stderrStr := strings.TrimSpace(stderrBuf.String())
	if stderrStr != "" && tracker != nil {
		tracker.Log(agentCtx, "warn", "Agent stderr: "+stderrStr, "", nil)
	}

	res := Result{
		Output:  parsedOut,
		Stderr:  stderrStr,
		Elapsed: elapsed,
	}

	tickMu.Lock()
	finalTickErr := tickErr
	tickMu.Unlock()
	if finalTickErr != nil {
		return res, finalTickErr
	}

	if waitErr != nil {
		errDetail := parsedOut
		if stderrStr != "" {
			if errDetail != "" {
				errDetail += "\n" + stderrStr
			} else {
				errDetail = stderrStr
			}
		}
		if agentCtx.Err() == context.DeadlineExceeded {
			return res, fmt.Errorf("agent timed out after %s (%s): %w", timeout, errDetail, waitErr)
		}
		return res, fmt.Errorf("agent execution failed (%s): %w", errDetail, waitErr)
	}

	if streamErr != nil {
		return res, fmt.Errorf("agent reported error: %w", streamErr)
	}

	if strings.TrimSpace(res.Output) == "" && stderrStr != "" {
		res.Output = stderrStr
	}

	return res, nil
}
