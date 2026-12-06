package commands

import (
	"crypto/sha256"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

const databaseRecoveryReleaseAction = "recover-database-instance"

type releaseDatabaseRecoveryCase struct {
	operations.DatabaseRecoveryEvidenceIntent
	Receipt string                  `json:"receipt"`
	Data    releaseRecoveryDataCase `json:"data"`
}

func validReleaseDatabaseRecoveryCase(policy operationReleasePolicy, c operationReleaseCase) bool {
	intent := c.DatabaseRecovery
	if c.Action != databaseRecoveryReleaseAction || c.ExpectedStatus != "succeeded" {
		return intent == nil
	}
	if intent == nil || c.Target == nil || c.Target.ResourceKind != provider.DatabaseInstance || c.Target.VolumeID != "" ||
		!policy.RequireAPIRevision || !policy.RequireWorkerRevision || !releaseIdentifier(intent.TargetRegion) ||
		!validReleaseHex(intent.SpecSHA256, sha256.Size) || !intent.Data.valid(policy) {
		return false
	}
	if intent.TargetRegion != c.Region && (c.Provider != provider.TencentCVM || intent.Engine != "sqlserver") {
		return false
	}
	version := intent.APIVersion(c.Provider, c.Target.AssetID)
	return version != "" && version == c.ProviderAPIVersion &&
		(intent.Receipt == "native" || (intent.Receipt == "absent" && c.Provider == provider.TencentCVM && intent.Engine == "mysql"))
}

func verifyReleaseDatabaseRecoveryEvidence(archive releaseArchive, policy operationReleasePolicy, c operationReleaseCase,
	entry operationEvidenceRecord, verified releaseVerifiedOperation,
) (*releaseRecoveryTimings, string) {
	op := verified.operation
	intent := op.DatabaseRecoveryIntent
	approved := c.DatabaseRecovery
	if intent == nil || !intent.ValidFor(c.Provider) || intent.SourceID != op.AssetID || intent.RecoveryEngine() != approved.Engine ||
		intent.TargetID != approved.TargetID || intent.TargetRegion(c.Region) != approved.TargetRegion ||
		(intent.DestinationID != "" && (intent.DestinationID != approved.TargetID || intent.DestinationRevision != approved.TargetOwnershipRevision)) {
		return nil, "database_recovery_intent_mismatch"
	}
	specSHA256, err := operations.DatabaseRecoverySpecSHA256(intent.DatabaseRecovery)
	if err != nil || specSHA256 != approved.SpecSHA256 {
		return nil, "database_recovery_intent_mismatch"
	}
	if op.OutcomeReason != operations.DatabaseRecoveryObserved || !releaseSettingLifecycleOrdered(verified, verified.terminalEvent) {
		return nil, "database_recovery_lifecycle_unverified"
	}
	if (approved.Receipt == "absent") != (op.ProviderRequestID == "") ||
		!operations.ValidDatabaseRecoveryEvidenceReceipt(c.Provider, intent.DatabaseRecovery, op.ProviderRequestID) {
		return nil, "database_recovery_receipt_unverified"
	}
	var report operations.DatabaseRecoveryEvidenceReport
	data, ok := archive.readVerifiedWithin(entry.RawResult, 64<<10)
	if !ok || !models.DecodeUniqueJSONObject(data, &report, true) || report.Version != operations.DatabaseRecoveryEvidenceVersion {
		return nil, "database_recovery_artifact_unverified"
	}
	if report.BuildRevision != policy.Revision || report.ProviderAPIVersion != c.ProviderAPIVersion {
		return nil, "database_recovery_version_unverified"
	}
	if report.Tenant != policy.Tenant || report.Project != policy.Project || report.Operation != op.ID || report.Provider != c.Provider ||
		report.Account != c.Account || report.Region != c.Region || report.AssetID != op.AssetID || report.Intent != approved.DatabaseRecoveryEvidenceIntent {
		return nil, "database_recovery_evidence_target_mismatch"
	}
	if !releaseEventsMatch(report.Lifecycle, verified) || report.StartedAt.Before(policy.From) ||
		report.StartedAt.Before(verified.terminalEvent.RecordedAt) || report.CheckedAt.Before(report.StartedAt) ||
		report.CheckedAt.After(policy.Until) || report.CheckedAt.Sub(report.StartedAt) > time.Minute {
		return nil, "database_recovery_evidence_window_unverified"
	}
	if !report.Passed || report.Failure != "" || report.ReadbackFingerprint != approved.ReadbackFingerprint(op.ProviderRequestID) {
		return nil, "database_recovery_readback_unverified"
	}
	return verifyReleaseRecoveryData(models.DatabaseRecoveryData, archive, policy, approved.Data, entry.DatabaseRecoveryData,
		entry.RawResult.SHA256, databaseRecoveryDataControl(report), verified, intent.RestoreTime)
}
