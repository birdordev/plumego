package commands

import (
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

const cacheBackupReleaseAction = "create-cache-backup"

type releaseCacheBackupCase struct {
	operations.CacheBackupEvidenceIntent
	Receipt string `json:"receipt"`
}

func validReleaseCacheBackupCase(policy operationReleasePolicy, c operationReleaseCase) bool {
	intent := c.CacheBackup
	if c.Action != cacheBackupReleaseAction || c.ExpectedStatus != "succeeded" {
		return intent == nil
	}
	if intent == nil || c.Target == nil || c.Target.ResourceKind != provider.CacheInstance || c.Target.VolumeID != "" ||
		!policy.RequireAPIRevision || !policy.RequireWorkerRevision {
		return false
	}
	version := intent.APIVersion(c.Provider, c.Target.AssetID)
	return version != "" && version == c.ProviderAPIVersion &&
		(intent.Receipt == "native" || (intent.Receipt == "absent" && (c.Provider == provider.HuaweiECS || c.Provider == provider.TencentCVM)))
}

func releaseCacheBackupEvidenceIssue(archive releaseArchive, policy operationReleasePolicy, c operationReleaseCase, entry operationEvidenceRecord, verified releaseVerifiedOperation) string {
	op := verified.operation
	intent, approved := op.CacheBackupIntent, c.CacheBackup
	if intent == nil || intent.CacheBackupEvidenceIntent != approved.CacheBackupEvidenceIntent {
		return "cache_backup_intent_mismatch"
	}
	if op.OutcomeReason != operations.CacheBackupObserved || !releaseSettingLifecycleOrdered(verified, verified.terminalEvent) {
		return "cache_backup_lifecycle_unverified"
	}
	if (approved.Receipt == "absent") != (op.ProviderRequestID == "") || !intent.ValidEvidence(c.Provider, op.ProviderRequestID) {
		return "cache_backup_receipt_unverified"
	}
	report, issue := readReleaseManagedBackupReport(archive, policy, c, entry, verified, "cache_backup_", operations.CacheBackupEvidenceTimeout)
	if issue != "" {
		return issue
	}
	if report.CacheBackup == nil || *report.CacheBackup != intent.CacheBackupEvidenceIntent || report.DatabaseBackup != nil {
		return "cache_backup_evidence_target_mismatch"
	}
	switch c.Provider {
	case provider.AlibabaECS:
		if !report.ReadbackExpiresAt.After(report.CheckedAt) || report.ReadbackExpiresAt.Sub(report.CheckedAt) > provider.CacheBackupCheckpointLifetime {
			return "cache_backup_expiry_unverified"
		}
	default:
		if !report.ReadbackExpiresAt.IsZero() {
			return "cache_backup_expiry_unverified"
		}
	}
	if !report.Passed || report.Failure != "" || report.BackupFingerprint != intent.EvidenceFingerprint(op.ProviderRequestID) {
		return "cache_backup_readback_unverified"
	}
	return ""
}
