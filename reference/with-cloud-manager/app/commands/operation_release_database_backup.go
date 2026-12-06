package commands

import (
	"time"

	"with-cloud-manager/app/models"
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
	var report operations.DatabaseBackupEvidenceReport
	data, ok := archive.readVerifiedWithin(entry.RawResult, 64<<10)
	if !ok || !models.DecodeUniqueJSONObject(data, &report, true) || report.Version != operations.DatabaseBackupEvidenceVersion {
		return "database_backup_artifact_unverified"
	}
	if report.BuildRevision != policy.Revision || report.ProviderAPIVersion != c.ProviderAPIVersion {
		return "database_backup_version_unverified"
	}
	if report.Tenant != policy.Tenant || report.Project != policy.Project || report.Operation != op.ID || report.Provider != c.Provider ||
		report.Account != c.Account || report.Region != c.Region || report.AssetID != op.AssetID || report.Intent != intent.DatabaseBackupEvidenceIntent {
		return "database_backup_evidence_target_mismatch"
	}
	if !releaseEventsMatch(report.Lifecycle, verified) || report.StartedAt.Before(policy.From) ||
		report.StartedAt.Before(verified.terminalEvent.RecordedAt) || report.CheckedAt.Before(report.StartedAt) ||
		report.CheckedAt.After(policy.Until) || report.CheckedAt.Sub(report.StartedAt) > time.Minute ||
		report.CheckedAt.Sub(verified.dispatchEvent.RecordedAt) > provider.DatabaseBackupWindow {
		return "database_backup_evidence_window_unverified"
	}
	if !report.Passed || report.Failure != "" || report.BackupFingerprint != intent.EvidenceFingerprint(op.ProviderRequestID) {
		return "database_backup_readback_unverified"
	}
	return ""
}
