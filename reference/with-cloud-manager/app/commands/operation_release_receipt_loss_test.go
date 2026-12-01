package commands

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestOperationReleaseRequiresReceiptLossReadback(t *testing.T) {
	for _, fault := range []string{"", "signed-receipt", "history-before-migration", "missing-observation", "second-observation",
		"accepted-receipt", "missing-receipt-flag", "terminal-reason", "time-inversion", "unstamped-dispatch", "no-revision-policy", "unapproved-target"} {
		t.Run(fault, func(t *testing.T) {
			f := newReceiptLossReleaseFixture(t)
			switch fault {
			case "signed-receipt":
				f.records[0].ProviderRequestID = "contradictory-receipt"
			case "no-revision-policy":
				f.policy.RequireWorkerRevision = false
			case "unapproved-target":
				f.policy.Cases[0].Target = nil
			}
			report, err := f.run(t, serveReleaseFixture(t, f, receiptLossLedgerFixture(f, fault)), nil, nil)
			switch fault {
			case "":
				if err != nil || !report.Passed || len(report.Cases) != 2 || !report.Cases[0].Passed {
					t.Fatalf("verified readback was rejected: %+v, %v", report.Cases, err)
				}
			case "signed-receipt", "no-revision-policy", "unapproved-target":
				if err == nil || report.Version != 0 {
					t.Fatalf("unapproved evidence was accepted: %+v, %v", report.Cases, err)
				}
			default:
				issue := "receipt_loss_readback_unverified"
				if fault == "unstamped-dispatch" {
					issue = "dispatch_worker_revision_unverified"
				}
				if err == nil || report.Passed || len(report.Cases) != 2 || len(report.Cases[0].Issues) != 1 || report.Cases[0].Issues[0] != issue {
					t.Fatalf("invalid readback evidence: %+v, %v", report.Cases, err)
				}
			}
		})
	}
}

func newReceiptLossReleaseFixture(t *testing.T) releaseGateFixture {
	t.Helper()
	f := newReleaseGateFixture(t)
	f.policy.RequireAPIRevision, f.policy.RequireWorkerRevision = true, true
	f.policy.Cases[0].RequireReceiptLossReadback = true
	f.policy.Cases[0].Target = &releaseOperationTarget{AssetID: f.records[0].AssetID, ResourceKind: provider.Instance}
	f.records[0].ProviderRequestID = ""
	f.headers = func(_ *http.Request, h http.Header) { h.Set(models.BuildRevisionHeader, f.policy.Revision) }
	return f
}

func receiptLossLedgerFixture(f releaseGateFixture, fault string) func(*http.Request, any) (int, any) {
	return func(r *http.Request, data any) (int, any) {
		if !strings.Contains(r.URL.Path, "/op-succeeded") {
			return http.StatusOK, data
		}
		noReceipt := false
		switch value := data.(type) {
		case operations.Operation:
			value.ResourceKind, value.OutcomeReason = provider.Instance, "desired_state_observed"
			if fault == "terminal-reason" {
				value.OutcomeReason = "manually_resolved"
			}
			data = value
		case operations.EventPage:
			event := &value.Events[0]
			if event.Status == "applying" {
				if fault != "history-before-migration" {
					event.PowerEvidence = &operations.OperationEventPowerEvidence{OutcomeReason: "dispatch_recorded", ProviderReceiptPresent: &noReceipt}
				}
				if fault == "unstamped-dispatch" {
					event.DispatchWorkerRevision = ""
				}
				if fault == "time-inversion" {
					event.RecordedAt = event.RecordedAt.Add(5 * time.Second)
				}
			} else if fault != "missing-observation" {
				event.PowerEvidence = &operations.OperationEventPowerEvidence{OutcomeReason: "desired_state_observed", ProviderReceiptPresent: &noReceipt}
				observed := operations.OperationEvent{Sequence: 8, Status: "observing", RecordedAt: event.RecordedAt.Add(-time.Second),
					PowerEvidence: &operations.OperationEventPowerEvidence{OutcomeReason: "submission_outcome_unknown", ProviderReceiptPresent: &noReceipt}}
				switch fault {
				case "accepted-receipt":
					yes := true
					observed.PowerEvidence = &operations.OperationEventPowerEvidence{OutcomeReason: "provider_accepted", ProviderReceiptPresent: &yes}
				case "missing-receipt-flag":
					observed.PowerEvidence.ProviderReceiptPresent = nil
				case "time-inversion":
					observed.RecordedAt = f.policy.From.Add(time.Minute)
				case "second-observation":
					extra := observed
					event.Sequence, value.NextAfter = 10, 10
					extra.Sequence = 9
					value.Events = append([]operations.OperationEvent{extra}, value.Events...)
				}
				value.Events = append([]operations.OperationEvent{observed}, value.Events...)
			}
			data = value
		}
		return http.StatusOK, data
	}
}
