package ingress

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"mework/internal/config"
	"mework/internal/mezonbot"
)

func TestApprovalMutationsRejectInFlightSend(t *testing.T) {
	approvals := mezonbot.NewApprovalStore()
	approvals.Save(&mezonbot.ApprovalRecord{JobID: "sending", Status: mezonbot.ApprovalStatus("SENDING"), PipelineName: "email_triage", EmailID: "mail", EmailDraftReply: "original"})
	service := mezonbot.NewService(&config.Config{}, nil, nil, approvals)
	server := NewServer(nil, nil).WithMezonService(&config.Config{}, service)
	for _, action := range []string{"approve", "archive", "rework", "dismiss", "draft"} {
		t.Run(action, func(t *testing.T) {
			method := http.MethodPost
			if action == "draft" {
				method = http.MethodPut
			}
			req := httptest.NewRequest(method, "/api/v1/approvals/sending/"+action, strings.NewReader(`{"draft":"must not replace"}`))
			rec := httptest.NewRecorder()
			server.Handler().ServeHTTP(rec, req)
			if rec.Code != http.StatusConflict {
				t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
			}
			var body struct {
				Record *mezonbot.ApprovalRecord `json:"record"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if body.Record == nil || body.Record.Status != "SENDING" || body.Record.DraftContent != "original" {
				t.Fatalf("unexpected record: %+v", body.Record)
			}
		})
	}
}
