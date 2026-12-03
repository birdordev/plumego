package commands

import (
	"bytes"
	"crypto/ed25519"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestOperationReleaseBindsNodeMaintenance(t *testing.T) {
	for _, tc := range []struct {
		name, issue, failed string
		change              func(*nodeMaintenanceFixture)
	}{
		{name: "passed"},
		{name: "late cordon evidence", issue: "node_maintenance_order_unverified", failed: "evict", change: func(f *nodeMaintenanceFixture) {
			f.checked[0] = f.ledger[1].CreatedAt.Add(time.Second)
			f.started[0] = f.checked[0].Add(-time.Second)
		}},
		{name: "late drain evidence", issue: "node_maintenance_order_unverified", failed: "resume", change: func(f *nodeMaintenanceFixture) {
			f.checked[1] = f.ledger[2].CreatedAt.Add(time.Second)
			f.started[1] = f.checked[1].Add(-time.Second)
		}},
		{name: "unrelated ledger order", issue: "node_maintenance_order_unverified", failed: "evict", change: func(f *nodeMaintenanceFixture) {
			f.replaceEventSequences(1, 1)
		}},
		{name: "rotated credentials", issue: "node_maintenance_generation_mismatch", failed: "evict", change: func(f *nodeMaintenanceFixture) {
			f.ledger[1].NodeDrainIntent.CredentialRevision++
		}},
		{name: "changed ownership", issue: "node_maintenance_generation_mismatch", failed: "resume", change: func(f *nodeMaintenanceFixture) {
			f.ledger[2].NodeSchedulingIntent.OwnershipRevision++
		}},
		{name: "invalid readback", issue: "node_maintenance_case_unverified", failed: "resume", change: func(f *nodeMaintenanceFixture) {
			f.invalidReadback = true
		}},
		{name: "wrong account", change: func(f *nodeMaintenanceFixture) {
			f.policy.Cases[2].Account = "other"
		}},
		{name: "different node", change: func(f *nodeMaintenanceFixture) {
			f.policy.Cases[1].NodeDrain.UID = "another-node-uid"
		}},
		{name: "role swapped", change: func(f *nodeMaintenanceFixture) {
			f.policy.NodeMaintenance[0].CordonCase, f.policy.NodeMaintenance[0].UncordonCase = "resume", "pause"
		}},
		{name: "unlisted case", change: func(f *nodeMaintenanceFixture) {
			f.policy.NodeMaintenance[0].DrainCase = "absent"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newNodeMaintenanceFixture(t)
			if tc.change != nil {
				tc.change(&f)
			}
			f.writeReports(t)
			server := f.server(t)
			out, err := f.run(t, server, nil, nil)
			switch {
			case tc.issue != "":
				if err == nil || out.Passed || len(out.NodeMaintenance) != 1 || out.NodeMaintenance[0].Issue != tc.issue ||
					out.NodeMaintenance[0].FailedCase != tc.failed {
					t.Fatalf("expected maintenance issue %q on %s: %+v %v", tc.issue, tc.failed, out, err)
				}
				if tc.issue != "node_maintenance_case_unverified" {
					for _, c := range out.Cases {
						if !c.Passed {
							t.Fatalf("individual case %q failed before the maintenance check: %v", c.Case.Name, c.Issues)
						}
					}
				}
			case tc.change != nil:
				if err == nil || !strings.Contains(err.Error(), "invalid Kubernetes node maintenance policy") {
					t.Fatalf("wrong policy result: %+v %v", out, err)
				}
			default:
				if err != nil || !out.Passed || len(out.NodeMaintenance) != 1 || !out.NodeMaintenance[0].Passed ||
					out.NodeMaintenance[0].CasesVerified != 3 || out.NodeMaintenance[0].Name != "worker-maintenance" {
					t.Fatalf("valid maintenance did not pass: %+v %v", out, err)
				}
			}
		})
	}
}

func TestPrepareReleaseEvidenceBindsNodeMaintenance(t *testing.T) {
	for _, valid := range []bool{true, false} {
		name := "ordered"
		if !valid {
			name = "premature-resume"
		}
		t.Run(name, func(t *testing.T) {
			f := newNodeMaintenanceFixture(t)
			if !valid {
				f.checked[1] = f.ledger[2].CreatedAt.Add(time.Second)
				f.started[1] = f.checked[1].Add(-time.Second)
			}
			f.writeReports(t)
			server := f.server(t)
			key, policy, digest := prepareReleaseFixturePolicy(t, f.instanceLifecycleFixture, server)
			selection := releaseLifecycleSelection(f.records)
			selection.Cases[0].NodeScheduling.SHA256 = ""
			selection.Cases[1].NodeDrain.SHA256 = ""
			selection.Cases[2].NodeScheduling.SHA256 = ""
			var output bytes.Buffer
			err := runReleaseSelection(t, server, f.root, policy, selection, &output)
			if !valid {
				if err == nil || !strings.Contains(err.Error(), `case "resume": node_maintenance_order_unverified`) || output.Len() != 0 {
					t.Fatalf("invalid maintenance prepared for signing: %s (%v)", output.String(), err)
				}
				return
			}
			if err != nil || output.Len() == 0 {
				t.Fatalf("maintenance evidence preparation failed: %v", err)
			}
			pub := key.Public().(ed25519.PublicKey)
			records, _, err := readSignedOperationEvidence(output.Bytes(), ed25519.Sign(key, output.Bytes()), pub, digest, f.policy)
			if err != nil || len(records) != 3 {
				t.Fatalf("prepared bytes failed signed validation: %v", err)
			}
		})
	}
}

type nodeMaintenanceFixture struct {
	instanceLifecycleFixture
	started, checked [3]time.Time
	invalidReadback  bool
	workloadRecovery []operations.NodeRecoveryObservation
}

func newNodeMaintenanceFixture(t *testing.T) nodeMaintenanceFixture {
	t.Helper()
	f := nodeMaintenanceFixture{instanceLifecycleFixture: instanceLifecycleFixture{releaseGateFixture: newReleaseGateFixture(t)}}
	baseCase, baseRecord := f.policy.Cases[0], f.records[0]
	f.policy.Cases, f.records = nil, nil
	f.policy.RequireAPIRevision, f.policy.RequireWorkerRevision = true, true
	f.policy.NodeMaintenance = []releaseNodeMaintenancePolicy{{
		Name: "worker-maintenance", CordonCase: "pause", DrainCase: "evict", UncordonCase: "resume",
	}}
	const version, cluster = "v1.31.4+k3s1", "cluster-anchor"
	target := provider.NodeDrainTarget{UID: "worker-uid", Name: "worker-z"}
	versionObserved := f.policy.From.Add(time.Second)
	for i, name := range f.policy.NodeMaintenance[0].cases() {
		c, record := baseCase, baseRecord
		c.Name, c.Provider, c.ProviderAPIVersion = name, provider.KubernetesSite, version
		record.Name, record.Operation, record.AssetID, record.ProviderAPIVersion, record.ProviderRequestID = name, "op-"+name, cluster, version, ""
		for _, artifact := range []struct {
			role string
			ref  *releaseArtifact
		}{{"load", &record.LoadProfile}, {"raw", &record.RawResult}, {"rollback", &record.Rollback}} {
			content := []byte(name + "-" + artifact.role)
			path := string(content) + ".json"
			writeReleaseFixture(t, f.root, path, content)
			*artifact.ref = releaseArtifact{Path: path, SHA256: releaseSHA256(content)}
		}
		created := f.policy.From.Add(time.Duration(i*2+1) * time.Minute)
		done := created.Add(10 * time.Second)
		f.started[i], f.checked[i] = done.Add(time.Second), done.Add(2*time.Second)
		op := operations.Operation{ID: record.Operation, AssetID: cluster, Account: c.Account, Region: c.Region,
			ResourceKind: provider.KubernetesCluster, Status: "succeeded", CreatedAt: created, UpdatedAt: &done}
		if i == 1 {
			c.Action, op.OutcomeReason = nodeDrainReleaseAction, operations.NodeDrainObserved
			c.NodeDrain = &releaseNodeDrainCase{NodeDrainTarget: target, ClusterID: cluster, PlanFingerprint: strings.Repeat("c", 64)}
			op.NodeDrainIntent = &operations.NodeDrainIntent{
				NodeDrainTarget: target, Snapshot: "fixture-drain-snapshot", KubernetesVersion: version, VersionObservedAt: versionObserved,
				Fingerprint: c.NodeDrain.PlanFingerprint, OwnershipRevision: 1, CredentialRevision: 3,
				Steps: []operations.NodeDrainStep{{NodeDrainPodRef: operations.NodeDrainPodRef{Namespace: "lab", Name: "pod-a", UID: "pod-uid"},
					Ordinal: 1, Phase: "absent", Sends: 1, ArmedAt: created.Add(3 * time.Second), AbsentAt: created.Add(4 * time.Second)}},
			}
		} else {
			c.Action, op.OutcomeReason = nodeSchedulingReleaseAction, operations.NodeSchedulingObserved
			c.NodeScheduling = &releaseNodeSchedulingCase{ClusterID: cluster, UID: target.UID, Name: target.Name, Unschedulable: new(i == 0)}
			op.NodeSchedulingIntent = &operations.NodeSchedulingIntent{NodeSchedulingChange: c.NodeScheduling.change(),
				Snapshot: "fixture-scheduling-snapshot", KubernetesVersion: version, VersionObservedAt: versionObserved, OwnershipRevision: 1, CredentialRevision: 3}
		}
		op.Action = c.Action
		f.policy.Cases, f.records, f.ledger = append(f.policy.Cases, c), append(f.records, record), append(f.ledger, op)
		f.pages = append(f.pages, operations.EventPage{Events: []operations.OperationEvent{
			{Status: "awaiting_approval", RecordedAt: created},
			{Status: "queued", RecordedAt: created.Add(time.Second)},
			{Status: "applying", RecordedAt: created.Add(2 * time.Second), DispatchWorkerRevision: f.policy.Revision},
			{Status: "succeeded", RecordedAt: done},
		}})
		f.replaceEventSequences(i, int64(i*10+1))
	}
	return f
}

func (f *nodeMaintenanceFixture) replaceEventSequences(index int, first int64) {
	page := &f.pages[index]
	for i := range page.Events {
		event := &page.Events[i]
		event.Sequence = first + int64(i)
		event.CursorFingerprint = event.CursorFingerprintFor(f.ledger[index].ID)
	}
	page.NextAfter = page.Events[len(page.Events)-1].Sequence
}

func (f *nodeMaintenanceFixture) writeReports(t *testing.T) {
	t.Helper()
	for i, op := range f.ledger {
		record := &f.records[i]
		events := f.pages[i].Events
		lifecycle := operations.OperationEvidenceLifecycle{Approval: events[1], Dispatch: events[2], Complete: events[3]}
		version := record.ProviderAPIVersion
		inventoryVersion := inventory.ClusterVersionObservation{Version: version, ObservedAt: op.CreatedAt.Add(-time.Second)}
		var data []byte
		if intent := op.NodeDrainIntent; intent != nil {
			data = marshalReleasePreflightFixture(t, operations.NodeDrainEvidenceReport{
				Version: operations.NodeDrainEvidenceVersion, Tenant: f.policy.Tenant, Project: f.policy.Project,
				Operation: op.ID, Provider: provider.KubernetesSite, Account: op.Account, Region: op.Region, Cluster: op.AssetID,
				Plan: operations.NodeDrainEvidencePlan{NodeDrainTarget: intent.NodeDrainTarget, Snapshot: intent.Snapshot, Fingerprint: intent.Fingerprint,
					OwnershipRevision: intent.OwnershipRevision, CredentialRevision: intent.CredentialRevision,
					KubernetesVersion: version, VersionObservedAt: intent.VersionObservedAt},
				Steps: intent.Steps, Lifecycle: lifecycle, InventoryVersion: inventoryVersion, KubernetesGitVersion: version,
				BuildRevision: f.policy.Revision, StartedAt: f.started[i], CheckedAt: f.checked[i],
				Observation: &provider.NodeDrainObservation{Node: intent.NodeDrainTarget, Cordoned: true}, Passed: true,
			})
		} else {
			intent := op.NodeSchedulingIntent
			var workloadRecovery []operations.NodeRecoveryObservation
			if i == 2 {
				workloadRecovery = f.workloadRecovery
			}
			ready := "True"
			if f.invalidReadback && i == 2 {
				ready = "False"
			}
			data = marshalReleasePreflightFixture(t, operations.NodeSchedulingEvidenceReport{
				Version: operations.NodeSchedulingEvidenceVersion, Tenant: f.policy.Tenant, Project: f.policy.Project,
				Operation: op.ID, Provider: provider.KubernetesSite, Account: op.Account, Region: op.Region, Cluster: op.AssetID,
				Intent: *intent, Lifecycle: lifecycle, InventoryVersion: inventoryVersion, KubernetesGitVersion: version,
				BuildRevision: f.policy.Revision, StartedAt: f.started[i], CheckedAt: f.checked[i], Passed: true,
				Observation: &provider.NodeSchedulingObservation{UID: intent.UID, Name: intent.Name,
					Unschedulable: &intent.Unschedulable, Operation: op.ID, Ready: ready},
				WorkloadRecovery: workloadRecovery,
			})
		}
		path := record.Name + "-report.json"
		writeReleaseFixture(t, f.root, path, data)
		ref := &releaseArtifact{Path: path, SHA256: releaseSHA256(data)}
		if op.NodeDrainIntent != nil {
			record.NodeDrain = ref
		} else {
			record.NodeScheduling = ref
		}
	}
}
