package commands

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceOperationReleaseRequiresApprovedWorkloadTarget(t *testing.T) {
	f := newReleaseGateFixture(t)
	for i := range f.policy.Cases {
		f.policy.Cases[i].Action = "scale-workload"
		f.records[i].AssetID = "cls-release"
	}
	report, err := f.run(t, serveReleaseFixture(t, f, nil), nil, nil)
	if err == nil || report.Version != 0 {
		t.Fatalf("a scale release policy without a workload target was accepted: %+v %v", report, err)
	}
}

func TestAcceptanceOperationReleaseVerifiesWorkloadIntentAndReadback(t *testing.T) {
	for _, tc := range []struct {
		name, issue string
	}{
		{name: "observed scale"},
		{name: "approval across pages"},
		{name: "another workload at the same name", issue: "workload_scale_intent_mismatch"},
		{name: "wrong namespace", issue: "workload_scale_intent_mismatch"},
		{name: "different replica count", issue: "workload_scale_intent_mismatch"},
		{name: "different previous count", issue: "workload_scale_intent_mismatch"},
		{name: "manual success", issue: "workload_scale_readback_unverified"},
		{name: "no dispatch", issue: "workload_scale_dispatch_unverified"},
		{name: "two dispatch events", issue: "workload_scale_dispatch_unverified"},
		{name: "dispatch replay", issue: "workload_scale_dispatch_unverified"},
		{name: "missing approval", issue: "workload_scale_lifecycle_unverified"},
		{name: "approval follows dispatch", issue: "workload_scale_lifecycle_unverified"},
		{name: "approval timestamp follows dispatch", issue: "workload_scale_lifecycle_unverified"},
		{name: "invalid awaiting approval fingerprint", issue: "workload_scale_lifecycle_unverified"},
		{name: "approval fingerprint belongs to another operation", issue: "workload_scale_lifecycle_unverified"},
		{name: "invalid terminal fingerprint", issue: "workload_scale_lifecycle_unverified"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := workloadReleaseFixture(t)
			server := serveReleaseFixture(t, f, func(r *http.Request, payload any) (int, any) {
				switch data := payload.(type) {
				case operations.Operation:
					intent := f.policy.Cases[0].WorkloadScale.change()
					data.ResourceKind, data.WorkloadScaleIntent = provider.KubernetesCluster, &intent
					if data.Status == "succeeded" {
						data.OutcomeReason = "workload_scale_observed"
						switch tc.name {
						case "another workload at the same name":
							intent.UID = "replacement-uid"
						case "wrong namespace":
							intent.Namespace = "other"
						case "different replica count":
							intent.Desired++
						case "different previous count":
							intent.Current++
						case "manual success":
							data.OutcomeReason = "manual_resolution"
						case "dispatch replay":
							data.DispatchReplayed = true
						}
					}
					return http.StatusOK, data
				case operations.EventPage:
					if strings.HasSuffix(r.URL.Path, "/op-succeeded/events") {
						data = editWorkloadScaleEvents(t, r, data, tc.name)
					}
					return http.StatusOK, data
				default:
					return http.StatusOK, payload
				}
			})
			report, err := f.run(t, server, nil, nil)
			wantPass := tc.issue == ""
			if (err == nil) != wantPass || report.Passed != wantPass || len(report.Cases) != 2 ||
				!report.Cases[1].Passed || (!wantPass && !slices.Contains(report.Cases[0].Issues, tc.issue)) {
				t.Fatalf("unexpected verification: %+v %v", report, err)
			}
		})
	}
}

