package commands

import (
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

const nodeSchedulingReleaseAction = "set-node-scheduling"

type releaseNodeSchedulingCase struct {
	ClusterID         string                           `json:"cluster_id"`
	UID               string                           `json:"uid"`
	Name              string                           `json:"name"`
	Unschedulable     *bool                            `json:"unschedulable"`
	RecoveryWorkloads operations.NodeRecoveryWorkloads `json:"recovery_workloads,omitempty"`
}

func (c releaseNodeSchedulingCase) change() provider.NodeSchedulingChange {
	return provider.NodeSchedulingChange{UID: c.UID, Name: c.Name, Unschedulable: *c.Unschedulable}
}

func validReleaseNodeSchedulingCase(policy operationReleasePolicy, c operationReleaseCase) bool {
	if c.Action != nodeSchedulingReleaseAction {
		return c.NodeScheduling == nil
	}
	node := c.NodeScheduling
	return node != nil && node.Unschedulable != nil && node.change().Valid() && releaseIdentifier(node.ClusterID) &&
		node.RecoveryWorkloads.Valid() && (node.RecoveryWorkloads == nil || (!*node.Unschedulable && c.ExpectedStatus == "succeeded")) &&
		c.Provider == provider.KubernetesSite && provider.ValidKubernetesGitVersion(c.ProviderAPIVersion) &&
		policy.RequireWorkerRevision && policy.RequireAPIRevision &&
		(c.ExpectedResourceKind == "" || c.ExpectedResourceKind == provider.KubernetesCluster) &&
		(c.Target == nil || (c.Target.ResourceKind == provider.KubernetesCluster && c.Target.AssetID == node.ClusterID))
}

func requiresNodeSchedulingEvidence(c operationReleaseCase) bool {
	return c.NodeScheduling != nil && c.ExpectedStatus == "succeeded"
}

func releaseNodeSchedulingIntentIssue(policy operationReleasePolicy, c operationReleaseCase, op operations.Operation) string {
	node := c.NodeScheduling
	if node == nil {
		return ""
	}
	intent := op.NodeSchedulingIntent
	if op.ResourceKind != provider.KubernetesCluster || op.AssetID != node.ClusterID || op.ProviderRequestID != "" ||
		intent == nil || intent.NodeSchedulingChange != node.change() || !releaseIdentifier(intent.Snapshot) ||
		intent.OwnershipRevision < 1 || intent.CredentialRevision < 1 || intent.KubernetesVersion != c.ProviderAPIVersion ||
		intent.VersionObservedAt.Before(policy.From) || intent.VersionObservedAt.After(op.CreatedAt) {
		return "node_scheduling_intent_unverified"
	}
	if c.ExpectedStatus == "succeeded" && op.OutcomeReason != operations.NodeSchedulingObserved {
		return "node_scheduling_readback_unverified"
	}
	return ""
}

type releaseNodeSchedulingResult struct {
	SHA256           string                               `json:"sha256"`
	CheckedAt        *time.Time                           `json:"checked_at,omitempty"`
	Observation      *provider.NodeSchedulingObservation  `json:"observation,omitempty"`
	WorkloadRecovery []operations.NodeRecoveryObservation `json:"workload_recovery,omitempty"`
	Issue            string                               `json:"issue,omitempty"`
	Passed           bool                                 `json:"passed"`
}

func verifyReleaseNodeSchedulingEvidence(archive releaseArchive, policy operationReleasePolicy, c operationReleaseCase,
	file releaseArtifact, verified releaseVerifiedOperation) releaseNodeSchedulingResult {
	result := releaseNodeSchedulingResult{SHA256: file.SHA256}
	data, ok := archive.readVerifiedWithin(file, 64<<10)
	if !ok {
		result.Issue = "node_scheduling_artifact_unverified"
		return result
	}
	op := verified.operation
	var report operations.NodeSchedulingEvidenceReport
	if !models.DecodeUniqueJSONObject(data, &report, true) || report.Version != operations.NodeSchedulingEvidenceVersion ||
		report.Failure != "" || report.Observation == nil || !report.Observation.Matches(c.NodeScheduling.change(), op.ID) {
		result.Issue = "node_scheduling_observation_unverified"
		return result
	}
	intent := op.NodeSchedulingIntent
	switch {
	case report.BuildRevision != policy.Revision:
		result.Issue = "node_scheduling_build_unverified"
	case report.Tenant != policy.Tenant || report.Project != policy.Project || report.Operation != op.ID ||
		report.Provider != c.Provider || report.Account != c.Account || report.Region != c.Region || report.Cluster != c.NodeScheduling.ClusterID:
		result.Issue = "node_scheduling_target_mismatch"
	case !releaseEventsMatch(report.Lifecycle, verified):
		result.Issue = "node_scheduling_lifecycle_unverified"
	case intent == nil || report.Intent.NodeSchedulingChange != intent.NodeSchedulingChange ||
		report.Intent.Snapshot != intent.Snapshot || report.Intent.OwnershipRevision != intent.OwnershipRevision ||
		report.Intent.CredentialRevision != intent.CredentialRevision || report.Intent.KubernetesVersion != intent.KubernetesVersion ||
		!report.Intent.VersionObservedAt.Equal(intent.VersionObservedAt):
		result.Issue = "node_scheduling_intent_unverified"
	case report.StartedAt.Before(verified.terminalEvent.RecordedAt) || report.StartedAt.Before(policy.From) ||
		report.CheckedAt.Before(report.StartedAt) || report.CheckedAt.After(policy.Until) || report.CheckedAt.Sub(report.StartedAt) > time.Minute:
		result.Issue = "node_scheduling_window_unverified"
	case report.KubernetesGitVersion != c.ProviderAPIVersion || report.InventoryVersion.Version != c.ProviderAPIVersion ||
		report.InventoryVersion.ObservedAt.Before(report.Intent.VersionObservedAt) || report.InventoryVersion.ObservedAt.After(report.StartedAt):
		result.Issue = "node_scheduling_version_unverified"
	case !c.NodeScheduling.RecoveryWorkloads.Match(report.WorkloadRecovery):
		result.Issue = "node_scheduling_workload_recovery_unverified"
	case !report.Passed:
		result.Issue = "node_scheduling_observation_unverified"
	default:
		result.Passed, result.CheckedAt, result.Observation = true, &report.CheckedAt, report.Observation
		result.WorkloadRecovery = report.WorkloadRecovery
	}
	return result
}
