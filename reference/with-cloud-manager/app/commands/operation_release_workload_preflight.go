package commands

import (
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

type releaseWorkloadPreflightResult struct {
	SHA256               string     `json:"sha256"`
	CheckedAt            *time.Time `json:"checked_at,omitempty"`
	KubernetesGitVersion string     `json:"kubernetes_git_version,omitempty"`
	Passed               bool       `json:"passed"`
	Issue                string     `json:"issue,omitempty"`
}

func requiresWorkloadAccessPreflight(policy operationReleasePolicy, c operationReleaseCase) bool {
	return c.WorkloadScale != nil && c.ExpectedStatus == "succeeded" && (policy.RequireWorkloadAccessPreflight || c.Provider == provider.KubernetesSite)
}

func verifyWorkloadAccessPreflight(archive releaseArchive, policy operationReleasePolicy, c operationReleaseCase,
	file releaseArtifact, op operations.Operation) releaseWorkloadPreflightResult {
	result := releaseWorkloadPreflightResult{SHA256: file.SHA256}
	data, ok := archive.readVerifiedWithin(file, 8<<10)
	if !ok {
		result.Issue = "workload_access_preflight_artifact_unverified"
		return result
	}
	var report operations.WorkloadScalePreflightReport
	if !models.DecodeUniqueJSONObject(data, &report, true) || report.Version != 1 ||
		!report.Passed || report.Check != "update_authorization" || report.Failure != "" {
		result.Issue = "workload_access_preflight_report_invalid"
		return result
	}
	switch {
	case report.BuildRevision != policy.Revision:
		result.Issue = "workload_access_preflight_build_unverified"
	case report.Tenant != policy.Tenant || report.Project != policy.Project || report.Provider != c.Provider ||
		report.Account != c.Account || report.Region != c.Region || report.Cluster != c.WorkloadScale.ClusterID ||
		!report.Change.Matches(c.WorkloadScale.change()):
		result.Issue = "workload_access_preflight_target_mismatch"
	case report.CheckedAt.Before(policy.From) || !report.CheckedAt.Before(op.CreatedAt):
		result.Issue = "workload_access_preflight_window_unverified"
	case report.ClusterVersion == nil || report.ClusterVersion.Version != c.ProviderAPIVersion ||
		report.ClusterVersion.ObservedAt.Before(policy.From) || report.ClusterVersion.ObservedAt.After(report.CheckedAt):
		result.Issue = "workload_access_preflight_version_unverified"
	case c.Provider == provider.KubernetesSite && report.KubernetesGitVersion != c.ProviderAPIVersion:
		result.Issue = "workload_access_preflight_live_version_unverified"
	default:
		binding := op.WorkloadScaleAdmission
		if binding == nil || report.Snapshot == "" || report.CredentialRevision < 1 || report.OwnershipRevision < 1 ||
			binding.Snapshot != report.Snapshot || binding.KubernetesVersion != report.ClusterVersion.Version ||
			binding.CredentialRevision != report.CredentialRevision || binding.OwnershipRevision != report.OwnershipRevision {
			result.Issue = "workload_access_preflight_admission_unverified"
		}
	}
	if result.Issue == "" {
		result.CheckedAt = &report.CheckedAt
		if c.Provider == provider.KubernetesSite {
			result.KubernetesGitVersion = report.KubernetesGitVersion
		}
		result.Passed = true
	}
	return result
}
