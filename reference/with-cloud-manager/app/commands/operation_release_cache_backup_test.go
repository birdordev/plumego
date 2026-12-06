package commands

import (
	"net/http"
	"slices"
	"testing"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceOperationReleaseVerifiesCacheBackup(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, issue  string
		editPolicy   func(*operationReleaseCase)
		editEvidence func(*operations.ManagedBackupEvidenceReport)
		editOnline   func(*operations.CacheBackupView)
	}{
		{name: "绑定分片文件和任务回执"},
		{name: "文件顺序不影响集合证据", editOnline: func(v *operations.CacheBackupView) { slices.Reverse(v.BackupFileIDs) }},
		{name: "缺少批准意图", issue: "policy", editPolicy: func(c *operationReleaseCase) { c.CacheBackup = nil }},
		{name: "阿里云无回执策略", issue: "policy", editPolicy: func(c *operationReleaseCase) { c.CacheBackup.Receipt = "absent" }},
		{name: "批准凭据代次错配", issue: "cache_backup_intent_mismatch", editPolicy: func(c *operationReleaseCase) { c.CacheBackup.CredentialRevision++ }},
		{name: "备份任务回执不完整", issue: "cache_backup_receipt_unverified", editOnline: func(v *operations.CacheBackupView) { v.ProviderJobIDs = nil }},
		{name: "账本中的分片文件被替换", issue: "cache_backup_readback_unverified", editOnline: func(v *operations.CacheBackupView) { v.BackupFileIDs[1] = "456" }},
		{name: "同一分片文件被重复计算", issue: "cache_backup_receipt_unverified", editOnline: func(v *operations.CacheBackupView) { v.BackupFileIDs[1] = v.BackupFileIDs[0] }},
		{name: "备份证据在结案前已到期", issue: "cache_backup_expiry_unverified", editEvidence: func(e *operations.ManagedBackupEvidenceReport) { e.ReadbackExpiresAt = e.CheckedAt }},
		{name: "归档伪造有效期", issue: "cache_backup_expiry_unverified", editEvidence: func(e *operations.ManagedBackupEvidenceReport) { e.ReadbackExpiresAt = e.CheckedAt.Add(time.Hour) }},
		{name: "混用数据库报告", issue: "cache_backup_evidence_target_mismatch", editEvidence: func(e *operations.ManagedBackupEvidenceReport) {
			e.DatabaseBackup = &operations.DatabaseBackupEvidenceIntent{}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newReleaseGateFixture(t)
			f.policy.Cases, f.records = f.policy.Cases[:1], f.records[:1]
			f.policy.RequireAPIRevision, f.policy.RequireWorkerRevision = true, true
			f.headers = func(_ *http.Request, header http.Header) { header.Set(models.BuildRevisionHeader, f.policy.Revision) }
			c, entry := &f.policy.Cases[0], &f.records[0]
			const asset = "r-release"
			intent := operations.CacheBackupView{
				CacheBackupEvidenceIntent: operations.CacheBackupEvidenceIntent{Product: provider.AlibabaTair, OwnershipRevision: 3, CredentialRevision: 2},
				ProviderVariant:           "Machine/cluster", ProviderJobIDs: []string{"123", "124"}, BackupFileIDs: []string{"223", "224"},
			}
			c.Provider = provider.AlibabaECS
			c.Action, c.ProviderAPIVersion = cacheBackupReleaseAction, intent.APIVersion(c.Provider, asset)
			c.Target = &releaseOperationTarget{AssetID: asset, ResourceKind: provider.CacheInstance}
			c.CacheBackup = &releaseCacheBackupCase{CacheBackupEvidenceIntent: intent.CacheBackupEvidenceIntent, Receipt: "native"}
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
				Account: c.Account, Region: c.Region, AssetID: asset, CacheBackup: &intent.CacheBackupEvidenceIntent, ReadbackExpiresAt: completed.Add(time.Minute),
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
					response.ResourceKind = provider.CacheInstance
					response.OutcomeReason, response.CacheBackupIntent = operations.CacheBackupObserved, &intent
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
