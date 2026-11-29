package commands

import (
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

const workloadReleaseAction = "scale-workload"

type releaseWorkloadScaleCase struct {
	provider.WorkloadScaleTarget
	ClusterID       string `json:"cluster_id"`
	CurrentReplicas *int   `json:"current_replicas"`
	Replicas        int    `json:"replicas"`
}

func (c releaseWorkloadScaleCase) change() provider.WorkloadScaleChange {
	return provider.WorkloadScaleChange{WorkloadScaleTarget: c.WorkloadScaleTarget, Current: *c.CurrentReplicas, Desired: c.Replicas}
}

func validReleaseWorkloadCase(c operationReleaseCase) bool {
	if c.Action != workloadReleaseAction {
		return c.WorkloadScale == nil
	}
	p := c.WorkloadScale
	return p != nil && c.ProviderAPIVersion != "" && releaseIdentifier(p.ClusterID) &&
		p.CurrentReplicas != nil && p.change().Valid()
}

func releaseWorkloadIntentIssue(c operationReleaseCase, op operations.Operation) string {
	p := c.WorkloadScale
	if p == nil {
		return ""
	}
	if op.ResourceKind != provider.KubernetesCluster || op.AssetID != p.ClusterID ||
		op.WorkloadScaleIntent == nil || *op.WorkloadScaleIntent != p.change() {
		return "workload_scale_intent_mismatch"
	}
	if c.ExpectedStatus == "succeeded" && op.OutcomeReason != "workload_scale_observed" {
		return "workload_scale_readback_unverified"
	}
	return ""
}

func releaseWorkloadDispatchIssue(c operationReleaseCase, op operations.Operation, dispatches int) string {
	if c.WorkloadScale != nil && c.ExpectedStatus == "succeeded" &&
		(dispatches != 1 || op.DispatchReplayed || op.ReplayWorkerRevision != "") {
		return "workload_scale_dispatch_unverified"
	}
	return ""
}
