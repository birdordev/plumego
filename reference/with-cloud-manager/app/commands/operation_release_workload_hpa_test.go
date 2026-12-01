package commands

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceOperationReleaseVerifiesWorkloadHPABlock(t *testing.T) {
	for _, tc := range []struct{ name, issue string }{
		{"approved HPA block", ""},
		{"other failure reason", "workload_hpa_block_reason_unverified"},
		{"no approval", "workload_hpa_approval_unverified"},
		{"missing preflight evidence", "workload_hpa_preflight_event_unverified"},
		{"wrong event reason", "workload_hpa_preflight_event_unverified"},
		{"changed fingerprint", "workload_hpa_preflight_event_unverified"},
		{"old worker revision", "workload_hpa_worker_revision_unverified"},
		{"unexpected dispatch", "unexpected_operation_dispatch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := workloadReleaseFixture(t)
			f.customDispatch = false
			f.policy.RequireAPIRevision, f.policy.RequireWorkerRevision = true, true
			f.policy.Cases[1].WorkloadScale.RequireHPABlock = true
			f.headers = func(_ *http.Request, header http.Header) { header.Set(models.BuildRevisionHeader, f.policy.Revision) }
			server := serveReleaseFixture(t, f, func(r *http.Request, payload any) (int, any) {
				switch data := payload.(type) {
				case operations.Operation:
					intent := f.policy.Cases[0].WorkloadScale.change()
					data.ResourceKind, data.WorkloadScaleIntent = provider.KubernetesCluster, &intent
					data.OutcomeReason = "workload_scale_observed"
					if data.ID == "op-failed" {
						data.OutcomeReason = operations.WorkloadScaleManagedByHPA
						if tc.name == "other failure reason" {
							data.OutcomeReason = "workload_scale_preflight_unavailable"
						}
					}
					return http.StatusOK, data
				case operations.EventPage:
					if !strings.HasSuffix(r.URL.Path, "/op-failed/events") {
						break
					}
					if data.HasMore {
						if tc.name != "no approval" {
							approval := operations.OperationEvent{Sequence: 6, Status: "awaiting_approval", RecordedAt: data.Events[0].RecordedAt}
							data.Events = append([]operations.OperationEvent{approval}, data.Events...)
							data.Events[1].RecordedAt = approval.RecordedAt.Add(time.Second)
						}
						return http.StatusOK, data
					}
					terminal := &data.Events[0]
					terminal.PreflightEvidence = &operations.OperationEventPreflightEvidence{OutcomeReason: operations.WorkloadScaleManagedByHPA, WorkerRevision: f.policy.Revision}
					switch tc.name {
					case "old worker revision":
						terminal.PreflightEvidence.WorkerRevision = strings.Repeat("b", 40)
					case "missing preflight evidence":
						terminal.PreflightEvidence = nil
					case "wrong event reason":
						terminal.PreflightEvidence.OutcomeReason = "other_reason"
					}
					terminal.CursorFingerprint = terminal.CursorFingerprintFor("op-failed")
					if tc.name == "changed fingerprint" {
						terminal.CursorFingerprint = strings.Repeat("b", 64)
					}
					if tc.name == "unexpected dispatch" {
						applying := operations.OperationEvent{Sequence: 8, Status: "applying", RecordedAt: terminal.RecordedAt, DispatchWorkerRevision: f.policy.Revision}
						data.Events = append([]operations.OperationEvent{applying}, data.Events...)
					}
					return http.StatusOK, data
				}
				return http.StatusOK, payload
			})
			report, err := f.run(t, server, nil, nil)
			wantPass := tc.issue == ""
			if (err == nil) != wantPass || report.Passed != wantPass || len(report.Cases) != 2 || !report.Cases[0].Passed ||
				(!wantPass && !slices.Equal(report.Cases[1].Issues, []string{tc.issue})) {
				t.Fatalf("HPA verification wanted %q: %+v %v", tc.issue, report, err)
			}
		})
	}
}

func TestOperationReleaseRejectsInvalidWorkloadHPARequirements(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*releaseGateFixture)
	}{
		{"no worker revision requirement", func(f *releaseGateFixture) { f.policy.RequireWorkerRevision = false }},
		{"dispatch allowed", func(f *releaseGateFixture) { f.policy.Cases[1].ExpectNoDispatch = false }},
		{"successful case", func(f *releaseGateFixture) { f.policy.Cases[0].WorkloadScale.RequireHPABlock = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := workloadReleaseFixture(t)
			f.policy.RequireAPIRevision, f.policy.RequireWorkerRevision = true, true
			f.policy.Cases[1].WorkloadScale.RequireHPABlock = true
			tc.edit(&f)
			if report, err := f.run(t, serveReleaseFixture(t, f, nil), nil, nil); err == nil || report.Version != 0 {
				t.Fatalf("invalid HPA release policy was accepted: %+v %v", report, err)
			}
		})
	}
}
