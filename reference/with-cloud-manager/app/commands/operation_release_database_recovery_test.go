package commands

import (
	"crypto/ed25519"
	"encoding/hex"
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
	const completionMS, sampleMS = 58000, 58001
	for _, tc := range []struct {
		name, issue   string
		absentReceipt bool
		fromBackup    bool
		editPolicy    func(*operationReleaseCase)
		editEvidence  func(*operations.DatabaseRecoveryEvidenceReport)
		editOnline    func(*operations.DatabaseRecoveryView)
		editData      func(*models.RecoveryDataEvidence)
		omitData      bool
		badSignature  bool
		sharedSigner  bool
		wrongCut      bool
	}{
		{name: "原生回执和目标读回"},
		{name: "时间点恢复丢失回执", absentReceipt: true},
		{name: "备份恢复必须有原生回执", absentReceipt: true, fromBackup: true, issue: "database_recovery_receipt_unverified"},
		{name: "缺少结案时限", issue: "policy", editPolicy: func(c *operationReleaseCase) {
			c.DatabaseRecovery.Data.MaxDispatchToCompletionMS = 0
		}},
		{name: "数据取样时限为负数", issue: "policy", editPolicy: func(c *operationReleaseCase) {
			c.DatabaseRecovery.Data.MaxDispatchToTargetSampleMS = -1
		}},
		{name: "账本结案耗时超限", issue: "database_recovery_data_completion_budget_exceeded", editPolicy: func(c *operationReleaseCase) {
			c.DatabaseRecovery.Data.MaxDispatchToCompletionMS = completionMS - 1
		}},
		{name: "数据取样耗时向上取整后超限", issue: "database_recovery_data_target_sample_budget_exceeded", editPolicy: func(c *operationReleaseCase) {
			c.DatabaseRecovery.Data.MaxDispatchToTargetSampleMS = sampleMS - 1
		}},
		{name: "缺少批准策略", issue: "policy", editPolicy: func(c *operationReleaseCase) { c.DatabaseRecovery = nil }},
		{name: "跨地域条件不匹配", issue: "policy", editPolicy: func(c *operationReleaseCase) { c.DatabaseRecovery.TargetRegion = "ap-shanghai" }},
		{name: "批准凭据代次错配", issue: "database_recovery_evidence_target_mismatch", editPolicy: func(c *operationReleaseCase) { c.DatabaseRecovery.CredentialRevision++ }},
		{name: "账本恢复点被替换", issue: "database_recovery_intent_mismatch", editOnline: func(v *operations.DatabaseRecoveryView) { v.RestoreTime = v.RestoreTime.Add(time.Second) }},
		{name: "账本目标被替换", issue: "database_recovery_intent_mismatch", editOnline: func(v *operations.DatabaseRecoveryView) { v.TargetID = "cdb-other" }},
		{name: "采证使用不同构建", issue: "database_recovery_version_unverified", editEvidence: func(e *operations.DatabaseRecoveryEvidenceReport) { e.BuildRevision = strings.Repeat("b", 40) }},
		{name: "另一个操作的报告", issue: "database_recovery_evidence_target_mismatch", editEvidence: func(e *operations.DatabaseRecoveryEvidenceReport) { e.Operation = "another-operation" }},
		{name: "结案前采证", issue: "database_recovery_evidence_window_unverified", editEvidence: func(e *operations.DatabaseRecoveryEvidenceReport) { e.StartedAt = e.Lifecycle.Dispatch.RecordedAt }},
		{name: "读回摘要错配", issue: "database_recovery_readback_unverified", editEvidence: func(e *operations.DatabaseRecoveryEvidenceReport) { e.ReadbackFingerprint = strings.Repeat("b", 64) }},
		{name: "缺少数据见证", issue: "policy", omitData: true},
		{name: "数据见证与发布使用同一签名者", issue: "policy", sharedSigner: true},
		{name: "数据见证签名错误", issue: "database_recovery_data_signature_unverified", badSignature: true},
		{name: "数据见证错配控制面报告", issue: "database_recovery_data_target_mismatch", editData: func(e *models.RecoveryDataEvidence) { e.ControlPlaneSHA256 = strings.Repeat("b", 64) }},
		{name: "数据见证使用另一份基线", issue: "database_recovery_data_target_mismatch", editData: func(e *models.RecoveryDataEvidence) { e.Plan.Baseline.SHA256 = strings.Repeat("b", 64) }},
		{name: "派发后才提交恢复点后标记", issue: "database_recovery_data_timeline_unverified", editData: func(e *models.RecoveryDataEvidence) { e.PostCutCommittedAt = e.TargetCapturedAt }},
		{name: "结案前读取目标", issue: "database_recovery_data_timeline_unverified", editData: func(e *models.RecoveryDataEvidence) { e.TargetCapturedAt = e.Plan.RecoveryPoint }},
		{name: "批准及见证恢复点与账本错配", issue: "database_recovery_data_timeline_unverified", wrongCut: true},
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
			cut := view.RestoreTime
			if cut.IsZero() {
				cut = f.policy.From.Add(-time.Hour)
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
			witnessKey, witnessSigner, err := ed25519.GenerateKey(nil)
			if err != nil {
				t.Fatal(err)
			}
			plan := models.RecoveryDataPlan{
				Baseline:      models.RecoveryDataBaseline{RunID: strings.Repeat("9", 32), SHA256: strings.Repeat("a", 64), Rows: 2, CapturedAt: cut.Add(-time.Second)},
				RecoveryPoint: cut, PostCutSHA256: strings.Repeat("c", 64),
			}
			if tc.wrongCut {
				plan.RecoveryPoint = cut.Add(-time.Millisecond)
			}
			c.DatabaseRecovery.Data = releaseRecoveryDataCase{Plan: plan, WitnessPublicKey: hex.EncodeToString(witnessKey),
				MaxDispatchToCompletionMS: completionMS, MaxDispatchToTargetSampleMS: sampleMS}
			if tc.sharedSigner {
				c.DatabaseRecovery.Data.WitnessPublicKey = f.policy.ReviewerPublicKey
			}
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
			if !tc.omitData {
				checkedAt := completed.Add(3 * time.Second)
				data := models.RecoveryDataEvidence{
					Version: models.RecoveryDataVersion, OperationID: entry.Operation, TargetID: intent.TargetID,
					Plan: plan, ControlPlaneSHA256: entry.RawResult.SHA256, PostCutCommittedAt: cut.Add(time.Second),
					SourceCapturedAt: created, TargetCapturedAt: completed.Add(500 * time.Microsecond), CheckedAt: checkedAt,
				}
				if tc.editData != nil {
					tc.editData(&data)
				}
				payload := marshalReleasePreflightFixture(t, data)
				signature := ed25519.Sign(witnessSigner, payload)
				if tc.badSignature {
					signature[0] ^= 1
				}
				writeReleaseFixture(t, f.root, "data.json", payload)
				writeReleaseFixture(t, f.root, "data.sig", signature)
				entry.DatabaseRecoveryData = &releaseRecoveryDataArchive{
					Evidence:  releaseArtifact{Path: "data.json", SHA256: releaseSHA256(payload)},
					Signature: releaseArtifact{Path: "data.sig", SHA256: releaseSHA256(signature)},
				}
			}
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
			timings := verified.Cases[0].RecoveryTimings
			if tc.issue == "" || strings.HasSuffix(tc.issue, "_budget_exceeded") {
				want := releaseRecoveryTimings{DispatchToCompletionMS: completionMS, DispatchToTargetSampleMS: sampleMS}
				if timings == nil || *timings != want {
					t.Fatalf("恢复耗时为 %+v，期望 %+v", timings, want)
				}
			} else if timings != nil {
				t.Fatalf("未验证的证据产生了计时 %+v", timings)
			}

		})
	}
}
