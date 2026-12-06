package commands

import (
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

type releaseBucketSettingCase struct {
	operations.BucketSettingEvidenceIntent
	Receipt                 string `json:"receipt"`
	RequireRetentionBlock   bool   `json:"require_retention_block,omitempty"`
	RequireReplicationBlock bool   `json:"require_replication_block,omitempty"`
}

func (s releaseBucketSettingCase) preflightRejection() (reason, issuePrefix string) {
	if s.RequireRetentionBlock {
		return operations.BucketVersioningRetentionProtected, "bucket_retention_"
	}
	if s.RequireReplicationBlock {
		return operations.BucketVersioningReplicationProtected, "bucket_replication_"
	}
	return "", ""
}

func validReleaseBucketSettingCase(policy operationReleasePolicy, c operationReleaseCase) bool {
	setting := c.BucketSetting
	if setting == nil {
		return c.ExpectedStatus != "succeeded" || operations.BucketSettingObservedReason(c.Action) == ""
	}
	if c.Target == nil || c.Target.ResourceKind != provider.ObjectBucket || c.Target.VolumeID != "" ||
		c.Region != provider.ObjectBucketGlobalScope || c.ProviderAPIVersion != operations.BucketSettingEvidenceProtocol(c.Provider) ||
		!models.ValidRequestSegment(setting.Location) || !setting.Valid(c.Provider, c.Action, c.Target.AssetID) ||
		!policy.RequireAPIRevision || !policy.RequireWorkerRevision {
		return false
	}
	if setting.RequireRetentionBlock || setting.RequireReplicationBlock {
		if (setting.RequireRetentionBlock && setting.RequireReplicationBlock) || c.Action != "set-bucket-versioning" ||
			c.ExpectedStatus != "failed" || !c.ExpectNoDispatch || setting.Receipt != "absent" {
			return false
		}
		return !setting.RequireRetentionBlock || setting.Target == string(provider.BucketVersioningSuspended)
	}
	return c.ExpectedStatus == "succeeded" && (setting.Receipt == "native" || setting.Receipt == "absent")
}

func releaseSettingLifecycleOrdered(verified releaseVerifiedOperation, last operations.OperationEvent) bool {
	approval, dispatch, observing := verified.approvalEvent, verified.dispatchEvent, verified.settingObservingEvent
	return approval.Sequence > 0 && approval.Sequence < dispatch.Sequence && dispatch.Sequence < observing.Sequence && observing.Sequence < last.Sequence &&
		!approval.RecordedAt.After(dispatch.RecordedAt) && !dispatch.RecordedAt.After(observing.RecordedAt) && !observing.RecordedAt.After(last.RecordedAt)
}

func releaseBucketSettingLifecycleIssue(policy operationReleasePolicy, c operationReleaseCase, op operations.Operation, verified releaseVerifiedOperation, last operations.OperationEvent) string {
	if c.BucketSetting == nil {
		return ""
	}
	if reason, prefix := c.BucketSetting.preflightRejection(); reason != "" {
		return releaseBucketPreflightRejectionIssue(policy, op, verified.approvalEvent, last, reason, prefix)
	}
	if !releaseSettingLifecycleOrdered(verified, last) {
		return "bucket_setting_lifecycle_unverified"
	}
	if (c.BucketSetting.Receipt == "absent") != (op.ProviderRequestID == "") {
		return "bucket_setting_receipt_unverified"
	}
	return ""
}

func releaseBucketPreflightRejectionIssue(policy operationReleasePolicy, op operations.Operation, approved, final operations.OperationEvent, reason, prefix string) string {
	if op.OutcomeReason != reason {
		return prefix + "block_reason_unverified"
	}
	if approved.Sequence == 0 || final.Sequence <= approved.Sequence || final.RecordedAt.Before(approved.RecordedAt) ||
		approved.CursorFingerprint != approved.CursorFingerprintFor(op.ID) {
		return prefix + "approval_unverified"
	}
	evidence := final.PreflightEvidence
	if evidence == nil || evidence.OutcomeReason != reason || final.DispatchWorkerRevision != "" || final.PowerEvidence != nil ||
		final.CursorFingerprint != final.CursorFingerprintFor(op.ID) {
		return prefix + "preflight_event_unverified"
	}
	if evidence.WorkerRevision != policy.Revision {
		return prefix + "worker_revision_unverified"
	}
	return ""
}

func releaseBucketSettingEvidenceIssue(archive releaseArchive, policy operationReleasePolicy, c operationReleaseCase, entry operationEvidenceRecord, verified releaseVerifiedOperation) string {
	op := verified.operation
	intent := c.BucketSetting.BucketSettingEvidenceIntent
	if op.BucketSettingEvidenceIntent() != intent {
		return "bucket_setting_intent_mismatch"
	}
	if reason, prefix := c.BucketSetting.preflightRejection(); reason != "" {
		var archived operations.OperationEvent
		data, ok := archive.readVerifiedWithin(entry.RawResult, 64<<10)
		if !ok || !models.DecodeUniqueJSONObject(data, &archived, true) || archived.PowerEvidence != nil ||
			archived.CursorFingerprint != verified.terminalEvent.CursorFingerprint || archived.CursorFingerprint != archived.CursorFingerprintFor(op.ID) {
			return prefix + "artifact_unverified"
		}
		return ""
	}
	if op.OutcomeReason != operations.BucketSettingObservedReason(c.Action) {
		return "bucket_setting_readback_unverified"
	}
	var report operations.BucketSettingEvidenceReport
	data, ok := archive.readVerifiedWithin(entry.RawResult, 64<<10)
	if !ok || !models.DecodeUniqueJSONObject(data, &report, true) || report.Version != operations.BucketSettingEvidenceVersion {
		return "bucket_setting_artifact_unverified"
	}
	if report.BuildRevision != policy.Revision || report.ProviderAPIVersion != c.ProviderAPIVersion {
		return "bucket_setting_version_unverified"
	}
	if report.Tenant != policy.Tenant || report.Project != policy.Project || report.Operation != op.ID || report.Provider != c.Provider ||
		report.Account != c.Account || report.AssetID != op.AssetID || report.Action != c.Action || report.Intent != intent {
		return "bucket_setting_evidence_target_mismatch"
	}
	if !releaseEventsMatch(report.Lifecycle, verified) || report.StartedAt.Before(policy.From) || report.StartedAt.Before(verified.terminalEvent.RecordedAt) ||
		report.CheckedAt.Before(report.StartedAt) || report.CheckedAt.After(policy.Until) || report.CheckedAt.Sub(report.StartedAt) > time.Minute {
		return "bucket_setting_evidence_window_unverified"
	}
	receipt := ""
	if op.ProviderRequestID != "" {
		receipt = releaseSHA256([]byte(op.ProviderRequestID))
	}
	if report.ReceiptSHA256 != receipt {
		return "bucket_setting_receipt_unverified"
	}
	if !report.Passed || report.Failure != "" || report.ObservedState != intent.Target {
		return "bucket_setting_readback_unverified"
	}
	return ""
}
