package commands

import (
	"crypto/sha256"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

const cacheRecoveryReleaseAction = "recover-cache-instance"

type releaseCacheRecoveryCase struct {
	operations.CacheRecoveryEvidenceIntent
	Receipt string                  `json:"receipt"`
	Data    releaseRecoveryDataCase `json:"data"`
}

func validReleaseCacheRecoveryCase(policy operationReleasePolicy, c operationReleaseCase) bool {
	intent := c.CacheRecovery
	if c.Action != cacheRecoveryReleaseAction || c.ExpectedStatus != "succeeded" {
		return intent == nil
	}
	if intent == nil || c.Target == nil || c.Target.ResourceKind != provider.CacheInstance || c.Target.VolumeID != "" ||
		!policy.RequireAPIRevision || !policy.RequireWorkerRevision || !validReleaseHex(intent.SpecSHA256, sha256.Size) || !intent.Data.valid(policy) ||
		(intent.ClassicBackupSHA256 != "" && (c.Provider != provider.AlibabaECS || !validReleaseHex(intent.ClassicBackupSHA256, sha256.Size))) {
		return false
	}
	version := intent.APIVersion(c.Provider, c.Target.AssetID)
	return version != "" && version == c.ProviderAPIVersion && (intent.Receipt == "native" || intent.Receipt == "absent")
}

func verifyReleaseCacheRecoveryEvidence(archive releaseArchive, policy operationReleasePolicy, c operationReleaseCase,
	entry operationEvidenceRecord, verified releaseVerifiedOperation,
) (*releaseRecoveryTimings, string) {
	op := verified.operation
	intent := op.CacheRecoveryIntent
	approved := c.CacheRecovery
	if intent == nil || !intent.ValidFor(c.Provider) || intent.SourceID != op.AssetID || intent.TargetID != approved.TargetID ||
		intent.ClassicBackupSHA256 != approved.ClassicBackupSHA256 || (intent.BackupOperationID != "") != (intent.ClassicBackupSHA256 != "") ||
		(intent.DestinationID != "" && (intent.DestinationID != approved.TargetID || intent.DestinationRevision != approved.TargetOwnershipRevision)) {
		return nil, "cache_recovery_intent_mismatch"
	}
	specSHA256, err := operations.CacheRecoverySpecSHA256(intent.CacheRecovery)
	if err != nil || specSHA256 != approved.SpecSHA256 {
		return nil, "cache_recovery_intent_mismatch"
	}
	if op.OutcomeReason != operations.CacheRecoveryObserved || !releaseSettingLifecycleOrdered(verified, verified.terminalEvent) {
		return nil, "cache_recovery_lifecycle_unverified"
	}
	if (approved.Receipt == "absent") != (op.ProviderRequestID == "") || !operations.ValidCacheRecoveryEvidenceReceipt(op.ProviderRequestID) {
		return nil, "cache_recovery_receipt_unverified"
	}
	var report operations.CacheRecoveryEvidenceReport
	data, ok := archive.readVerifiedWithin(entry.RawResult, 64<<10)
	if !ok || !models.DecodeUniqueJSONObject(data, &report, true) || report.Version != operations.CacheRecoveryEvidenceVersion {
		return nil, "cache_recovery_artifact_unverified"
	}
	if report.BuildRevision != policy.Revision || report.ProviderAPIVersion != c.ProviderAPIVersion {
		return nil, "cache_recovery_version_unverified"
	}
	if report.Tenant != policy.Tenant || report.Project != policy.Project || report.Operation != op.ID || report.Provider != c.Provider ||
		report.Account != c.Account || report.Region != c.Region || report.AssetID != op.AssetID || report.Intent != approved.CacheRecoveryEvidenceIntent {
		return nil, "cache_recovery_evidence_target_mismatch"
	}
	if !releaseEventsMatch(report.Lifecycle, verified) || report.StartedAt.Before(policy.From) ||
		report.StartedAt.Before(verified.terminalEvent.RecordedAt) || report.CheckedAt.Before(report.StartedAt) ||
		report.CheckedAt.After(policy.Until) || report.CheckedAt.Sub(report.StartedAt) > time.Minute {
		return nil, "cache_recovery_evidence_window_unverified"
	}
	if !report.Passed || report.Failure != "" || report.ReadbackFingerprint != approved.ReadbackFingerprint(op.ProviderRequestID) {
		return nil, "cache_recovery_readback_unverified"
	}
	return verifyReleaseRecoveryData(models.CacheRecoveryData, archive, policy, approved.Data, entry.CacheRecoveryData,
		entry.RawResult.SHA256, cacheRecoveryDataControl(report), verified, time.Time{})
}
