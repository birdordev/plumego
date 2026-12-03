package commands

import (
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

const workloadRestartReleaseAction = "restart-workload"

type releaseWorkloadRestartCase struct {
	provider.WorkloadRestartChange
	ClusterID            string `json:"cluster_id"`
	KubernetesGitVersion string `json:"kubernetes_git_version"`
}

func validReleaseWorkloadRestartCase(policy operationReleasePolicy, c operationReleaseCase) bool {
	if c.Action != workloadRestartReleaseAction {
		return c.WorkloadRestart == nil
	}
	r := c.WorkloadRestart
	if r == nil || !r.Valid() || !releaseIdentifier(r.ClusterID) || !provider.ValidKubernetesGitVersion(r.KubernetesGitVersion) ||
		!provider.ValidClusterVersion(c.ProviderAPIVersion) || !policy.RequireWorkerRevision || !policy.RequireAPIRevision {
		return false
	}
	if !provider.SupportsWorkloadOperations(c.Provider) || (c.Provider == provider.KubernetesSite && r.KubernetesGitVersion != c.ProviderAPIVersion) {
		return false
	}
	return (c.ExpectedResourceKind == "" || c.ExpectedResourceKind == provider.KubernetesCluster) &&
		(c.Target == nil || (c.Target.ResourceKind == provider.KubernetesCluster && c.Target.AssetID == r.ClusterID))
}

func requiresWorkloadRestartEvidence(c operationReleaseCase) bool {
	return c.WorkloadRestart != nil && c.ExpectedStatus == "succeeded"
}

func releaseWorkloadRestartIntentIssue(policy operationReleasePolicy, c operationReleaseCase, op operations.Operation) string {
	if c.WorkloadRestart == nil {
		return ""
	}
	intent := op.WorkloadRestartIntent
	if op.ResourceKind != provider.KubernetesCluster || op.AssetID != c.WorkloadRestart.ClusterID || op.ProviderRequestID != "" ||
		intent == nil || intent.WorkloadRestartChange != c.WorkloadRestart.WorkloadRestartChange || !releaseIdentifier(intent.Snapshot) ||
		intent.CredentialRevision < 1 || intent.OwnershipRevision < 1 || intent.KubernetesVersion != c.ProviderAPIVersion ||
		intent.VersionObservedAt.Before(policy.From) || intent.VersionObservedAt.After(op.CreatedAt) {
		return "workload_restart_intent_unverified"
	}
	if c.ExpectedStatus == "succeeded" && op.OutcomeReason != operations.WorkloadRestartConverged {
		return "workload_restart_readback_unverified"
	}
	return ""
}

func releaseWorkloadRestartLifecycleIssue(c operationReleaseCase, op operations.Operation, approved, dispatched, final operations.OperationEvent, dispatches int) string {
	if !requiresWorkloadRestartEvidence(c) {
		return ""
	}
	if dispatches != 1 || op.DispatchReplayed || op.ReplayWorkerRevision != "" {
		return "workload_restart_dispatch_unverified"
	}
	if approved.Sequence < 1 || approved.Sequence >= dispatched.Sequence || dispatched.Sequence >= final.Sequence ||
		dispatched.RecordedAt.Before(approved.RecordedAt) || final.RecordedAt.Before(dispatched.RecordedAt) ||
		approved.CursorFingerprint != approved.CursorFingerprintFor(op.ID) ||
		dispatched.CursorFingerprint != dispatched.CursorFingerprintFor(op.ID) ||
		final.CursorFingerprint != final.CursorFingerprintFor(op.ID) {
		return "workload_restart_lifecycle_unverified"
	}
	return ""
}

type releaseWorkloadRestartResult struct {
	SHA256               string                               `json:"sha256"`
	KubernetesGitVersion string                               `json:"kubernetes_git_version,omitempty"`
	CheckedAt            *time.Time                           `json:"checked_at,omitempty"`
	Observation          *provider.WorkloadRestartObservation `json:"observation,omitempty"`
	Issue                string                               `json:"issue,omitempty"`
	Passed               bool                                 `json:"passed"`
}

func verifyWorkloadRestartEvidence(archive releaseArchive, policy operationReleasePolicy, c operationReleaseCase,
	file releaseArtifact, verified releaseVerifiedOperation,
) releaseWorkloadRestartResult {
	result := releaseWorkloadRestartResult{SHA256: file.SHA256}
	data, ok := archive.readVerifiedWithin(file, 8<<10)
	if !ok {
		result.Issue = "workload_restart_artifact_unverified"
		return result
	}
	op := verified.operation
	var report operations.WorkloadRestartEvidenceReport
	if !models.DecodeUniqueJSONObject(data, &report, true) || report.Version != operations.WorkloadRestartReportVersion ||
		report.Failure != "" || !report.Passed || report.Observation == nil ||
		!report.Observation.MatchesRestart(c.WorkloadRestart.WorkloadRestartChange, op.ID) {
		result.Issue = "workload_restart_observation_unverified"
		return result
	}
	switch {
	case report.BuildRevision != policy.Revision:
		result.Issue = "workload_restart_build_unverified"
	case report.Tenant != policy.Tenant || report.Project != policy.Project || report.Operation != op.ID || report.Provider != c.Provider ||
		report.Account != c.Account || report.Region != c.Region || report.Cluster != c.WorkloadRestart.ClusterID:
		result.Issue = "workload_restart_target_mismatch"
	case op.WorkloadRestartIntent == nil || report.Intent != *op.WorkloadRestartIntent:
		result.Issue = "workload_restart_admission_unverified"
	case verified.terminalEvent.Sequence < 1 || report.StartedAt.Before(verified.terminalEvent.RecordedAt) ||
		report.StartedAt.Before(policy.From) || report.CheckedAt.Before(report.StartedAt) || report.CheckedAt.After(policy.Until) ||
		report.CheckedAt.Sub(report.StartedAt) > time.Minute:
		result.Issue = "workload_restart_window_unverified"
	case report.KubernetesGitVersion != c.WorkloadRestart.KubernetesGitVersion ||
		report.ClusterVersion.Version != c.ProviderAPIVersion || report.ClusterVersion.ObservedAt.Before(report.Intent.VersionObservedAt) ||
		report.ClusterVersion.ObservedAt.After(report.StartedAt):
		result.Issue = "workload_restart_version_unverified"
	default:
		result.Passed, result.CheckedAt, result.Observation = true, &report.CheckedAt, report.Observation
		result.KubernetesGitVersion = report.KubernetesGitVersion
	}
	return result
}
