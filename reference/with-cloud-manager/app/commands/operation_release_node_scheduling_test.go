package commands

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestOperationReleaseVerifiesNodeScheduling(t *testing.T) {
	for _, tc := range []struct {
		name, issue string
		cordon      bool
		edit        func(*operations.NodeSchedulingEvidenceReport)
	}{
		{name: "cordon", cordon: true},
		{name: "uncordon"},
		{name: "wrong-node", issue: "node_scheduling_observation_unverified", edit: func(r *operations.NodeSchedulingEvidenceReport) {
			r.Observation.UID = "replacement-uid"
		}},
		{name: "missing-state", issue: "node_scheduling_observation_unverified", edit: func(r *operations.NodeSchedulingEvidenceReport) {
			r.Observation.Unschedulable = nil
		}},
		{name: "not-ready", issue: "node_scheduling_observation_unverified", edit: func(r *operations.NodeSchedulingEvidenceReport) {
			r.Observation.Ready = "False"
		}},
		{name: "wrong-version", issue: "node_scheduling_version_unverified", edit: func(r *operations.NodeSchedulingEvidenceReport) {
			r.KubernetesGitVersion = "v1.32.0+k3s1"
		}},
		{name: "wrong-build", issue: "node_scheduling_build_unverified", edit: func(r *operations.NodeSchedulingEvidenceReport) {
			r.BuildRevision = strings.Repeat("d", 40)
		}},
		{name: "wrong-intent", issue: "node_scheduling_intent_unverified", edit: func(r *operations.NodeSchedulingEvidenceReport) {
			r.Intent.CredentialRevision++
		}},
		{name: "wrong-approval", issue: "node_scheduling_lifecycle_unverified", edit: func(r *operations.NodeSchedulingEvidenceReport) {
			r.Lifecycle.Approval.RecordedAt = r.Lifecycle.Approval.RecordedAt.Add(time.Millisecond)
			r.Lifecycle.Approval.CursorFingerprint = r.Lifecycle.Approval.CursorFingerprintFor(r.Operation)
		}},
		{name: "early-observation", issue: "node_scheduling_window_unverified", edit: func(r *operations.NodeSchedulingEvidenceReport) {
			r.StartedAt = r.Lifecycle.Complete.RecordedAt.Add(-time.Second)
		}},
		{name: "unarchived"},
		{name: "implicit-uncordon"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, evidence := nodeSchedulingReleaseFixture(t, tc.cordon)
			intent, lifecycle := evidence.Intent, evidence.Lifecycle
			server := serveReleaseFixture(t, f, func(r *http.Request, data any) (int, any) {
				if op, ok := data.(operations.Operation); ok {
					op.ResourceKind, op.NodeSchedulingIntent = provider.KubernetesCluster, &intent
					op.OutcomeReason = operations.NodeSchedulingObserved
					return http.StatusOK, op
				}
				if strings.HasSuffix(r.URL.Path, "/op-succeeded/events") {
					created := operations.OperationEvent{Sequence: 10, Status: "awaiting_approval", RecordedAt: f.policy.From.Add(time.Minute)}
					created.CursorFingerprint = created.CursorFingerprintFor(evidence.Operation)
					return http.StatusOK, operations.EventPage{
						Events:    []operations.OperationEvent{created, lifecycle.Approval, lifecycle.Dispatch, lifecycle.Complete},
						NextAfter: lifecycle.Complete.Sequence,
					}
				}
				return http.StatusOK, data
			})
			if tc.edit != nil {
				tc.edit(&evidence)
			}
			if tc.name != "unarchived" {
				data := marshalReleasePreflightFixture(t, evidence)
				const path = "node-scheduling.json"
				writeReleaseFixture(t, f.root, path, data)
				f.records[0].NodeScheduling = &releaseArtifact{Path: path, SHA256: releaseSHA256(data)}
			}
			if tc.name == "implicit-uncordon" {
				f.policy.Cases[0].NodeScheduling = &releaseNodeSchedulingCase{
					ClusterID: evidence.Cluster, UID: intent.UID, Name: intent.Name,
				}
			}
			report, err := f.run(t, server, nil, nil)
			switch {
			case tc.issue != "":
				if err == nil || report.Passed || len(report.Cases) != 1 || !slices.Contains(report.Cases[0].Issues, tc.issue) {
					t.Fatalf("expected rejection %q: %+v %v", tc.issue, report, err)
				}
			case tc.name == "unarchived" || tc.name == "implicit-uncordon":
				if err == nil || report.Passed {
					t.Fatalf("invalid scheduling evidence passed: %+v %v", report, err)
				}
			default:
				if err != nil || !report.Passed || len(report.Cases) != 1 ||
					report.Cases[0].NodeScheduling == nil || !report.Cases[0].NodeScheduling.Passed {
					t.Fatalf("node scheduling proof did not pass: %+v %v", report, err)
				}
			}
		})
	}
}

