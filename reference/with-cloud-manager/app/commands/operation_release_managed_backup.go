package commands

import (
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
)

func readReleaseManagedBackupReport(archive releaseArchive, policy operationReleasePolicy, c operationReleaseCase,
	entry operationEvidenceRecord, verified releaseVerifiedOperation, prefix string, timeout time.Duration,
) (operations.ManagedBackupEvidenceReport, string) {
	op := verified.operation
	var report operations.ManagedBackupEvidenceReport
	data, ok := archive.readVerifiedWithin(entry.RawResult, 64<<10)
	if !ok || !models.DecodeUniqueJSONObject(data, &report, true) || report.Version != operations.ManagedBackupEvidenceVersion {
		return report, prefix + "artifact_unverified"
	}
	if report.BuildRevision != policy.Revision || report.ProviderAPIVersion != c.ProviderAPIVersion {
		return report, prefix + "version_unverified"
	}
	if report.Tenant != policy.Tenant || report.Project != policy.Project || report.Operation != op.ID || report.Provider != c.Provider ||
		report.Account != c.Account || report.Region != c.Region || report.AssetID != op.AssetID {
		return report, prefix + "evidence_target_mismatch"
	}
	if !releaseEventsMatch(report.Lifecycle, verified) || report.StartedAt.Before(policy.From) ||
		report.StartedAt.Before(verified.terminalEvent.RecordedAt) || report.CheckedAt.Before(report.StartedAt) ||
		report.CheckedAt.After(policy.Until) || report.CheckedAt.Sub(report.StartedAt) > timeout {
		return report, prefix + "evidence_window_unverified"
	}
	return report, ""
}
