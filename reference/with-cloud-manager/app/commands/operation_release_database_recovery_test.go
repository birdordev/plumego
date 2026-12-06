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

func TestAcceptanceOperationReleaseVerifiesDatabaseRecovery(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, issue   string
		absentReceipt bool
		fromBackup    bool
		editPolicy    func(*operationReleaseCase)
		editEvidence  func(*operations.DatabaseRecoveryEvidenceReport)
		editOnline    func(*operations.DatabaseRecoveryView)
	}{
		{name: "原生回执和目标读回"},
		{name: "时间点恢复丢失回执", absentReceipt: true},
		{name: "备份恢复必须有原生回执", absentReceipt: true, fromBackup: true, issue: "database_recovery_receipt_unverified"},
		{name: "缺少批准策略", issue: "policy", editPolicy: func(c *operationReleaseCase) { c.DatabaseRecovery = nil }},
		{name: "跨地域条件不匹配", issue: "policy", editPolicy: func(c *operationReleaseCase) { c.DatabaseRecovery.TargetRegion = "ap-shanghai" }},
		{name: "批准凭据代次错配", issue: "database_recovery_evidence_target_mismatch", editPolicy: func(c *operationReleaseCase) { c.DatabaseRecovery.CredentialRevision++ }},
		{name: "账本恢复点被替换", issue: "database_recovery_intent_mismatch", editOnline: func(v *operations.DatabaseRecoveryView) { v.RestoreTime = v.RestoreTime.Add(time.Second) }},
		{name: "账本目标被替换", issue: "database_recovery_intent_mismatch", editOnline: func(v *operations.DatabaseRecoveryView) { v.TargetID = "cdb-other" }},
		{name: "采证使用不同构建", issue: "database_recovery_version_unverified", editEvidence: func(e *operations.DatabaseRecoveryEvidenceReport) { e.BuildRevision = strings.Repeat("b", 40) }},
		{name: "另一个操作的报告", issue: "database_recovery_evidence_target_mismatch", editEvidence: func(e *operations.DatabaseRecoveryEvidenceReport) { e.Operation = "another-operation" }},
		{name: "结案前采证", issue: "database_recovery_evidence_window_unverified", editEvidence: func(e *operations.DatabaseRecoveryEvidenceReport) { e.StartedAt = e.Lifecycle.Dispatch.RecordedAt }},
		{name: "读回摘要错配", issue: "database_recovery_readback_unverified", editEvidence: func(e *operations.DatabaseRecoveryEvidenceReport) { e.ReadbackFingerprint = strings.Repeat("b", 64) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newReleaseGateFixture(t)
			f.policy.Cases, f.records = f.policy.Cases[:1], f.records[:1]
			f.policy.RequireAPIRevision, f.policy.RequireWorkerRevision = true, true
			f.headers = func(_ *http.Request, header http.Header) { header.Set(models.BuildRevisionHeader, f.policy.Revision) }
			c, entry := &f.policy.Cases[0], &f.records[0]
			const asset = "cdb-releasesource"
			view := operations.DatabaseRecoveryView{TargetID: "cdb-releasetarget", DatabaseRecovery: provider.DatabaseRecovery{
				SourceID: asset, Name: "recovered-db", RestoreTime: f.policy.From.Add(-time.Hour).UTC().Truncate(time.Second),
				DatabaseRecoveryPlacement: provider.DatabaseRecoveryPlacement{VPC: "vpc-isolatedrds", Subnet: "subnet-isolatedrds",
					SecurityGroup: "sg-isolatedrds", Zone: "ap-guangzhou-3", Flavor: "UNIVERSAL", StorageType: "local_ssd",
					StorageGiB: 40, CPU: 4, MemoryMiB: 8192},
			}}
			if tc.fromBackup {
				view.RestoreTime, view.BackupID = time.Time{}, "123"
			}
			hash, err := operations.DatabaseRecoverySpecSHA256(view.DatabaseRecovery)
			if err != nil {
				t.Fatal(err)
			}
			intent := operations.DatabaseRecoveryEvidenceIntent{Engine: "mysql", TargetID: view.TargetID, TargetRegion: c.Region,
				SpecSHA256: hash, OwnershipRevision: 2, CredentialRevision: 2, TargetOwnershipRevision: 3}
			c.Action, c.ProviderAPIVersion = databaseRecoveryReleaseAction, intent.APIVersion(c.Provider, asset)
			c.Target = &releaseOperationTarget{AssetID: asset, ResourceKind: provider.DatabaseInstance}
			c.DatabaseRecovery = &releaseDatabaseRecoveryCase{DatabaseRecoveryEvidenceIntent: intent, Receipt: "native"}
			entry.AssetID, entry.ProviderAPIVersion = asset, c.ProviderAPIVersion
			if tc.absentReceipt {
				c.DatabaseRecovery.Receipt, entry.ProviderRequestID = "absent", ""
			}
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
			report := operations.DatabaseRecoveryEvidenceReport{Version: operations.DatabaseRecoveryEvidenceVersion, Tenant: f.policy.Tenant,
				Project: f.policy.Project, Operation: entry.Operation, Provider: c.Provider, ProviderAPIVersion: c.ProviderAPIVersion,
				Account: c.Account, Region: c.Region, AssetID: asset, Intent: intent, ReadbackFingerprint: intent.ReadbackFingerprint(entry.ProviderRequestID),
				Lifecycle:     operations.OperationEvidenceLifecycle{Approval: events[1], Dispatch: events[2], Complete: events[4]},
				BuildRevision: f.policy.Revision, StartedAt: completed.Add(time.Second), CheckedAt: completed.Add(2 * time.Second), Passed: true}
			if tc.editPolicy != nil {
				tc.editPolicy(c)
			}
			if tc.editEvidence != nil {
				tc.editEvidence(&report)
			}
			if tc.editOnline != nil {
				tc.editOnline(&view)
			}
			raw := marshalReleasePreflightFixture(t, report)
			entry.RawResult.SHA256 = releaseSHA256(raw)
			writeReleaseFixture(t, f.root, entry.RawResult.Path, raw)
			server := serveReleaseFixture(t, f, func(_ *http.Request, data any) (int, any) {
				switch response := data.(type) {
				case operations.Operation:
					response.ResourceKind = provider.DatabaseInstance
					response.OutcomeReason, response.DatabaseRecoveryIntent = operations.DatabaseRecoveryObserved, &view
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
					t.Fatalf("接受了无效的恢复发布策略 %+v %v", verified, err)
				}
				return
			}
			if (err == nil) != (tc.issue == "") || verified.Passed != (tc.issue == "") || len(verified.Cases) != 1 ||
				(tc.issue != "" && !slices.Contains(verified.Cases[0].Issues, tc.issue)) {
				t.Fatalf("恢复签验期望 %q，报告=%+v，错误=%v", tc.issue, verified, err)
			}
		})
	}
}
