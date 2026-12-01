package commands

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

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
		{name: "another workload at the same name", issue: "workload_scale_intent_mismatch"},
		{name: "wrong namespace", issue: "workload_scale_intent_mismatch"},
		{name: "different replica count", issue: "workload_scale_intent_mismatch"},
		{name: "different previous count", issue: "workload_scale_intent_mismatch"},
		{name: "manual success", issue: "workload_scale_readback_unverified"},
		{name: "no dispatch", issue: "workload_scale_dispatch_unverified"},
		{name: "two dispatch events", issue: "workload_scale_dispatch_unverified"},
		{name: "dispatch replay", issue: "workload_scale_dispatch_unverified"},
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
					if strings.HasSuffix(r.URL.Path, "/op-succeeded/events") && r.URL.Query().Get("after") == "0" && tc.name != "no dispatch" {
						data.Events[0].Status = "applying"
						if tc.name == "two dispatch events" {
							prior := data.Events[0]
							prior.Sequence--
							data.Events = append([]operations.OperationEvent{prior}, data.Events...)
						}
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
	f.customDispatch = true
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