func nodeSchedulingReleaseFixture(t *testing.T, cordon bool) (releaseGateFixture, operations.NodeSchedulingEvidenceReport) {
	t.Helper()
	f := newReleaseGateFixture(t)
	f.policy.RequireAPIRevision, f.policy.RequireWorkerRevision = true, true
	f.headers = func(_ *http.Request, header http.Header) { header.Set(models.BuildRevisionHeader, f.policy.Revision) }
	f.policy.Cases, f.records = f.policy.Cases[:1], f.records[:1]
	c := &f.policy.Cases[0]
	const version, cluster, operation = "v1.31.4+k3s1", "cluster-fixture", "op-succeeded"
	c.Provider, c.Action, c.ProviderAPIVersion = provider.KubernetesSite, nodeSchedulingReleaseAction, version
	c.NodeScheduling = &releaseNodeSchedulingCase{ClusterID: cluster, UID: "node-uid", Name: "worker-1", Unschedulable: &cordon}
	f.records[0].AssetID, f.records[0].ProviderAPIVersion, f.records[0].ProviderRequestID = cluster, version, ""
	created, completed := f.policy.From.Add(time.Minute), f.policy.From.Add(2*time.Minute)
	lifecycle := operations.OperationEvidenceLifecycle{
		Approval: operations.OperationEvent{Sequence: 11, Status: "queued", RecordedAt: created.Add(time.Second)},
		Dispatch: operations.OperationEvent{Sequence: 12, Status: "applying", RecordedAt: created.Add(2 * time.Second), DispatchWorkerRevision: f.policy.Revision},
		Complete: operations.OperationEvent{Sequence: 13, Status: "succeeded", RecordedAt: completed},
	}
	for _, e := range []*operations.OperationEvent{&lifecycle.Approval, &lifecycle.Dispatch, &lifecycle.Complete} {
		e.CursorFingerprint = e.CursorFingerprintFor(operation)
	}
	return f, operations.NodeSchedulingEvidenceReport{
		Version: operations.NodeSchedulingEvidenceVersion, Tenant: f.policy.Tenant, Project: f.policy.Project,
		Operation: operation, Provider: c.Provider, Account: c.Account, Region: c.Region, Cluster: cluster,
		Intent: operations.NodeSchedulingIntent{NodeSchedulingChange: c.NodeScheduling.change(), Snapshot: "snapshot-fixture",
			OwnershipRevision: 1, CredentialRevision: 3, KubernetesVersion: version, VersionObservedAt: f.policy.From.Add(15 * time.Second)},
		Lifecycle:            lifecycle,
		InventoryVersion:     inventory.ClusterVersionObservation{Version: version, ObservedAt: f.policy.From.Add(30 * time.Second)},
		KubernetesGitVersion: version, BuildRevision: f.policy.Revision, StartedAt: completed.Add(time.Second), CheckedAt: completed.Add(2 * time.Second),
		Observation: &provider.NodeSchedulingObservation{UID: c.NodeScheduling.UID, Name: c.NodeScheduling.Name,
			Unschedulable: &cordon, Operation: operation, Ready: "True"}, Passed: true,
	}
}
