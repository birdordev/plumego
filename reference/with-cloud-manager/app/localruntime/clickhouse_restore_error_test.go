package localruntime

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/delivery"
)

func TestOperationPhaseErrorPhasesHideInternalErrors(t *testing.T) {
	internal := errors.New("private path and command output")
	failed := &delivery.OperationPhaseError{Phase: "upload", Err: internal}
	cleanup := &delivery.OperationPhaseError{Phase: "native_cleanup", Err: internal}
	if got := operationFailurePhases(errors.Join(failed, errors.Join(failed, cleanup))); got != "native_cleanup,upload" {
		t.Fatalf("unexpected phases: %q", got)
	}
}

func TestClickHouseRestoreReportsFailureBeforeSubmittingReceipt(t *testing.T) {
	target, err := url.Parse("https://localhost/connector")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	hash := strings.Repeat("a", 64)
	plan := delivery.ClickHouseRestoreApproval{
		Name: "archive", RecoveryPoint: "snapshot", Source: "app.events", Destination: "recovered.events",
		WindowStart: now.Add(-2 * time.Minute), WindowEnd: now.Add(-time.Minute), FailureAt: now,
		BindingSHA256: hash, ManifestSHA256: hash, MaxRPOMS: 180000, MaxRTOMS: 180000,
		Shards: []delivery.ClickHouseRestoreSummary{{Mode: "full", Target: hash[:12], Artifact: hash[:12]}},
	}
	payload, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	work := OperationWork{Mode: "observe", Operation: &Operation{WriteAuthorizedAt: &now, OperationInput: OperationInput{
		ID: "restore", Plan: OperationPlan{Kind: chRestoreKind, Target: plan.Name, Action: "restore", Resource: plan.Destination,
			Manifest: string(payload), SHA256: digest(payload), ArtifactSHA256: hash},
	}}}
	claim, err := json.Marshal(map[string]OperationWork{"data": work})
	if err != nil {
		t.Fatal(err)
	}
	var logged, sent bool
	a := agent{target: target, transport: leaseTestTransport(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/connector/operation-claim":
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
				Body: io.NopCloser(strings.NewReader(string(claim)))}, nil
		case "/connector/operations/restore/receipt":
			var receipt operationReceiptInput
			if err := json.NewDecoder(req.Body).Decode(&receipt); err != nil {
				t.Error(err)
			}
			if !logged || receipt.Status != operationUncertain || receipt.State != "unverified" {
				t.Errorf("unexpected receipt after logged=%t: %+v", logged, receipt)
			}
			sent = true
			return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: http.NoBody}, nil
		default:
			t.Errorf("unexpected operation path: %s", req.URL.Path)
			return nil, errObservation
		}
	})}
	logError := errors.New("cannot write log")
	done, err := a.runOperation(t.Context(), "agent", func(id, kind, phase string) error {
		logged = id == "restore" && kind == chRestoreKind && phase == "preflight"
		return logError
	})
	var responseError *projecthttp.StatusError
	if !done || !sent || !errors.Is(err, logError) || !errors.As(err, &responseError) || responseError.Status != http.StatusServiceUnavailable {
		t.Fatalf("done=%t sent=%t err=%v", done, sent, err)
	}
}
