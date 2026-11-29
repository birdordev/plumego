package cloudtest

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/internal/delivery"
	"with-cloud-manager/internal/operations"
)

func pitrClientAdmissionEvidence(t *testing.T, sent, received time.Time, admitted operations.Operation) []byte {
	t.Helper()
	start := sent.UTC().Truncate(time.Microsecond)
	data, err := json.Marshal(map[string]any{
		"version": 1, "api_base": "https://cloud-drill.example.test", "tenant": "tenant", "project": "project",
		"manifest_sha256": strings.Repeat("b", 64), "from": start, "until": start.Add(time.Minute), "finished_at": received,
		"samples": []map[string]any{{
			"index": 1, "case": "start", "state": "accepted", "sent_at": sent, "http_round_trip_ms": float64(received.UTC().Sub(sent.UTC())) / float64(time.Millisecond),
			"http_status": http.StatusAccepted, "operation_ids": []string{admitted.ID},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func (r pitrEventReceiver) assertAdmissionArchiveGap(t *testing.T, clientEvidence []byte, cutoff time.Time, id, want string) {
	t.Helper()
	var output bytes.Buffer
	err := commands.RunAdmissionArchiveAudit(t.Context(), delivery.NewAdmissionArchive(r.db), pitrArchiveSource, cutoff, bytes.NewReader(clientEvidence), &output)
	if !errors.Is(err, commands.ErrAdmissionAuditIncomplete) {
		t.Fatalf("expected archive coverage gap, got %v", err)
	}
	var report struct {
		Passed   bool `json:"passed"`
		Findings []struct {
			ID    string `json:"operation_id"`
			State string `json:"state"`
		} `json:"findings"`
	}
	if err := json.Unmarshal(output.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.Passed || len(report.Findings) != 1 || report.Findings[0].ID != id || report.Findings[0].State != want {
		t.Fatalf("archive coverage gap was not preserved: %+v", report)
	}
}
