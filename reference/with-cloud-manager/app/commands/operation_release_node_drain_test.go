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

func TestOperationReleaseVerifiesNodeDrain(t *testing.T) {
	for _, tc := range []struct {
		name, issue string
		edit        func(*operations.NodeDrainEvidenceReport)
	}{
		{name: "accepted"},
		{name: "changed-version", issue: "node_drain_version_unverified", edit: func(r *operations.NodeDrainEvidenceReport) {
			r.KubernetesGitVersion = "v1.32.0+k3s1"
		}},
		{name: "changed-ledger", issue: "node_drain_steps_unverified", edit: func(r *operations.NodeDrainEvidenceReport) {
			r.Steps[0].Sends++
		}},
		{name: "changed-ledger-time", issue: "node_drain_steps_unverified", edit: func(r *operations.NodeDrainEvidenceReport) {
			r.Steps[0].AbsentAt = r.Steps[0].AbsentAt.Add(time.Millisecond)
		}},
		{name: "changed-approval", issue: "node_drain_lifecycle_unverified", edit: func(r *operations.NodeDrainEvidenceReport) {
			r.Lifecycle.Approval.RecordedAt = r.Lifecycle.Approval.RecordedAt.Add(time.Millisecond)
			r.Lifecycle.Approval.CursorFingerprint = r.Lifecycle.Approval.CursorFingerprintFor(r.Operation)
		}},
		{name: "occupied", issue: "node_drain_observation_unverified", edit: func(r *operations.NodeDrainEvidenceReport) {
			r.Observation.RemainingPods++
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, evidence := nodeDrainReleaseFixture(t)
			server := serveNodeDrainReleaseFixture(t, f, evidence)
			if tc.edit != nil {
				tc.edit(&evidence)
			}
			writeNodeDrainReleaseFixture(t, &f, evidence)
			report, err := f.run(t, server, nil, nil)
			if tc.issue == "" {
				if err != nil || !report.Passed || len(report.Cases) != 2 || report.Cases[0].NodeDrain == nil || !report.Cases[0].NodeDrain.Passed {
					t.Fatalf("node drain proof did not pass: %+v %v", report, err)
				}
				return
			}
			if err == nil || report.Passed || len(report.Cases) != 2 || !slices.Contains(report.Cases[0].Issues, tc.issue) {
				t.Fatalf("expected rejection %q: %+v %v", tc.issue, report, err)
			}
		})
	}
}

func TestOperationReleaseRequiresDedicatedNodeDrainArtifact(t *testing.T) {
	f, evidence := nodeDrainReleaseFixture(t)
	server := serveNodeDrainReleaseFixture(t, f, evidence)
	if report, err := f.run(t, server, nil, nil); err == nil || report.Passed {
		t.Fatalf("accepted a drain without a dedicated artifact: %+v %v", report, err)
	}
}

