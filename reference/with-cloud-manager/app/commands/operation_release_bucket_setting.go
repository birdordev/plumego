package commands

import (
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

type releaseBucketSettingCase struct {
	operations.BucketSettingEvidenceIntent
	Receipt string `json:"receipt"`
}

func validReleaseBucketSettingCase(policy operationReleasePolicy, c operationReleaseCase) bool {
	if operations.BucketSettingObservedReason(c.Action) == "" || c.ExpectedStatus != "succeeded" {
		return c.BucketSetting == nil
	}
	setting := c.BucketSetting
	return setting != nil && c.Target != nil && c.Target.ResourceKind == provider.ObjectBucket && c.Target.VolumeID == "" &&
		c.Region == provider.ObjectBucketGlobalScope && c.ProviderAPIVersion == operations.BucketSettingEvidenceProtocol(c.Provider) &&
		models.ValidRequestSegment(setting.Location) && setting.Valid(c.Provider, c.Action, c.Target.AssetID) &&
		policy.RequireAPIRevision && policy.RequireWorkerRevision && (setting.Receipt == "native" || setting.Receipt == "absent")
}

func releaseSettingLifecycleOrdered(verified releaseVerifiedOperation, last operations.OperationEvent) bool {
	approval, dispatch, observing := verified.approvalEvent, verified.dispatchEvent, verified.settingObservingEvent
	return approval.Sequence > 0 && approval.Sequence < dispatch.Sequence && dispatch.Sequence < observing.Sequence && observing.Sequence < last.Sequence &&
		!approval.RecordedAt.After(dispatch.RecordedAt) && !dispatch.RecordedAt.After(observing.RecordedAt) && !observing.RecordedAt.After(last.RecordedAt)
}

func releaseBucketSettingLifecycleIssue(c operationReleaseCase, op operations.Operation, verified releaseVerifiedOperation, last operations.OperationEvent) string {
	if c.BucketSetting == nil {
		return ""
	}
	if !releaseSettingLifecycleOrdered(verified, last) {
		return "bucket_setting_lifecycle_unverified"
	}
	if (c.BucketSetting.Receipt == "absent") != (op.ProviderRequestID == "") {
		return "bucket_setting_receipt_unverified"
	}
	return ""
}

func releaseBucketSettingEvidenceIssue(archive releaseArchive, policy operationReleasePolicy, c operationReleaseCase, entry operationEvidenceRecord, verified releaseVerifiedOperation) string {
	op := verified.operation
	intent := c.BucketSetting.BucketSettingEvidenceIntent
	if op.BucketSettingEvidenceIntent() != intent {
		return "bucket_setting_intent_mismatch"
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
