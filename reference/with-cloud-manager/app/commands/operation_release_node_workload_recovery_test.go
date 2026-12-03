package commands

import (
	"bytes"
	"slices"
	"testing"

	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestNodeMaintenanceReleaseRequiresRecoveredWorkloads(t *testing.T) {
	for _, scenario := range []string{"recovered", "missing", "replaced", "unready", "omitted-terminating-count", "wrong-replicas", "duplicate"} {
		t.Run(scenario, func(t *testing.T) {
			f := newNodeMaintenanceProgressFixture(t)
			workloads, observed := fixtureNodeRecoveryWorkload()
			f.policy.Cases[2].NodeScheduling.RecoveryWorkloads = workloads
			switch scenario {
			case "missing":
				observed = nil
			case "replaced":
				observed[0].UID = "replacement-workload"
			case "unready":
				observed[0].Convergence.Ready = new(1)
			case "omitted-terminating-count":
				observed[0].Convergence.Terminating = nil
			case "wrong-replicas":
				observed[0].Convergence.Desired = new(3)
			case "duplicate":
				observed = append(observed, observed[0])
			}
			f.workloadRecovery = observed
			f.writeReports(t)
			server := f.server(t)
			_, policyPath, digest := prepareReleaseFixturePolicy(t, f.instanceLifecycleFixture, server)
			progress, err := runNodeProgressFixture(t, server, f.root, policyPath, fixtureNodeMaintenanceProgress(f, digest, 2))
			if err != nil || progress.Next == nil || !slices.Equal(progress.Next.RecoveryWorkloads, workloads) {
				t.Fatalf("approved recovery contract missing from the next step: %+v %v", progress, err)
			}
			progress, err = runNodeProgressFixture(t, server, f.root, policyPath, fixtureNodeMaintenanceProgress(f, digest, 3))
			wantPass := scenario == "recovered"
			if wantPass && (err != nil || progress.State != "complete") ||
				!wantPass && (err == nil || progress.Issue != "node_scheduling_workload_recovery_unverified") {
				t.Fatalf("unexpected recovery progress: %+v %v", progress, err)
			}
			var draft bytes.Buffer
			selection := releaseLifecycleSelection(f.records)
			err = runReleaseSelection(t, server, f.root, policyPath, selection, &draft)
			if (err == nil) != wantPass || (draft.Len() > 0) != wantPass {
				t.Fatalf("unexpected recovery artifact preparation: %d bytes %v", draft.Len(), err)
			}
			report, err := f.run(t, server, nil, nil)
			if len(report.NodeMaintenance) != 1 || len(report.Cases) != 3 || (err == nil) != wantPass ||
				report.Passed != wantPass || report.NodeMaintenance[0].Passed != wantPass {
				t.Fatalf("unexpected signed release result: %+v %v", report.NodeMaintenance, err)
			}
			result := report.Cases[2].NodeScheduling
			if result == nil || wantPass && len(result.WorkloadRecovery) != 1 ||
				!wantPass && result.Issue != "node_scheduling_workload_recovery_unverified" {
				t.Fatalf("unexpected workload recovery result: %+v", result)
			}
		})
	}
}

func fixtureNodeRecoveryWorkload() (operations.NodeRecoveryWorkloads, []operations.NodeRecoveryObservation) {
	target := operations.NodeRecoveryWorkload{WorkloadScaleTarget: provider.WorkloadScaleTarget{
		Namespace: "lab", Kind: "Deployment", Name: "api", UID: "api-uid"}, Replicas: 2}
	return operations.NodeRecoveryWorkloads{target}, []operations.NodeRecoveryObservation{{
		NodeRecoveryWorkload: target, Convergence: provider.WorkloadConvergence{Generation: 4, ObservedGeneration: 4,
			Desired: new(2), Pods: new(2), Ready: new(2), Terminating: new(0), ControllerReplicas: new(2),
			UpdatedReplicas: new(2), AvailableReplicas: new(2)},
	}}
}
