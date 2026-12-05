package commands

import (
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

const cronJobSuspensionReleaseAction = "set-cronjob-suspension"

type releaseCronJobSuspensionCase struct {
	ClusterID string `json:"cluster_id"`
	UID       string `json:"uid"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Suspended *bool  `json:"suspended"`
}

func (c releaseCronJobSuspensionCase) matches(change provider.CronJobSuspensionChange) bool {
	return change.Valid() && change.UID == c.UID && change.Namespace == c.Namespace && change.Name == c.Name &&
		c.Suspended != nil && change.Suspended == *c.Suspended
}

func validReleaseCronJobSuspensionCase(policy operationReleasePolicy, c operationReleaseCase) bool {
	if c.Action != cronJobSuspensionReleaseAction {
		return c.CronJobSuspension == nil
	}
	job := c.CronJobSuspension
	return job != nil && job.Suspended != nil && releaseIdentifier(job.ClusterID) && provider.ValidWorkloadUID(job.UID) &&
		provider.ValidWorkloadNamespace(job.Namespace) && provider.ValidWorkloadName(job.Name) &&
		c.Provider == provider.KubernetesSite && provider.ValidKubernetesGitVersion(c.ProviderAPIVersion) &&
		policy.RequireWorkerRevision && policy.RequireAPIRevision &&
		(c.ExpectedResourceKind == "" || c.ExpectedResourceKind == provider.KubernetesCluster) &&
		(c.Target == nil || (c.Target.ResourceKind == provider.KubernetesCluster && c.Target.AssetID == job.ClusterID))
}

func requiresCronJobSuspensionEvidence(c operationReleaseCase) bool {
	return c.CronJobSuspension != nil && c.ExpectedStatus == "succeeded"
}

func releaseCronJobSuspensionIntentIssue(policy operationReleasePolicy, c operationReleaseCase, op operations.Operation) string {
	job := c.CronJobSuspension
	if job == nil {
		return ""
	}
	intent := op.CronJobSuspensionIntent
	if op.ResourceKind != provider.KubernetesCluster || op.AssetID != job.ClusterID || op.ProviderRequestID != "" ||
		intent == nil || !job.matches(intent.CronJobSuspensionChange) || !releaseIdentifier(intent.Snapshot) ||
		intent.OwnershipRevision < 1 || intent.CredentialRevision < 1 || intent.KubernetesVersion != c.ProviderAPIVersion ||
		intent.VersionObservedAt.Before(policy.From) || intent.VersionObservedAt.After(op.CreatedAt) {
		return "cronjob_suspension_intent_unverified"
	}
	if c.ExpectedStatus == "succeeded" && op.OutcomeReason != operations.CronJobSuspensionObserved {
		return "cronjob_suspension_readback_unverified"
	}
	return ""
}

type releaseCronJobSuspensionResult struct {
	SHA256      string                                 `json:"sha256"`
	CheckedAt   *time.Time                             `json:"checked_at,omitempty"`
	Observation *provider.CronJobSuspensionObservation `json:"observation,omitempty"`
	Issue       string                                 `json:"issue,omitempty"`
	Passed      bool                                   `json:"passed"`
}

func verifyReleaseCronJobSuspensionEvidence(archive releaseArchive, policy operationReleasePolicy, c operationReleaseCase,
	file releaseArtifact, verified releaseVerifiedOperation,
) releaseCronJobSuspensionResult {
	result := releaseCronJobSuspensionResult{SHA256: file.SHA256}
	data, ok := archive.readVerifiedWithin(file, 64<<10)
	if !ok {
		result.Issue = "cronjob_suspension_artifact_unverified"
		return result
	}
	op := verified.operation
	intent := op.CronJobSuspensionIntent
	var report operations.CronJobSuspensionEvidenceReport
	if !models.DecodeUniqueJSONObject(data, &report, true) || report.Version != operations.CronJobSuspensionEvidenceVersion ||
		!report.Passed || report.Failure != "" || report.Observation == nil || intent == nil ||
		!report.Observation.Matches(intent.CronJobSuspensionChange, op.ID) {
		result.Issue = "cronjob_suspension_observation_unverified"
		return result
	}
	switch {
	case report.BuildRevision != policy.Revision:
		result.Issue = "cronjob_suspension_build_unverified"
	case report.Tenant != policy.Tenant || report.Project != policy.Project || report.Operation != op.ID ||
		report.Provider != c.Provider || report.Account != c.Account || report.Region != c.Region || report.Cluster != c.CronJobSuspension.ClusterID:
		result.Issue = "cronjob_suspension_target_mismatch"
	case !releaseEventsMatch(report.Lifecycle, verified):
		result.Issue = "cronjob_suspension_lifecycle_unverified"
	case report.Intent.CronJobSuspensionChange != intent.CronJobSuspensionChange || report.Intent.Snapshot != intent.Snapshot ||
		report.Intent.OwnershipRevision != intent.OwnershipRevision || report.Intent.CredentialRevision != intent.CredentialRevision ||
		report.Intent.KubernetesVersion != intent.KubernetesVersion || !report.Intent.VersionObservedAt.Equal(intent.VersionObservedAt):
		result.Issue = "cronjob_suspension_intent_unverified"
	case report.StartedAt.Before(verified.terminalEvent.RecordedAt) || report.StartedAt.Before(policy.From) ||
		report.CheckedAt.Before(report.StartedAt) || report.CheckedAt.After(policy.Until) || report.CheckedAt.Sub(report.StartedAt) > time.Minute:
		result.Issue = "cronjob_suspension_window_unverified"
	case report.KubernetesGitVersion != c.ProviderAPIVersion || report.InventoryVersion.Version != c.ProviderAPIVersion ||
		report.InventoryVersion.ObservedAt.Before(intent.VersionObservedAt) || report.InventoryVersion.ObservedAt.After(report.StartedAt):
		result.Issue = "cronjob_suspension_version_unverified"
	default:
		result.Passed, result.CheckedAt, result.Observation = true, &report.CheckedAt, report.Observation
	}
	return result
}