func nodeDrainReleaseFixture(t *testing.T) (releaseGateFixture, operations.NodeDrainEvidenceReport) {
	t.Helper()
	f := newReleaseGateFixture(t)
	f.policy.RequireAPIRevision, f.policy.RequireWorkerRevision = true, true
	f.headers = func(_ *http.Request, header http.Header) { header.Set(models.BuildRevisionHeader, f.policy.Revision) }
	const version, cluster = "v1.31.4+k3s1", "cluster-fixture"
	node := provider.NodeDrainTarget{UID: "node-uid", Name: "worker-1"}
	fingerprint := strings.Repeat("b", 64)
	for i := range f.policy.Cases {
		c := &f.policy.Cases[i]
		c.Provider, c.Action, c.ProviderAPIVersion = provider.KubernetesSite, nodeDrainReleaseAction, version
		c.NodeDrain = &releaseNodeDrainCase{NodeDrainTarget: node, ClusterID: cluster, PlanFingerprint: fingerprint}
		f.records[i].AssetID, f.records[i].ProviderAPIVersion, f.records[i].ProviderRequestID = cluster, version, ""
	}
	plan := operations.NodeDrainEvidencePlan{NodeDrainTarget: node, Fingerprint: fingerprint, Snapshot: "snapshot-drain",
		KubernetesVersion: version, VersionObservedAt: f.policy.From.Add(15 * time.Second), CredentialRevision: 3, OwnershipRevision: 1}
	created, terminal := f.policy.From.Add(time.Minute), f.policy.From.Add(2*time.Minute)
	lifecycle := operations.OperationEvidenceLifecycle{
		Approval: operations.OperationEvent{Sequence: 11, Status: "queued", RecordedAt: created.Add(time.Second)},
		Dispatch: operations.OperationEvent{Sequence: 12, Status: "applying", RecordedAt: created.Add(2 * time.Second), DispatchWorkerRevision: f.policy.Revision},
		Complete: operations.OperationEvent{Sequence: 14, Status: "succeeded", RecordedAt: terminal},
	}
	const operation = "op-succeeded"
	for _, e := range []*operations.OperationEvent{&lifecycle.Approval, &lifecycle.Dispatch, &lifecycle.Complete} {
		e.CursorFingerprint = e.CursorFingerprintFor(operation)
	}
	step := operations.NodeDrainStep{
		NodeDrainPodRef: operations.NodeDrainPodRef{Namespace: "allowed", Name: "pod-a", UID: "uid-a"},
		Ordinal:         1, Phase: "absent", Sends: 2,
		ArmedAt: created.Add(3 * time.Second), AbsentAt: created.Add(4 * time.Second),
	}
	c := f.policy.Cases[0]
	return f, operations.NodeDrainEvidenceReport{
		Version: operations.NodeDrainEvidenceVersion, Tenant: f.policy.Tenant, Project: f.policy.Project,
		Operation: operation, Provider: c.Provider, Account: c.Account, Region: c.Region, Cluster: cluster,
		Plan: plan, Steps: []operations.NodeDrainStep{step}, Lifecycle: lifecycle,
		InventoryVersion:     inventory.ClusterVersionObservation{Version: version, ObservedAt: f.policy.From.Add(30 * time.Second)},
		KubernetesGitVersion: version, BuildRevision: f.policy.Revision, StartedAt: terminal.Add(time.Second), CheckedAt: terminal.Add(2 * time.Second),
		Observation: &provider.NodeDrainObservation{Node: node, Cordoned: true, SkippedPods: 1}, Passed: true,
	}
}

func writeNodeDrainReleaseFixture(t *testing.T, f *releaseGateFixture, evidence operations.NodeDrainEvidenceReport) {
	t.Helper()
	data := marshalReleasePreflightFixture(t, evidence)
	const path = "node-drain-report.json"
	writeReleaseFixture(t, f.root, path, data)
	f.records[0].NodeDrain = &releaseArtifact{Path: path, SHA256: releaseSHA256(data)}
}

func serveNodeDrainReleaseFixture(t *testing.T, f releaseGateFixture, evidence operations.NodeDrainEvidenceReport) *httptest.Server {
	t.Helper()
	plan, lifecycle := evidence.Plan, evidence.Lifecycle
	steps := slices.Clone(evidence.Steps)
	return serveReleaseFixture(t, f, func(r *http.Request, data any) (int, any) {
		if op, ok := data.(operations.Operation); ok {
			op.ResourceKind = provider.KubernetesCluster
			op.NodeDrainIntent = &operations.NodeDrainIntent{NodeDrainTarget: plan.NodeDrainTarget, Snapshot: plan.Snapshot,
				Fingerprint: plan.Fingerprint, KubernetesVersion: plan.KubernetesVersion, VersionObservedAt: plan.VersionObservedAt,
				CredentialRevision: plan.CredentialRevision, OwnershipRevision: plan.OwnershipRevision, Steps: steps}
			if op.Status == "succeeded" {
				op.OutcomeReason = operations.NodeDrainObserved
			}
			return http.StatusOK, op
		}
		if strings.HasSuffix(r.URL.Path, "/op-succeeded/events") {
			created := operations.OperationEvent{Sequence: 10, Status: "awaiting_approval", RecordedAt: f.policy.From.Add(time.Minute)}
			created.CursorFingerprint = created.CursorFingerprintFor(evidence.Operation)
			events := []operations.OperationEvent{created, lifecycle.Approval, lifecycle.Dispatch, lifecycle.Complete}
			return http.StatusOK, operations.EventPage{Events: events, NextAfter: lifecycle.Complete.Sequence}
		}
		return http.StatusOK, data
	})
}
