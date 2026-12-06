package commands

import (
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

const loadBalancerTLSReleaseAction = "set-load-balancer-tls-policy"

type releaseLoadBalancerTLSCase struct {
	operations.LoadBalancerTLSPolicyView
	Receipt string                                 `json:"receipt"`
	Traffic *operations.LoadBalancerTLSTrafficPlan `json:"traffic,omitempty"`
}

func validReleaseLoadBalancerTLSCase(policy operationReleasePolicy, c operationReleaseCase) bool {
	if c.Action != loadBalancerTLSReleaseAction || c.ExpectedStatus != "succeeded" {
		return c.LoadBalancerTLS == nil
	}
	tls := c.LoadBalancerTLS
	if tls == nil || c.Target == nil || c.Target.ResourceKind != provider.LoadBalancer || c.Target.VolumeID != "" ||
		!policy.RequireAPIRevision || !policy.RequireWorkerRevision || tls.OwnershipRevision <= 0 || tls.CredentialRevision <= 0 ||
		(tls.Receipt != "native" && tls.Receipt != "absent") || (tls.Traffic != nil && !tls.Traffic.Valid()) {
		return false
	}
	change := tls.Change(c.Target.AssetID)
	return change.ValidFor(c.Provider) && change.APIVersion() != "" && c.ProviderAPIVersion == change.APIVersion() &&
		(change.Product == "tencent-clb") == (tls.TencentTLS != nil)
}

func releaseLoadBalancerTLSIntentMatches(expected, actual operations.LoadBalancerTLSPolicyView, assetID string) bool {
	return (expected.TencentTLS == nil) == (actual.TencentTLS == nil) && expected.Change(assetID) == actual.Change(assetID) &&
		expected.OwnershipRevision == actual.OwnershipRevision && expected.CredentialRevision == actual.CredentialRevision
}

func releaseLoadBalancerTLSLifecycleIssue(c operationReleaseCase, op operations.Operation, verified releaseVerifiedOperation, last operations.OperationEvent) string {
	if c.LoadBalancerTLS == nil {
		return ""
	}
	approval, dispatch, observation := verified.approvalEvent, verified.dispatchEvent, verified.loadBalancerTLSObserving
	if approval.Sequence == 0 || approval.Sequence >= dispatch.Sequence || dispatch.Sequence >= observation.Sequence || observation.Sequence >= last.Sequence ||
		approval.RecordedAt.After(dispatch.RecordedAt) || dispatch.RecordedAt.After(observation.RecordedAt) || observation.RecordedAt.After(last.RecordedAt) {
		return "load_balancer_tls_lifecycle_unverified"
	}
	if (c.LoadBalancerTLS.Receipt == "absent") != (op.ProviderRequestID == "") {
		return "load_balancer_tls_receipt_unverified"
	}
	return ""
}

func releaseLoadBalancerTLSEvidenceIssue(archive releaseArchive, policy operationReleasePolicy, c operationReleaseCase, entry operationEvidenceRecord, verified releaseVerifiedOperation) string {
	if c.LoadBalancerTLS == nil {
		return ""
	}
	op := verified.operation
	if op.LoadBalancerTLSPolicyIntent == nil || !releaseLoadBalancerTLSIntentMatches(c.LoadBalancerTLS.LoadBalancerTLSPolicyView, *op.LoadBalancerTLSPolicyIntent, op.AssetID) {
		return "load_balancer_tls_intent_mismatch"
	}
	if op.OutcomeReason != operations.LoadBalancerTLSPolicyObserved {
		return "load_balancer_tls_readback_unverified"
	}
	var report operations.LoadBalancerTLSEvidenceReport
	data, ok := archive.readVerifiedWithin(entry.RawResult, 64<<10)
	if !ok || !models.DecodeUniqueJSONObject(data, &report, true) || report.Version != operations.LoadBalancerTLSEvidenceVersion {
		return "load_balancer_tls_artifact_unverified"
	}
	if report.BuildRevision != policy.Revision || report.ProviderAPIVersion != c.ProviderAPIVersion {
		return "load_balancer_tls_version_unverified"
	}
	if report.Tenant != policy.Tenant || report.Project != policy.Project || report.Operation != op.ID || report.Provider != c.Provider ||
		report.Account != c.Account || report.Region != c.Region || report.AssetID != op.AssetID ||
		!releaseLoadBalancerTLSIntentMatches(*op.LoadBalancerTLSPolicyIntent, report.Intent, op.AssetID) {
		return "load_balancer_tls_evidence_target_mismatch"
	}
	if !releaseEventsMatch(report.Lifecycle, verified) || report.StartedAt.Before(policy.From) || report.StartedAt.Before(verified.terminalEvent.RecordedAt) ||
		report.CheckedAt.Before(report.StartedAt) || report.CheckedAt.After(policy.Until) || report.CheckedAt.Sub(report.StartedAt) > time.Minute {
		return "load_balancer_tls_evidence_window_unverified"
	}
	expectedDigest := ""
	if op.ProviderRequestID != "" {
		expectedDigest = releaseSHA256([]byte(op.ProviderRequestID))
	}
	if report.ReceiptSHA256 != expectedDigest {
		return "load_balancer_tls_receipt_unverified"
	}
	if report.ObservedPolicy == nil || *report.ObservedPolicy != c.LoadBalancerTLS.Policy {
		return "load_balancer_tls_readback_unverified"
	}
	traffic := c.LoadBalancerTLS.Traffic
	if (traffic == nil) != (report.Traffic == nil) || (traffic != nil && !report.Traffic.Matches(*traffic)) {
		return "load_balancer_tls_traffic_unverified"
	}
	if !report.Passed || report.Failure != "" {
		return "load_balancer_tls_readback_unverified"
	}
	return ""
}
