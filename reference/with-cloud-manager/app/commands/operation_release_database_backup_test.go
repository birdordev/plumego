package commands

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceOperationReleaseVerifiesDatabaseBackup(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, issue  string
		editPolicy   func(*operationReleaseCase)
		editEvidence func(*operations.ManagedBackupEvidenceReport)
		editOnline   func(*operations.DatabaseBackupView)
	}{
		{name: "绑定备份和原生回执"},
		{name: "缺少批准意图", issue: "policy", editPolicy: func(c *operationReleaseCase) { c.DatabaseBackup = nil }},
		{name: "腾讯云无回执策略", issue: "policy", editPolicy: func(c *operationReleaseCase) { c.DatabaseBackup.Receipt = "absent" }},
		{name: "厂商版本错配", issue: "policy", editPolicy: func(c *operationReleaseCase) { c.ProviderAPIVersion = "v3" }},
		{name: "批准凭据代次错配", issue: "database_backup_intent_mismatch", editPolicy: func(c *operationReleaseCase) { c.DatabaseBackup.CredentialRevision++ }},
		{name: "备份任务回执不完整", issue: "database_backup_receipt_unverified", editOnline: func(v *operations.DatabaseBackupView) { v.ProviderJobID = "" }},
		{name: "账本中的备份集被替换", issue: "database_backup_readback_unverified", editOnline: func(v *operations.DatabaseBackupView) { v.BackupID = "456" }},
		{name: "厂商读回的备份集错配", issue: "database_backup_readback_unverified", editEvidence: func(e *operations.ManagedBackupEvidenceReport) { e.BackupFingerprint = strings.Repeat("b", 64) }},
		{name: "结案前采证", issue: "database_backup_evidence_window_unverified", editEvidence: func(e *operations.ManagedBackupEvidenceReport) { e.StartedAt = e.Lifecycle.Dispatch.RecordedAt }},
		{name: "另一个操作的报告", issue: "database_backup_evidence_target_mismatch", editEvidence: func(e *operations.ManagedBackupEvidenceReport) { e.Operation = "another-operation" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newReleaseGateFixture(t)
			f.policy.Cases, f.records = f.policy.Cases[:1], f.records[:1]
			f.policy.RequireAPIRevision, f.policy.RequireWorkerRevision = true, true
			f.headers = func(_ *http.Request, header http.Header) { header.Set(models.BuildRevisionHeader, f.policy.Revision) }
			c, entry := &f.policy.Cases[0], &f.records[0]
			const asset = "cdb-release"
			intent := operations.DatabaseBackupView{
				DatabaseBackupEvidenceIntent: operations.DatabaseBackupEvidenceIntent{Engine: "mysql", OwnershipRevision: 3, CredentialRevision: 2},
				BackupID:                     "123", BackupMethod: "Snapshot", ProviderJobID: "124",
			}
			c.Action, c.ProviderAPIVersion = databaseBackupReleaseAction, intent.APIVersion(c.Provider, asset)
			c.Target = &releaseOperationTarget{AssetID: asset, ResourceKind: provider.DatabaseInstance}
			c.DatabaseBackup = &releaseDatabaseBackupCase{DatabaseBackupEvidenceIntent: intent.DatabaseBackupEvidenceIntent, Receipt: "native"}
			entry.AssetID, entry.ProviderAPIVersion = asset, c.ProviderAPIVersion
			created, completed := f.policy.From.Add(time.Minute), f.policy.From.Add(2*time.Minute)
			events := []operations.OperationEvent{
				{Sequence: 1, Status: "awaiting_approval", RecordedAt: created},
				{Sequence: 2, Status: "queued", RecordedAt: created.Add(time.Second)},
				{Sequence: 3, Status: "applying", RecordedAt: created.Add(2 * time.Second), DispatchWorkerRevision: f.policy.Revision},
				{Sequence: 4, Status: "observing", RecordedAt: created.Add(3 * time.Second)},
				{Sequence: 5, Status: "succeeded", RecordedAt: completed},
			}
			for i := range events {
				events[i].CursorFingerprint = events[i].CursorFingerprintFor(entry.Operation)
			}
			report := operations.ManagedBackupEvidenceReport{Version: operations.ManagedBackupEvidenceVersion, Tenant: f.policy.Tenant,
				Project: f.policy.Project, Operation: entry.Operation, Provider: c.Provider, ProviderAPIVersion: c.ProviderAPIVersion,
				Account: c.Account, Region: c.Region, AssetID: asset, DatabaseBackup: &intent.DatabaseBackupEvidenceIntent,
				BackupFingerprint: intent.EvidenceFingerprint(entry.ProviderRequestID),
				Lifecycle:         operations.OperationEvidenceLifecycle{Approval: events[1], Dispatch: events[2], Complete: events[4]},
				BuildRevision:     f.policy.Revision, StartedAt: completed.Add(time.Second), CheckedAt: completed.Add(2 * time.Second), Passed: true}
			if tc.editPolicy != nil {
				tc.editPolicy(c)
			}
			if tc.editEvidence != nil {
				tc.editEvidence(&report)
			}
			if tc.editOnline != nil {
				tc.editOnline(&intent)
			}
			raw := marshalReleasePreflightFixture(t, report)
			entry.RawResult.SHA256 = releaseSHA256(raw)
			writeReleaseFixture(t, f.root, entry.RawResult.Path, raw)
			server := serveReleaseFixture(t, f, func(_ *http.Request, data any) (int, any) {
				switch response := data.(type) {
				case operations.Operation:
					response.ResourceKind = provider.DatabaseInstance
					response.OutcomeReason, response.DatabaseBackupIntent = operations.DatabaseBackupObserved, &intent
					return http.StatusOK, response
				case operations.EventPage:
					return http.StatusOK, operations.EventPage{Events: events, NextAfter: events[4].Sequence}
				default:
					return http.StatusOK, data
				}
			})
			verified, err := f.run(t, server, nil, nil)
			if tc.issue == "policy" {
				if err == nil || verified.Version != 0 {
					t.Fatalf("接受了无效的备份发布策略：%+v %v", verified, err)
				}
				return
			}
			if (err == nil) != (tc.issue == "") || verified.Passed != (tc.issue == "") || len(verified.Cases) != 1 ||
				(tc.issue != "" && !slices.Contains(verified.Cases[0].Issues, tc.issue)) {
				t.Fatalf("备份签验期望 %q，报告=%+v，错误=%v", tc.issue, verified, err)
			}
		})
	}
}
