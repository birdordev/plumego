package commands

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestOperationReleaseVerifiesWorkloadRestart(t *testing.T) {
	for _, tc := range []struct {
		name, issue string
		editReport  func(*operations.WorkloadRestartEvidenceReport)
		editEvents  func([]operations.OperationEvent) []operations.OperationEvent
	}{
		{name: "deployment"},
		{name: "statefulset"},
		{name: "unapproved-build", issue: "workload_restart_build_unverified", editReport: func(r *operations.WorkloadRestartEvidenceReport) {
			r.BuildRevision = strings.Repeat("b", 40)
		}},
		{name: "other-scope", issue: "workload_restart_target_mismatch", editReport: func(r *operations.WorkloadRestartEvidenceReport) {
			r.Project = "other"
		}},
		{name: "wrong-version", issue: "workload_restart_version_unverified", editReport: func(r *operations.WorkloadRestartEvidenceReport) {
			r.KubernetesGitVersion = "v1.30.4-other"
		}},
		{name: "wrong-snapshot", issue: "workload_restart_admission_unverified", editReport: func(r *operations.WorkloadRestartEvidenceReport) {
			r.Intent.Snapshot = "other-snapshot"
		}},
		{name: "pre-terminal", issue: "workload_restart_window_unverified", editReport: func(r *operations.WorkloadRestartEvidenceReport) {
			r.StartedAt = r.StartedAt.Add(-2 * time.Second)
		}},
		{name: "wrong-marker", issue: "workload_restart_observation_unverified", editReport: func(r *operations.WorkloadRestartEvidenceReport) {
			r.Observation.Marker = "another-operation"
		}},
		{name: "old-generation", issue: "workload_restart_observation_unverified", editReport: func(r *operations.WorkloadRestartEvidenceReport) {
			r.Observation.Generation, r.Observation.ObservedGeneration = 7, 7
		}},
		{name: "missing-approval", issue: "workload_restart_lifecycle_unverified", editEvents: func(events []operations.OperationEvent) []operations.OperationEvent {
			return slices.Delete(events, 1, 2)
		}},
		{name: "repeated-dispatch", issue: "workload_restart_dispatch_unverified", editEvents: func(events []operations.OperationEvent) []operations.OperationEvent {
			repeat := events[2]
			repeat.Sequence++
			repeat.CursorFingerprint = repeat.CursorFingerprintFor("op-succeeded")
			return slices.Insert(events, 3, repeat)
		}},
		{name: "old-worker", issue: "dispatch_worker_revision_unverified", editEvents: func(events []operations.OperationEvent) []operations.OperationEvent {
			events[2].DispatchWorkerRevision = strings.Repeat("b", 40)
			events[2].CursorFingerprint = events[2].CursorFingerprintFor("op-succeeded")
			return events
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, evidence := workloadRestartReleaseFixture(t, tc.name == "statefulset")
			server := serveWorkloadRestartReleaseFixture(t, f, evidence.Intent, tc.editEvents)
			if tc.editReport != nil {
				tc.editReport(&evidence)
				writeWorkloadRestartReleaseFixture(t, &f, evidence)
			}
			report, err := f.run(t, server, nil, nil)
			if tc.issue == "" {
				if err != nil || !report.Passed || len(report.Cases) != 2 || report.Cases[0].WorkloadRestart == nil || !report.Cases[0].WorkloadRestart.Passed {
					t.Fatalf("restart proof did not pass: %+v %v", report, err)
				}
				return
			}
			if err == nil || report.Passed || len(report.Cases) != 2 || !slices.Contains(report.Cases[0].Issues, tc.issue) {
				t.Fatalf("expected rejection %q: %+v %v", tc.issue, report, err)
			}
		})
	}
}

func TestOperationReleaseRequiresDedicatedWorkloadRestartArtifact(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*releaseGateFixture)
	}{
		{name: "missing-policy-selector", edit: func(f *releaseGateFixture) { f.policy.Cases[0].WorkloadRestart = nil }},
		{name: "missing-artifact", edit: func(f *releaseGateFixture) { f.records[0].WorkloadRestart = nil }},
		{name: "reused-artifact", edit: func(f *releaseGateFixture) { f.records[0].RawResult = *f.records[0].WorkloadRestart }},
		{name: "different-version-cohort", edit: func(f *releaseGateFixture) { f.policy.Cases[1].WorkloadRestart.KubernetesGitVersion = "v1.30.5" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, evidence := workloadRestartReleaseFixture(t, false)
			server := serveWorkloadRestartReleaseFixture(t, f, evidence.Intent, nil)
			tc.edit(&f)
			if report, err := f.run(t, server, nil, nil); err == nil || report.Passed {
				t.Fatalf("accepted incomplete evidence: %+v %v", report, err)
			}
		})
	}
}

func TestOperationReleasePinsSelfManagedRestartToOneVersion(t *testing.T) {
	f, _ := workloadRestartReleaseFixture(t, false)
	c := f.policy.Cases[0]
	c.Provider, c.ProviderAPIVersion = provider.KubernetesSite, "v1.31.4+k3s1"
	c.WorkloadRestart.KubernetesGitVersion = "v1.31.4+k3s2"
	if validReleaseWorkloadRestartCase(f.policy, c) {
		t.Fatal("site release approved different inventory and live Kubernetes versions")
	}
	c.WorkloadRestart.KubernetesGitVersion = c.ProviderAPIVersion
	if !validReleaseWorkloadRestartCase(f.policy, c) {
		t.Fatal("site release rejected its pinned Kubernetes version")
	}
}

