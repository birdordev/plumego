package commands

import (
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

const (
	databaseRenameReleaseAction = "rename-database-instance"
	cacheRenameReleaseAction    = "rename-cache-instance"
)

type releaseManagedRenameCase struct {
	operations.ManagedRenameView
	Receipt string `json:"receipt"`
}

func (c operationReleaseCase) managedRenameCase() *releaseManagedRenameCase {
	if c.CacheRename != nil {
		return c.CacheRename
	}
	return c.DatabaseRename
}

func validReleaseManagedRenameCase(policy operationReleasePolicy, c operationReleaseCase) bool {
	var kind provider.Kind
	switch c.Action {
	case databaseRenameReleaseAction:
		kind = provider.DatabaseInstance
	case cacheRenameReleaseAction:
		kind = provider.CacheInstance
	}
	if (c.DatabaseRename != nil && kind != provider.DatabaseInstance) ||
		(c.CacheRename != nil && kind != provider.CacheInstance) {
		return false
	}
	intent := c.managedRenameCase()
	if kind == "" || c.ExpectedStatus != "succeeded" {
		return intent == nil
	}
	if intent == nil || c.Target == nil || c.Target.ResourceKind != kind || c.Target.VolumeID != "" ||
		!policy.RequireAPIRevision || !policy.RequireWorkerRevision {
		return false
	}
	version := intent.ValidatedAPIVersion(kind, c.Provider, c.Target.AssetID)
	return version != "" && version == c.ProviderAPIVersion && (intent.Receipt == "native" || intent.Receipt == "absent")
}

func releaseManagedRenameEvidenceIssue(archive releaseArchive, policy operationReleasePolicy, c operationReleaseCase, entry operationEvidenceRecord, verified releaseVerifiedOperation) string {
	op := verified.operation
	approved := c.managedRenameCase()
	intent := approved.ManagedRenameView
	prefix, observed := "database_rename_", operations.DatabaseRenameObserved
	if c.Action == cacheRenameReleaseAction {
		prefix, observed = "cache_rename_", operations.CacheRenameObserved
	}
	stored := op.ManagedRenameIntent()
	if stored == nil || *stored != intent {
		return prefix + "intent_mismatch"
	}
	if op.OutcomeReason != observed || !releaseSettingLifecycleOrdered(verified, verified.terminalEvent) {
		return prefix + "lifecycle_unverified"
	}
	var report operations.ManagedRenameEvidenceReport
	data, ok := archive.readVerifiedWithin(entry.RawResult, 64<<10)
	if !ok || !models.DecodeUniqueJSONObject(data, &report, true) || report.Version != operations.ManagedRenameEvidenceVersion {
		return prefix + "artifact_unverified"
	}
	if report.BuildRevision != policy.Revision || report.ProviderAPIVersion != c.ProviderAPIVersion {
		return prefix + "version_unverified"
	}
	readback := report.RenameIntent(op.ResourceKind)
	if report.Tenant != policy.Tenant || report.Project != policy.Project || report.Operation != op.ID || report.Provider != c.Provider ||
		report.Account != c.Account || report.Region != c.Region || report.AssetID != op.AssetID || readback == nil || *readback != intent {
		return prefix + "evidence_target_mismatch"
	}
	if !releaseEventsMatch(report.Lifecycle, verified) || report.StartedAt.Before(policy.From) || report.StartedAt.Before(verified.terminalEvent.RecordedAt) ||
		report.CheckedAt.Before(report.StartedAt) || report.CheckedAt.After(policy.Until) || report.CheckedAt.Sub(report.StartedAt) > time.Minute {
		return prefix + "evidence_window_unverified"
	}
	receipt := ""
	if op.ProviderRequestID != "" {
		receipt = releaseSHA256([]byte(op.ProviderRequestID))
	}
	if (approved.Receipt == "absent") != (receipt == "") || report.ReceiptSHA256 != receipt {
		return prefix + "receipt_unverified"
	}
	if !report.Passed || report.Failure != "" || report.ObservedName != intent.Name {
		return prefix + "readback_unverified"
	}
	return ""
}
