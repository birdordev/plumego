package commands

import (
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

const databaseRenameReleaseAction = "rename-database-instance"

type releaseDatabaseRenameCase struct {
	operations.DatabaseRenameView
	Receipt string `json:"receipt"`
}

func validReleaseDatabaseRenameCase(policy operationReleasePolicy, c operationReleaseCase) bool {
	if c.Action != databaseRenameReleaseAction || c.ExpectedStatus != "succeeded" {
		return c.DatabaseRename == nil
	}
	intent := c.DatabaseRename
	if intent == nil || c.Target == nil || c.Target.ResourceKind != provider.DatabaseInstance || c.Target.VolumeID != "" ||
		!policy.RequireAPIRevision || !policy.RequireWorkerRevision || intent.OwnershipRevision <= 0 || intent.CredentialRevision <= 0 {
		return false
	}
	change := intent.Change(c.Target.AssetID)
	return change.ValidFor(c.Provider) && c.ProviderAPIVersion == change.APIVersion() && (intent.Receipt == "native" || intent.Receipt == "absent")
}

func releaseDatabaseRenameEvidenceIssue(archive releaseArchive, policy operationReleasePolicy, c operationReleaseCase, entry operationEvidenceRecord, verified releaseVerifiedOperation) string {
	op := verified.operation
	intent := c.DatabaseRename.DatabaseRenameView
	if op.DatabaseRenameIntent == nil || *op.DatabaseRenameIntent != intent {
		return "database_rename_intent_mismatch"
	}
	if op.OutcomeReason != operations.DatabaseRenameObserved || !releaseSettingLifecycleOrdered(verified, verified.terminalEvent) {
		return "database_rename_lifecycle_unverified"
	}
	var report operations.DatabaseRenameEvidenceReport
	data, ok := archive.readVerifiedWithin(entry.RawResult, 64<<10)
	if !ok || !models.DecodeUniqueJSONObject(data, &report, true) || report.Version != operations.DatabaseRenameEvidenceVersion {
		return "database_rename_artifact_unverified"
	}
	if report.BuildRevision != policy.Revision || report.ProviderAPIVersion != c.ProviderAPIVersion {
		return "database_rename_version_unverified"
	}
	if report.Tenant != policy.Tenant || report.Project != policy.Project || report.Operation != op.ID || report.Provider != c.Provider ||
		report.Account != c.Account || report.Region != c.Region || report.AssetID != op.AssetID || report.Intent != intent {
		return "database_rename_evidence_target_mismatch"
	}
	if !releaseEventsMatch(report.Lifecycle, verified) || report.StartedAt.Before(policy.From) || report.StartedAt.Before(verified.terminalEvent.RecordedAt) ||
		report.CheckedAt.Before(report.StartedAt) || report.CheckedAt.After(policy.Until) || report.CheckedAt.Sub(report.StartedAt) > time.Minute {
		return "database_rename_evidence_window_unverified"
	}
	receipt := ""
	if op.ProviderRequestID != "" {
		receipt = releaseSHA256([]byte(op.ProviderRequestID))
	}
	if (c.DatabaseRename.Receipt == "absent") != (receipt == "") || report.ReceiptSHA256 != receipt {
		return "database_rename_receipt_unverified"
	}
	if !report.Passed || report.Failure != "" || report.ObservedName != intent.Name {
		return "database_rename_readback_unverified"
	}
	return ""
}