func editWorkloadScaleEvents(t *testing.T, r *http.Request, data operations.EventPage, name string) operations.EventPage {
	t.Helper()
	const operation = "op-succeeded"
	switch name {
	case "no dispatch":
		data.Events = slices.Delete(data.Events, 2, 3)
	case "two dispatch events":
		second := data.Events[2]
		second.Sequence++
		second.CursorFingerprint = second.CursorFingerprintFor(operation)
		data.Events = slices.Insert(data.Events, 3, second)
	case "missing approval":
		data.Events = data.Events[2:]
	case "approval follows dispatch":
		events := data.Events
		events[0].Status, events[1].Status, events[2].Status = "applying", "awaiting_approval", "queued"
		events[0].DispatchWorkerRevision, events[2].DispatchWorkerRevision = events[2].DispatchWorkerRevision, ""
		for i := range 3 {
			events[i].CursorFingerprint = events[i].CursorFingerprintFor(operation)
		}
	case "approval timestamp follows dispatch":
		data.Events[1].RecordedAt = data.Events[2].RecordedAt.Add(time.Second)
		data.Events[1].CursorFingerprint = data.Events[1].CursorFingerprintFor(operation)
	case "invalid awaiting approval fingerprint":
		data.Events[0].CursorFingerprint = ""
	case "approval fingerprint belongs to another operation":
		data.Events[1].CursorFingerprint = data.Events[1].CursorFingerprintFor("op-unrelated")
	case "invalid terminal fingerprint":
		data.Events[3].CursorFingerprint = ""
	case "approval across pages":
		first := data.Events[0]
		if r.URL.Query().Get("after") == "0" {
			return operations.EventPage{Events: data.Events[:1], HasMore: true, NextAfter: first.Sequence}
		}
		if r.URL.Query().Get("after") != "5" || r.URL.Query().Get("after_fingerprint") != first.CursorFingerprint {
			t.Error("workload approval pagination lost the awaiting-approval cursor")
		}
		data.Events, data.VerifiedAfterFingerprint = data.Events[1:], first.CursorFingerprint
	}
	return data
}

func fixtureWorkloadScaleEvents(id, revision string, created, terminal time.Time) operations.EventPage {
	events := []operations.OperationEvent{
		{Sequence: 5, Status: "awaiting_approval", RecordedAt: created},
		{Sequence: 6, Status: "queued", RecordedAt: created.Add(time.Second)},
		{Sequence: 7, Status: "applying", RecordedAt: created.Add(2 * time.Second), DispatchWorkerRevision: revision},
		{Sequence: 9, Status: "succeeded", RecordedAt: terminal},
	}
	for i := range events {
		events[i].CursorFingerprint = events[i].CursorFingerprintFor(id)
	}
	return operations.EventPage{Events: events, NextAfter: events[len(events)-1].Sequence}
}

func TestOperationReleaseRejectsUnapprovedWorkloadScopes(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*releaseGateFixture)
	}{
		{name: "missing approved version", edit: func(f *releaseGateFixture) { f.policy.Cases[0].ProviderAPIVersion = "" }},
		{name: "missing previous replica count", edit: func(f *releaseGateFixture) { f.policy.Cases[0].WorkloadScale.CurrentReplicas = nil }},
		{name: "no successful StatefulSet case", edit: func(f *releaseGateFixture) { f.policy.Cases[1].WorkloadScale.Kind = "StatefulSet" }},
		{name: "no successful case for another cluster", edit: func(f *releaseGateFixture) { f.policy.Cases[1].WorkloadScale.ClusterID = "cls-other" }},
		{name: "signed asset is another cluster", edit: func(f *releaseGateFixture) { f.records[0].AssetID = "cls-other" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := workloadReleaseFixture(t)
			tc.edit(&f)
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				t.Error("invalid workload scope reached the API")
				w.WriteHeader(http.StatusBadRequest)
			}))
			t.Cleanup(server.Close)
			report, err := f.run(t, server, nil, nil)
			if err == nil || report.Version != 0 {
				t.Fatalf("invalid workload scope was accepted: %+v %v", report, err)
			}
		})
	}
}

func workloadReleaseFixture(t *testing.T) releaseGateFixture {
	t.Helper()
	f := newReleaseGateFixture(t)
	for i := range f.policy.Cases {
		c := &f.policy.Cases[i]
		c.Action, c.ProviderAPIVersion = "scale-workload", "v1.36.0"
		zero := 0
		c.WorkloadScale = &releaseWorkloadScaleCase{ClusterID: "cls-release", CurrentReplicas: &zero, Replicas: new(3),
			WorkloadScaleTarget: provider.WorkloadScaleTarget{UID: "approved-uid", Namespace: "approved", Kind: "Deployment", Name: "billing"}}
		f.records[i].AssetID, f.records[i].ProviderAPIVersion, f.records[i].ProviderRequestID = "cls-release", c.ProviderAPIVersion, ""
	}
	return f
}
