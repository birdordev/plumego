package commands

import (
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

type releaseWorkloadConvergenceResult struct {
	SHA256               string                        `json:"sha256"`
	CheckedAt            *time.Time                    `json:"checked_at,omitempty"`
	Observation          *provider.WorkloadConvergence `json:"observation,omitempty"`
	KubernetesGitVersion string                        `json:"kubernetes_git_version,omitempty"`
	Issue                string                        `json:"issue,omitempty"`
	Passed               bool                          `json:"passed"`
}

func requiresWorkloadConvergence(policy operationReleasePolicy, c operationReleaseCase) bool {
	return c.WorkloadScale != nil && c.ExpectedStatus == "succeeded" && (policy.RequireWorkloadConvergence || c.Provider == provider.KubernetesSite)
}

func verifyWorkloadConvergence(archive releaseArchive, policy operationReleasePolicy, c operationReleaseCase,
	file releaseArtifact, verified releaseVerifiedOperation,
) releaseWorkloadConvergenceResult {
	result := releaseWorkloadConvergenceResult{SHA256: file.SHA256}
	data, ok := archive.readVerifiedWithin(file, 8<<10)
	if !ok {
		result.Issue = "workload_convergence_artifact_unverified"
		return result
	}
	var report operations.WorkloadConvergenceReport
	if !models.DecodeUniqueJSONObject(data, &report, true) || report.Version != operations.WorkloadConvergenceReportVersion ||
		report.Failure != "" || !report.Passed || report.Observation == nil ||
		!report.Observation.Matches(c.WorkloadScale.Kind, *c.WorkloadScale.Replicas) {
		result.Issue = "workload_convergence_observation_unverified"
		return result
	}
	op := verified.operation
	switch {
	case report.BuildRevision != policy.Revision:
		result.Issue = "workload_convergence_build_unverified"
	case report.Tenant != policy.Tenant || report.Project != policy.Project || report.Operation != op.ID || report.Provider != c.Provider ||
		report.Account != c.Account || report.Region != c.Region || report.Cluster != c.WorkloadScale.ClusterID ||
		!report.Change.Matches(c.WorkloadScale.change()):
		result.Issue = "workload_convergence_target_mismatch"
	case verified.terminalEvent.Sequence < 1 || report.StartedAt.Before(verified.terminalEvent.RecordedAt) ||
		report.StartedAt.Before(policy.From) || report.CheckedAt.Before(report.StartedAt) || report.CheckedAt.After(policy.Until) ||
		report.CheckedAt.Sub(report.StartedAt) > time.Minute:
		result.Issue = "workload_convergence_window_unverified"
	case report.ClusterVersion.Version != c.ProviderAPIVersion || report.ClusterVersion.ObservedAt.Before(policy.From) ||
		report.ClusterVersion.ObservedAt.After(report.StartedAt):
		result.Issue = "workload_convergence_version_unverified"
	case c.Provider == provider.KubernetesSite && report.KubernetesGitVersion != c.ProviderAPIVersion:
		result.Issue = "workload_convergence_live_version_unverified"
	case op.WorkloadScaleAdmission == nil || report.Admission != *op.WorkloadScaleAdmission ||
		report.Admission.KubernetesVersion != c.ProviderAPIVersion || report.Admission.Snapshot == "" ||
		report.Admission.CredentialRevision < 1 || report.Admission.OwnershipRevision < 1:
		result.Issue = "workload_convergence_admission_unverified"
	default:
		result.Passed, result.CheckedAt, result.Observation = true, &report.CheckedAt, report.Observation
		if c.Provider == provider.KubernetesSite {
			result.KubernetesGitVersion = report.KubernetesGitVersion
		}
	}
	return result
}
