package commands

import (
	"crypto/sha256"

	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

const workloadReleaseAction = "scale-workload"

type releaseWorkloadScaleCase struct {
	provider.WorkloadScaleTarget
	ClusterID               string `json:"cluster_id"`
	CurrentReplicas         *int   `json:"current_replicas"`
	Replicas                int    `json:"replicas"`
	IsolationManifestSHA256 string `json:"isolation_manifest_sha256,omitempty"`
}

func (c releaseWorkloadScaleCase) change() provider.WorkloadScaleChange {
	return provider.WorkloadScaleChange{WorkloadScaleTarget: c.WorkloadScaleTarget, Current: *c.CurrentReplicas, Desired: c.Replicas}
}

func validReleaseWorkloadCase(policy operationReleasePolicy, c operationReleaseCase) bool {
	if c.Action != workloadReleaseAction {
		return c.WorkloadScale == nil
	}
	p := c.WorkloadScale
	if p == nil || c.ProviderAPIVersion == "" || !releaseIdentifier(p.ClusterID) || p.CurrentReplicas == nil || !p.change().Valid() {
		return false
	}
	if p.IsolationManifestSHA256 == "" {
		return !policy.RequireWorkloadIsolation || c.ExpectedStatus != "succeeded"
	}
	return c.ExpectedStatus == "succeeded" && policy.RequireAPIRevision && validReleaseHex(p.IsolationManifestSHA256, sha256.Size)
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
