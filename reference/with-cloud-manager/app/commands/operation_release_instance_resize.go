package commands

import (
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

const maxReleaseInstanceResizeResult = 16 << 10

type releaseInstanceResizeCase struct {
	CurrentType   string `json:"current_type"`
	TargetType    string `json:"target_type"`
	ReceiptSource string `json:"receipt_source"`
}

func validReleaseInstanceResizeCase(policy operationReleasePolicy, c operationReleaseCase) bool {
	if c.InstanceResize == nil {
		return !policy.RequireRolloutCoverage || c.Action != "resize-instance" || c.ExpectedStatus != "succeeded"
	}
	resize := c.InstanceResize
	if c.Action != "resize-instance" || c.ExpectedStatus != "succeeded" || c.Target == nil || c.Target.ResourceKind != provider.Instance ||
		c.Target.VolumeID != "" || c.ProviderAPIVersion == "" || !policy.RequireAPIRevision || !policy.RequireWorkerRevision ||
		(resize.ReceiptSource != "native" && resize.ReceiptSource != "audit") {
		return false
	}
	change := provider.InstanceResize{ID: c.Target.AssetID, CurrentType: resize.CurrentType, TargetType: resize.TargetType,
		AcceptAutoStart: c.Provider == provider.TencentCVM}
	return change.ValidFor(c.Provider)
}

type releaseInstanceResizeResult struct {
	PolicySHA256       string    `json:"policy_sha256"`
	Case               string    `json:"case"`
	Operation          string    `json:"operation_id"`
	Provider           string    `json:"provider"`
	Account            string    `json:"account"`
	Region             string    `json:"region"`
	AssetID            string    `json:"asset_id"`
	ProviderAPIVersion string    `json:"provider_api_version"`
	CurrentType        string    `json:"current_type"`
	TargetType         string    `json:"target_type"`
	ReceiptSource      string    `json:"receipt_source"`
	ReceiptSHA256      string    `json:"provider_receipt_sha256"`
	PowerState         string    `json:"power_state"`
	RequestedAt        time.Time `json:"requested_at"`
	AcceptedAt         time.Time `json:"provider_accepted_at"`
	ObservedAt         time.Time `json:"observed_at"`
	WriteAttempts      int       `json:"write_attempts"`
	Version            int       `json:"version"`
}

func releaseInstanceResizeEvidenceIssue(archive releaseArchive, policyDigest string, c operationReleaseCase,
	entry operationEvidenceRecord, verified releaseVerifiedOperation) string {
	raw, ok := archive.readVerifiedWithin(entry.RawResult, maxReleaseInstanceResizeResult)
	var result releaseInstanceResizeResult
	if !ok || !models.DecodeUniqueJSONObject(raw, &result, true) {
		return "instance_resize_provider_result_unverified"
	}
	return result.issue(policyDigest, c, verified)
}

func (result releaseInstanceResizeResult) issue(policyDigest string, c operationReleaseCase, verified releaseVerifiedOperation) string {
	resize := c.InstanceResize
	op := verified.operation
	intent := op.InstanceResizeIntent
	autoStart := c.Provider == provider.TencentCVM
	if intent == nil || intent.CurrentType != resize.CurrentType || intent.TargetType != resize.TargetType ||
		intent.AcceptAutoStart != autoStart || intent.OwnershipRevision <= 0 {
		return "instance_resize_intent_mismatch"
	}
	expectedReason, power := operations.InstanceTypeObserved, "stopped"
	if resize.ReceiptSource == "audit" {
		expectedReason = operations.InstanceTypeObservedFromAudit
	}
	if autoStart {
		power = "running"
	}
	if op.OutcomeReason != expectedReason || op.ProviderRequestID == "" {
		return "instance_resize_receipt_source_unverified"
	}
	if result.Version != 1 || result.PolicySHA256 != policyDigest || result.Case != c.Name || result.Operation != op.ID ||
		result.Provider != c.Provider || result.Account != c.Account || result.Region != c.Region || result.AssetID != op.AssetID ||
		result.ProviderAPIVersion != c.ProviderAPIVersion || result.CurrentType != resize.CurrentType || result.TargetType != resize.TargetType ||
		result.ReceiptSource != resize.ReceiptSource || result.ReceiptSHA256 != releaseSHA256([]byte(op.ProviderRequestID)) ||
		result.PowerState != power || result.WriteAttempts != 1 || result.RequestedAt.Before(verified.dispatchEvent.RecordedAt) ||
		result.AcceptedAt.Before(result.RequestedAt) || result.ObservedAt.Before(result.AcceptedAt) ||
		result.ObservedAt.Before(verified.resizeObservingEvent.RecordedAt) ||
		result.ObservedAt.After(verified.terminalEvent.RecordedAt) {
		return "instance_resize_provider_result_mismatch"
	}
	return ""
}
