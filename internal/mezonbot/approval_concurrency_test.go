package mezonbot

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/quangledang23/mezon-sdk-go/rtapi"

	"mework/internal/config"
	"mework/internal/email"
	"mework/internal/engine"
)

type concurrencyMailClient struct {
	address string
}

func (c *concurrencyMailClient) dialAndWait(ctx context.Context, args []string, body string) error {
	conn, err := net.Dial("tcp", c.address)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := json.NewEncoder(conn).Encode(struct {
		Args []string
		Body string
	}{args, body}); err != nil {
		return err
	}
	var release [1]byte
	if _, err := io.ReadFull(conn, release[:]); err != nil {
		return err
	}
	if release[0] != 0 {
		return errors.New("controlled transport failure")
	}
	return nil
}

func (c *concurrencyMailClient) AccountID() string          { return "test:acct" }
func (c *concurrencyMailClient) AccountInfo() email.AccountConfig { return email.AccountConfig{AccountID: "test:acct"} }
func (c *concurrencyMailClient) EnsureStandardFolders(context.Context) ([]string, error) { return nil, nil }
func (c *concurrencyMailClient) LoadMessages(context.Context, string, int, int) ([]email.EmailMessage, error) {
	return nil, nil
}
func (c *concurrencyMailClient) ReadMessage(context.Context, string) (string, string, error) {
	return "", "", nil
}
func (c *concurrencyMailClient) ApplyLabels(context.Context, map[string]string) (map[string]int, error) {
	return nil, nil
}
func (c *concurrencyMailClient) ModifyMessages(context.Context, []string, []string, []string) error { return nil }
func (c *concurrencyMailClient) MoveMessage(ctx context.Context, id, targetLogicalFolder, imapLabel string) error {
	return c.dialAndWait(ctx, []string{"mail", strings.ToLower(targetLogicalFolder), id, "--execute"}, imapLabel)
}
func (c *concurrencyMailClient) SendEmail(ctx context.Context, to, subject, body string) error {
	return c.dialAndWait(ctx, []string{"mail", "send", "--to", to, "--subject", subject, "--execute"}, body+"\n")
}

// TestApprovalCLIProcess is a real subprocess transport double: each CLI
// invocation reports its arguments/body, then blocks until the test releases it.
func TestApprovalCLIProcess(t *testing.T) {
	address := os.Getenv("APPROVAL_TEST_CLI_ADDRESS")
	if address == "" {
		return
	}
	conn, err := net.Dial("tcp", address)
	if err != nil {
		os.Exit(2)
	}
	defer conn.Close()
	body := ""
	if os.Getenv("APPROVAL_TEST_EMAIL") == "1" {
		raw, err := io.ReadAll(os.Stdin)
		if err != nil {
			os.Exit(3)
		}
		body = string(raw)
	}
	if err := json.NewEncoder(conn).Encode(struct {
		Args []string
		Body string
	}{os.Args, body}); err != nil {
		os.Exit(4)
	}
	var release [1]byte
	if _, err := io.ReadFull(conn, release[:]); err != nil {
		os.Exit(5)
	}
	if release[0] != 0 {
		os.Stderr.WriteString("controlled transport failure")
		os.Exit(1)
	}
	os.Stdout.WriteString(`{"ok":true,"message_id":123}`)
	os.Exit(0)
}

type approvalCLI struct {
	listener net.Listener
	calls chan net.Conn
}

