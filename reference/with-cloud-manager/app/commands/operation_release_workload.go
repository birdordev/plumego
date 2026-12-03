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
	Replicas                *int   `json:"replicas"`
	IsolationManifestSHA256 string `json:"isolation_manifest_sha256,omitempty"`
	RequireHPABlock         bool   `json:"require_hpa_block,omitempty"`
	RestoreCase             string `json:"restore_case,omitempty"`
}

func (c releaseWorkloadScaleCase) change() provider.WorkloadScaleChange {
	return provider.WorkloadScaleChange{WorkloadScaleTarget: c.WorkloadScaleTarget, Current: *c.CurrentReplicas, Desired: *c.Replicas}
}

func validReleaseWorkloadCase(policy operationReleasePolicy, c operationReleaseCase) bool {
	if c.Action != workloadReleaseAction {
		return c.WorkloadScale == nil
	}
	p := c.WorkloadScale
	if p == nil || c.ProviderAPIVersion == "" || !releaseIdentifier(p.ClusterID) || p.CurrentReplicas == nil || p.Replicas == nil || !p.change().Valid() {
		return false
	}
	if c.Provider == provider.KubernetesSite && (!provider.ValidKubernetesGitVersion(c.ProviderAPIVersion) ||
		(c.ExpectedStatus == "succeeded" && (!policy.RequireAPIRevision || !policy.RequireWorkerRevision))) {
		return false
	}
	if p.RequireHPABlock && (!policy.RequireWorkerRevision || c.ExpectedStatus != "failed" || !c.ExpectNoDispatch) {
		return false
	}
	if p.IsolationManifestSHA256 == "" {
		return !policy.RequireWorkloadIsolation || c.ExpectedStatus != "succeeded"
	}
	return c.ExpectedStatus == "succeeded" && policy.RequireAPIRevision && validReleaseHex(p.IsolationManifestSHA256, sha256.Size)
}

func releaseWorkloadHPABlockIssue(policy operationReleasePolicy, op operations.Operation, approved, final operations.OperationEvent) string {
	const reason = operations.WorkloadScaleManagedByHPA
	if op.OutcomeReason != reason {
		return "workload_hpa_block_reason_unverified"
	}
	if approved.Sequence == 0 || final.Sequence <= approved.Sequence || final.RecordedAt.Before(approved.RecordedAt) {
		return "workload_hpa_approval_unverified"
	}
	evidence := final.PreflightEvidence
	if evidence == nil || evidence.OutcomeReason != reason || final.DispatchWorkerRevision != "" ||
		final.CursorFingerprint != final.CursorFingerprintFor(op.ID) {
		return "workload_hpa_preflight_event_unverified"
	}
	if evidence.WorkerRevision != policy.Revision {
		return "workload_hpa_worker_revision_unverified"
	}
	return ""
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

func releaseWorkloadScaleLifecycleIssue(c operationReleaseCase, op operations.Operation, pending operations.OperationEvent,
	lifecycle operations.OperationEvidenceLifecycle, dispatches int,
) string {
	if c.WorkloadScale == nil || c.ExpectedStatus != "succeeded" {
		return ""
	}
	if dispatches != 1 || op.DispatchReplayed || op.ReplayWorkerRevision != "" {
		return "workload_scale_dispatch_unverified"
	}
	if pending.Status != "awaiting_approval" || pending.Sequence < 1 || pending.CursorFingerprint != pending.CursorFingerprintFor(op.ID) ||
		!lifecycle.Valid(op.ID) {
		return "workload_scale_lifecycle_unverified"
	}
	return ""
}
