package commands

import (
	"slices"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

const nodeDrainReleaseAction = "drain-node"

type releaseNodeDrainCase struct {
	provider.NodeDrainTarget
	ClusterID       string `json:"cluster_id"`
	PlanFingerprint string `json:"plan_fingerprint"`
}

func validReleaseNodeDrainCase(policy operationReleasePolicy, c operationReleaseCase) bool {
	if c.Action != nodeDrainReleaseAction {
		return c.NodeDrain == nil
	}
	plan := c.NodeDrain
	return plan != nil && plan.Valid() && releaseIdentifier(plan.ClusterID) && operations.ValidEventCursorFingerprint(plan.PlanFingerprint) &&
		c.Provider == provider.KubernetesSite && provider.ValidKubernetesGitVersion(c.ProviderAPIVersion) &&
		policy.RequireWorkerRevision && policy.RequireAPIRevision &&
		(c.ExpectedResourceKind == "" || c.ExpectedResourceKind == provider.KubernetesCluster) &&
		(c.Target == nil || (c.Target.ResourceKind == provider.KubernetesCluster && c.Target.AssetID == plan.ClusterID))
}

func requiresNodeDrainEvidence(c operationReleaseCase) bool {
	return c.NodeDrain != nil && c.ExpectedStatus == "succeeded"
}

func releaseNodeDrainIntentIssue(policy operationReleasePolicy, c operationReleaseCase, op operations.Operation) string {
	if c.NodeDrain == nil {
		return ""
	}
	intent := op.NodeDrainIntent
	if op.ResourceKind != provider.KubernetesCluster || op.AssetID != c.NodeDrain.ClusterID || op.ProviderRequestID != "" ||
		intent == nil || intent.NodeDrainTarget != c.NodeDrain.NodeDrainTarget || intent.Fingerprint != c.NodeDrain.PlanFingerprint ||
		!releaseIdentifier(intent.Snapshot) || intent.OwnershipRevision < 1 || intent.CredentialRevision < 1 ||
		intent.KubernetesVersion != c.ProviderAPIVersion ||
		intent.VersionObservedAt.Before(policy.From) || intent.VersionObservedAt.After(op.CreatedAt) {
		return "node_drain_intent_unverified"
	}
	if c.ExpectedStatus == "succeeded" && op.OutcomeReason != operations.NodeDrainObserved {
		return "node_drain_readback_unverified"
	}
	return ""
}

type releaseNodeDrainResult struct {
	SHA256      string                         `json:"sha256"`
	CheckedAt   *time.Time                     `json:"checked_at,omitempty"`
	Observation *provider.NodeDrainObservation `json:"observation,omitempty"`
	Issue       string                         `json:"issue,omitempty"`
	Passed      bool                           `json:"passed"`
}

func verifyReleaseNodeDrainEvidence(archive releaseArchive, policy operationReleasePolicy, c operationReleaseCase,
	file releaseArtifact, verified releaseVerifiedOperation) releaseNodeDrainResult {
	result := releaseNodeDrainResult{SHA256: file.SHA256}
	data, ok := archive.readVerifiedWithin(file, 512<<10)
	if !ok {
		result.Issue = "node_drain_artifact_unverified"
		return result
	}
	op := verified.operation
	var report operations.NodeDrainEvidenceReport
	if !models.DecodeUniqueJSONObject(data, &report, true) || report.Version != operations.NodeDrainEvidenceVersion ||
		report.Failure != "" || !report.Passed || report.Observation == nil ||
		!report.Observation.Matches(c.NodeDrain.NodeDrainTarget) {
		result.Issue = "node_drain_observation_unverified"
		return result
	}
	switch {
	case report.BuildRevision != policy.Revision:
		result.Issue = "node_drain_build_unverified"
	case report.Tenant != policy.Tenant || report.Project != policy.Project || report.Operation != op.ID ||
		report.Provider != c.Provider || report.Account != c.Account || report.Region != c.Region || report.Cluster != c.NodeDrain.ClusterID:
		result.Issue = "node_drain_target_mismatch"
	case !releaseNodeDrainEventsMatch(report, verified):
		result.Issue = "node_drain_lifecycle_unverified"
	case !releaseNodeDrainPlanMatches(report, op.NodeDrainIntent):
		result.Issue = "node_drain_steps_unverified"
	case report.StartedAt.Before(verified.terminalEvent.RecordedAt) || report.StartedAt.Before(policy.From) ||
		report.CheckedAt.Before(report.StartedAt) || report.CheckedAt.After(policy.Until) || report.CheckedAt.Sub(report.StartedAt) > time.Minute:
		result.Issue = "node_drain_window_unverified"
	case report.KubernetesGitVersion != c.ProviderAPIVersion || report.InventoryVersion.Version != c.ProviderAPIVersion ||
		report.InventoryVersion.ObservedAt.Before(report.Plan.VersionObservedAt) || report.InventoryVersion.ObservedAt.After(report.StartedAt):
		result.Issue = "node_drain_version_unverified"
	default:
		result.Passed, result.CheckedAt, result.Observation = true, &report.CheckedAt, report.Observation
	}
	return result
}

func releaseNodeDrainEventsMatch(report operations.NodeDrainEvidenceReport, verified releaseVerifiedOperation) bool {
	lifecycle := report.Lifecycle
	return lifecycle.Valid(report.Operation) && lifecycle.Approval.CursorFingerprint == verified.approvalEvent.CursorFingerprint &&
		lifecycle.Dispatch.CursorFingerprint == verified.dispatchEvent.CursorFingerprint &&
		lifecycle.Complete.CursorFingerprint == verified.terminalEvent.CursorFingerprint
}

func releaseNodeDrainPlanMatches(report operations.NodeDrainEvidenceReport, intent *operations.NodeDrainIntent) bool {
	plan := report.Plan
	if intent == nil || plan.NodeDrainTarget != intent.NodeDrainTarget || plan.Fingerprint != intent.Fingerprint ||
		plan.Snapshot != intent.Snapshot || plan.CredentialRevision != intent.CredentialRevision ||
		plan.OwnershipRevision != intent.OwnershipRevision || plan.KubernetesVersion != intent.KubernetesVersion ||
		!plan.VersionObservedAt.Equal(intent.VersionObservedAt) ||
		!operations.ValidNodeDrainEvidenceSteps(plan.NodeDrainTarget, report.Lifecycle, report.Steps) {
		return false
	}
	return slices.Equal(report.Steps, intent.Steps)
}