func setupApprovalCLI(t *testing.T, pipeline string) (*Service, *ApprovalStore, *approvalCLI) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	t.Setenv("APPROVAL_TEST_CLI_ADDRESS", listener.Addr().String())
	if pipeline == "email_triage" {
		t.Setenv("APPROVAL_TEST_EMAIL", "1")
	} else {
		t.Setenv("APPROVAL_TEST_EMAIL", "0")
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cliPath := filepath.Join(t.TempDir(), "approval-cli")
	quoted := "'" + strings.ReplaceAll(executable, "'", "'\"'\"'") + "'"
	if err := os.WriteFile(cliPath, []byte("#!/bin/sh\nexec "+quoted+" -test.run=^TestApprovalCLIProcess$ -- \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	cli := &approvalCLI{listener: listener, calls: make(chan net.Conn, 16)}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			conn.SetDeadline(time.Now().Add(10 * time.Second))
			cli.calls <- conn
		}
	}()
	store := engine.NewStore(time.Minute)
	approvals := NewApprovalStore()
	approvals.Save(&ApprovalRecord{
		JobID: "job", IdempotencyKey: "key", PipelineName: pipeline, Status: ApprovalPending,
		ChannelID: "22", MessageID: "33", Result: "original review", EmailID: "1:INBOX",
		EmailReplyTo: "test@example.invalid", EmailSubject: "test", EmailDraftReply: "original draft",
	})
	svc := NewService(&config.Config{MezonCLIBin: cliPath}, nil, store, approvals).
		WithMailClient(&concurrencyMailClient{address: listener.Addr().String()})
	return svc, approvals, cli
}

func (cli *approvalCLI) awaitCall(t *testing.T, pipeline string) net.Conn {
	t.Helper()
	select {
	case conn := <-cli.calls:
		t.Cleanup(func() { conn.Close() })
		var call struct {
			Args []string
			Body string
		}
		if err := json.NewDecoder(conn).Decode(&call); err != nil {
			t.Fatal(err)
		}
		args := strings.Join(call.Args, " ")
		if pipeline == "email_triage" {
			if !strings.Contains(args, "send") || !strings.Contains(args, "--execute") || call.Body != "original draft\n" {
				t.Fatalf("unexpected email invocation: %+v", call)
			}
		} else if pipeline == "archive" {
			if !strings.Contains(args, "archive 1:INBOX") || !strings.Contains(args, "--execute") {
				t.Fatalf("unexpected archive invocation: %+v", call)
			}
		} else if !strings.Contains(args, "reply_to_message") || !strings.Contains(args, "original review") {
			t.Fatalf("unexpected PR invocation: %+v", call)
		}
		return conn
	case <-time.After(5 * time.Second):
		t.Fatal("outbound CLI did not start")
		return nil
	}
}

func TestApprovalConcurrentSendExactlyOnce(t *testing.T) {
	for _, pipeline := range []string{"pr_review", "email_triage"} {
		t.Run(pipeline, func(t *testing.T) {
			svc, store, cli := setupApprovalCLI(t, pipeline)
			done := make(chan struct{})
			go func() {
				defer close(done)
				svc.handleButtonClick(&rtapi.MessageButtonClicked{ButtonId: ButtonPrefixApprove + "job"})
			}()
			conn := cli.awaitCall(t, pipeline)
			// The chat action owns the send. The same API used by HTTP must reject
			// every competing send and mutation without reaching a second CLI.
			actions := []func() error{
				func() error { _, err := svc.ApproveJob(context.Background(), "job"); return err },
				func() error { _, err := svc.UpdateDraft("job", "changed"); return err },
				func() error { _, err := svc.ArchiveJob(context.Background(), "job"); return err },
				func() error { _, err := svc.ReworkJob(context.Background(), "job"); return err },
				func() error { _, err := svc.DismissJob(context.Background(), "job"); return err },
			}
			for _, action := range actions {
				if err := action(); !errors.Is(err, ErrApprovalConflict) {
					t.Fatalf("expected conflict during send, got %v", err)
				}
			}
			store.Save(&ApprovalRecord{JobID: "job", Status: ApprovalPending, Result: "replacement"})
			rec, _ := store.Get("job")
			if rec.Status != ApprovalSending || rec.Result != "original review" || rec.EmailDraftReply != "original draft" {
				t.Fatalf("in-flight record mutated: %+v", rec)
			}
			if len(BuildApprovalMessageContent(rec, "").Components) != 0 {
				t.Fatal("processing card exposes action buttons")
			}
			if _, err := conn.Write([]byte{0}); err != nil {
				t.Fatal(err)
			}
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("send did not complete")
			}
			for _, action := range []func() error{actions[0], actions[1], actions[3], actions[4]} {
				if err := action(); !errors.Is(err, ErrApprovalConflict) {
					t.Fatalf("approved record reopened: %v", err)
				}
			}
			svc.handleButtonClick(&rtapi.MessageButtonClicked{ButtonId: ButtonPrefixApprove + "job"})
			rec, _ = store.Get("job")
			if rec.Status != ApprovalApproved {
				t.Fatalf("send not committed: %+v", rec)
			}
			select {
			case <-cli.calls:
				t.Fatal("duplicate outbound CLI invocation")
			default:
			}
		})
	}
}