func workloadRestartReleaseFixture(t *testing.T, stateful bool) (releaseGateFixture, operations.WorkloadRestartEvidenceReport) {
	t.Helper()
	f := newReleaseGateFixture(t)
	f.policy.RequireAPIRevision, f.policy.RequireWorkerRevision = true, true
	f.headers = func(_ *http.Request, header http.Header) { header.Set(models.BuildRevisionHeader, f.policy.Revision) }
	const gitVersion = "v1.30.4-vendor.1"
	const version = "1.30.4"
	const cluster = "cluster-fixture"
	change := provider.WorkloadRestartChange{WorkloadScaleTarget: provider.WorkloadScaleTarget{UID: "uid-billing", Namespace: "allowed", Kind: "Deployment", Name: "billing"},
		Generation: 7, Replicas: 1}
	observation := provider.WorkloadRestartObservation{Marker: f.records[0].Operation, WorkloadConvergence: provider.WorkloadConvergence{
		Generation: 8, ObservedGeneration: 8, Desired: new(1), Pods: new(1), Ready: new(1), Terminating: new(0),
		ControllerReplicas: new(1), UpdatedReplicas: new(1), AvailableReplicas: new(1),
	}}
	if stateful {
		change.Kind = "StatefulSet"
		observation.StatefulRevision = &provider.StatefulSetRevisionConvergence{RevisionsMatch: new(true), UpdatedPods: new(1)}
	}
	for i := range f.policy.Cases {
		f.policy.Cases[i].Action, f.policy.Cases[i].ProviderAPIVersion = workloadRestartReleaseAction, version
		f.policy.Cases[i].WorkloadRestart = &releaseWorkloadRestartCase{WorkloadRestartChange: change, ClusterID: cluster, KubernetesGitVersion: gitVersion}
		f.records[i].AssetID, f.records[i].ProviderAPIVersion, f.records[i].ProviderRequestID = cluster, version, ""
	}
	intent := operations.WorkloadRestartIntent{WorkloadRestartChange: change, Snapshot: "snapshot-restart", KubernetesVersion: version,
		VersionObservedAt: f.policy.From.Add(15 * time.Second), CredentialRevision: 1, OwnershipRevision: 1}
	c := f.policy.Cases[0]
	started := f.policy.From.Add(2*time.Minute + time.Second)
	evidence := operations.WorkloadRestartEvidenceReport{Version: operations.WorkloadRestartReportVersion, Tenant: f.policy.Tenant, Project: f.policy.Project,
		Operation: f.records[0].Operation, Provider: c.Provider, Account: c.Account, Region: c.Region, Cluster: cluster, Intent: intent,
		ClusterVersion:       inventory.ClusterVersionObservation{Version: version, ObservedAt: f.policy.From.Add(30 * time.Second)},
		KubernetesGitVersion: gitVersion, BuildRevision: f.policy.Revision, StartedAt: started, CheckedAt: started.Add(time.Second), Observation: &observation, Passed: true}
	writeWorkloadRestartReleaseFixture(t, &f, evidence)
	return f, evidence
}

func writeWorkloadRestartReleaseFixture(t *testing.T, f *releaseGateFixture, evidence operations.WorkloadRestartEvidenceReport) {
	t.Helper()
	data := marshalReleasePreflightFixture(t, evidence)
	const path = "restart-report.json"
	writeReleaseFixture(t, f.root, path, data)
	f.records[0].WorkloadRestart = &releaseArtifact{Path: path, SHA256: releaseSHA256(data)}
}

func serveWorkloadRestartReleaseFixture(t *testing.T, f releaseGateFixture, intent operations.WorkloadRestartIntent,
	editEvents func([]operations.OperationEvent) []operations.OperationEvent,
) *httptest.Server {
	t.Helper()
	return serveReleaseFixture(t, f, func(r *http.Request, data any) (int, any) {
		if op, ok := data.(operations.Operation); ok {
			op.ResourceKind, op.WorkloadRestartIntent = provider.KubernetesCluster, &intent
			if op.Status == "succeeded" {
				op.OutcomeReason = operations.WorkloadRestartConverged
			}
			return http.StatusOK, op
		}
		if strings.HasSuffix(r.URL.Path, "/op-succeeded/events") {
			created, terminal := f.policy.From.Add(time.Minute), f.policy.From.Add(2*time.Minute)
			events := []operations.OperationEvent{
				{Sequence: 10, Status: "awaiting_approval", RecordedAt: created},
				{Sequence: 11, Status: "queued", RecordedAt: created.Add(time.Second)},
				{Sequence: 12, Status: "applying", RecordedAt: created.Add(2 * time.Second), DispatchWorkerRevision: f.policy.Revision},
				{Sequence: 14, Status: "succeeded", RecordedAt: terminal},
			}
			for i := range events {
				events[i].CursorFingerprint = events[i].CursorFingerprintFor("op-succeeded")
			}
			if editEvents != nil {
				events = editEvents(events)
			}
			return http.StatusOK, operations.EventPage{Events: events, NextAfter: 14}
		}
		return http.StatusOK, data
	})
}
