package commands

import (
	"time"

	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

const databaseBackupReleaseAction = "create-database-backup"

type releaseDatabaseBackupCase struct {
	operations.DatabaseBackupEvidenceIntent
	Receipt string `json:"receipt"`
}

func validReleaseDatabaseBackupCase(policy operationReleasePolicy, c operationReleaseCase) bool {
	intent := c.DatabaseBackup
	if c.Action != databaseBackupReleaseAction || c.ExpectedStatus != "succeeded" {
		return intent == nil
	}
	if intent == nil || c.Target == nil || c.Target.ResourceKind != provider.DatabaseInstance || c.Target.VolumeID != "" ||
		!policy.RequireAPIRevision || !policy.RequireWorkerRevision {
		return false
	}
	version := intent.APIVersion(c.Provider, c.Target.AssetID)
	return version != "" && version == c.ProviderAPIVersion &&
		(intent.Receipt == "native" || (intent.Receipt == "absent" && c.Provider == provider.HuaweiECS))
}

func releaseDatabaseBackupEvidenceIssue(archive releaseArchive, policy operationReleasePolicy, c operationReleaseCase, entry operationEvidenceRecord, verified releaseVerifiedOperation) string {
	op := verified.operation
	intent := op.DatabaseBackupIntent
	approved := c.DatabaseBackup
	if intent == nil || intent.DatabaseBackupEvidenceIntent != approved.DatabaseBackupEvidenceIntent {
		return "database_backup_intent_mismatch"
	}
	if op.OutcomeReason != operations.DatabaseBackupObserved || !releaseSettingLifecycleOrdered(verified, verified.terminalEvent) {
		return "database_backup_lifecycle_unverified"
	}
	receipt := intent.Receipt(op.ProviderRequestID)
	if (approved.Receipt == "absent") != (op.ProviderRequestID == "") ||
		!receipt.Matches(c.Provider, intent.Engine, intent.BackupID) {
		return "database_backup_receipt_unverified"
	}
	report, issue := readReleaseManagedBackupReport(archive, policy, c, entry, verified, "database_backup_", time.Minute)
	if issue != "" {
		return issue
	}
	if report.DatabaseBackup == nil || *report.DatabaseBackup != intent.DatabaseBackupEvidenceIntent || report.CacheBackup != nil || !report.ReadbackExpiresAt.IsZero() {
		return "database_backup_evidence_target_mismatch"
	}
	if report.CheckedAt.Sub(verified.dispatchEvent.RecordedAt) > provider.DatabaseBackupWindow {
		return "database_backup_evidence_window_unverified"
	}
	if !report.Passed || report.Failure != "" || report.BackupFingerprint != intent.EvidenceFingerprint(op.ProviderRequestID) {
		return "database_backup_readback_unverified"
	}
	return ""
}