func TestApprovalSendFailureRestoresRetry(t *testing.T) {
	for _, pipeline := range []string{"pr_review", "email_triage"} {
		t.Run(pipeline, func(t *testing.T) {
			svc, store, cli := setupApprovalCLI(t, pipeline)
			for attempt := range 2 {
				done := make(chan error, 1)
				go func() { _, err := svc.ApproveJob(context.Background(), "job"); done <- err }()
				conn := cli.awaitCall(t, pipeline)
				code := byte(1 - attempt)
				if _, err := conn.Write([]byte{code}); err != nil {
					t.Fatal(err)
				}
				var err error
				select {
				case err = <-done:
				case <-time.After(5 * time.Second):
					t.Fatal("send did not finish")
				}
				rec, _ := store.Get("job")
				if attempt == 0 {
					if err == nil || rec.Status != ApprovalPending || !strings.Contains(rec.Error, "controlled transport failure") {
						t.Fatalf("failure lost retryability/error: %+v, %v", rec, err)
					}
				} else if err != nil || rec.Status != ApprovalApproved || rec.Error != "" {
					t.Fatalf("retry failed: %+v, %v", rec, err)
				}
			}
		})
	}
}

func TestReworkQueueFailureRestoresApproval(t *testing.T) {
	store := engine.NewStore(time.Minute)
	dispatcher := engine.NewDispatcher(1, store, nil, nil)
	for range 100 {
		if err := dispatcher.Submit(engine.Job{}); err != nil {
			t.Fatal(err)
		}
	}
	approvals := NewApprovalStore()
	approvals.Save(&ApprovalRecord{JobID: "job", IdempotencyKey: "key", Status: ApprovalPending, PipelineName: "pr_review"})
	svc := NewService(&config.Config{}, dispatcher, store, approvals)
	for range 2 {
		rec, err := svc.ReworkJob(context.Background(), "job")
		if err == nil || rec.Status != ApprovalPending || !strings.Contains(rec.Error, "worker queue full") {
			t.Fatalf("rework failure not visible/retryable: %+v, %v", rec, err)
		}
		cached, ok := store.Get("key")
		if !ok || cached.Status != engine.StatusFailed {
			t.Fatalf("failed queue submission left idempotency locked: %+v", cached)
		}
	}
}

func TestArchiveFailurePreservesApprovedNoResend(t *testing.T) {
	svc, store, cli := setupApprovalCLI(t, "email_triage")
	store.Update("job", func(rec *ApprovalRecord) { rec.Status = ApprovalApproved })
	for attempt := range 2 {
		done := make(chan error, 1)
		go func() { _, err := svc.ArchiveJob(context.Background(), "job"); done <- err }()
		conn := cli.awaitCall(t, "archive")
		if _, err := svc.ApproveJob(context.Background(), "job"); !errors.Is(err, ErrApprovalConflict) {
			t.Fatalf("send allowed while archiving: %v", err)
		}
		if _, err := conn.Write([]byte{byte(1 - attempt)}); err != nil {
			t.Fatal(err)
		}
		var err error
		select {
		case err = <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("archive did not finish")
		}
		rec, _ := store.Get("job")
		if attempt == 0 {
			if err == nil || rec.Status != ApprovalApproved || rec.Error == "" {
				t.Fatalf("archive failure lost approved state/error: %+v, %v", rec, err)
			}
		} else if err != nil || rec.Status != ApprovalArchived || rec.Error != "" {
			t.Fatalf("archive retry failed: %+v, %v", rec, err)
		}
		if _, err := svc.ApproveJob(context.Background(), "job"); !errors.Is(err, ErrApprovalConflict) {
			t.Fatalf("archive transition allowed resend: %v", err)
		}
	}
}
