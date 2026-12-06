package commands

import (
	"bytes"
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

func TestAcceptanceOperationReleaseVerifiesCacheRecovery(t *testing.T) {
	t.Parallel()
	const completionMS, sampleMS = 58000, 58001
	for _, tc := range []struct {
		name, issue  string
		classic      bool
		absent       bool
		editPolicy   func(*operationReleaseCase)
		editEvidence func(*operations.CacheRecoveryEvidenceReport)
		editOnline   func(*operations.CacheRecoveryView)
		editData     func(*models.RecoveryDataEvidence)
		omitData     bool
		badSignature bool
		sharedSigner bool
	}{
		{name: "原生回执和目标读回"},
		{name: "丢失回执后的目标读回", absent: true},
		{name: "经典分片摘要与已登记备份一致", classic: true, absent: true},
		{name: "缺少结案时限", issue: "policy", editPolicy: func(c *operationReleaseCase) {
			c.CacheRecovery.Data.MaxDispatchToCompletionMS = 0
		}},
		{name: "数据取样时限为负数", issue: "policy", editPolicy: func(c *operationReleaseCase) {
			c.CacheRecovery.Data.MaxDispatchToTargetSampleMS = -1
		}},
		{name: "账本结案耗时超限", issue: "cache_recovery_data_completion_budget_exceeded", editPolicy: func(c *operationReleaseCase) {
			c.CacheRecovery.Data.MaxDispatchToCompletionMS = completionMS - 1
		}},
		{name: "数据取样耗时向上取整后超限", issue: "cache_recovery_data_target_sample_budget_exceeded", editPolicy: func(c *operationReleaseCase) {
			c.CacheRecovery.Data.MaxDispatchToTargetSampleMS = sampleMS - 1
		}},
		{name: "结案耗时使用在线账本的精度", editEvidence: func(e *operations.CacheRecoveryEvidenceReport) {
			e.Lifecycle.Complete.RecordedAt = e.Lifecycle.Complete.RecordedAt.Add(time.Nanosecond)
		}},
		{name: "缺少批准策略", issue: "policy", editPolicy: func(c *operationReleaseCase) { c.CacheRecovery = nil }},
		{name: "厂商版本错配", issue: "policy", editPolicy: func(c *operationReleaseCase) { c.ProviderAPIVersion = "v2" }},
		{name: "回执状态错配", issue: "cache_recovery_receipt_unverified", editPolicy: func(c *operationReleaseCase) { c.CacheRecovery.Receipt = "absent" }},
		{name: "批准凭据代次错配", issue: "cache_recovery_evidence_target_mismatch", editPolicy: func(c *operationReleaseCase) { c.CacheRecovery.CredentialRevision++ }},
		{name: "账本中的备份集被替换", issue: "cache_recovery_intent_mismatch", editOnline: func(v *operations.CacheRecoveryView) { v.BackupID = "other-backup" }},
		{name: "账本中的分片集被替换", classic: true, issue: "cache_recovery_intent_mismatch", editOnline: func(v *operations.CacheRecoveryView) { v.ClassicBackupSHA256 = strings.Repeat("b", 64) }},
		{name: "账本中的目标被替换", issue: "cache_recovery_intent_mismatch", editOnline: func(v *operations.CacheRecoveryView) { v.TargetID = "crs-other" }},
		{name: "采证使用不同构建", issue: "cache_recovery_version_unverified", editEvidence: func(e *operations.CacheRecoveryEvidenceReport) { e.BuildRevision = strings.Repeat("b", 40) }},
		{name: "另一个操作的报告", issue: "cache_recovery_evidence_target_mismatch", editEvidence: func(e *operations.CacheRecoveryEvidenceReport) { e.Operation = "another-operation" }},
		{name: "结案前采证", issue: "cache_recovery_evidence_window_unverified", editEvidence: func(e *operations.CacheRecoveryEvidenceReport) { e.StartedAt = e.Lifecycle.Dispatch.RecordedAt }},
		{name: "读回摘要错配", issue: "cache_recovery_readback_unverified", editEvidence: func(e *operations.CacheRecoveryEvidenceReport) { e.ReadbackFingerprint = strings.Repeat("b", 64) }},
		{name: "缺少数据见证", issue: "policy", omitData: true},
		{name: "数据见证与发布使用同一签名者", issue: "policy", sharedSigner: true},
		{name: "数据见证签名错误", issue: "cache_recovery_data_signature_unverified", badSignature: true},
		{name: "见证绑定到另一个控制面报告", issue: "cache_recovery_data_target_mismatch", editData: func(e *models.RecoveryDataEvidence) { e.ControlPlaneSHA256 = strings.Repeat("b", 64) }},
		{name: "见证使用另一组批准标记", issue: "cache_recovery_data_target_mismatch", editData: func(e *models.RecoveryDataEvidence) { e.Plan.PostCutSHA256 = strings.Repeat("b", 64) }},
		{name: "目标采样早于恢复结案", issue: "cache_recovery_data_timeline_unverified", editData: func(e *models.RecoveryDataEvidence) { e.TargetCapturedAt = e.Plan.RecoveryPoint }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newReleaseGateFixture(t)
			f.policy.Cases, f.records = f.policy.Cases[:1], f.records[:1]
			f.policy.RequireAPIRevision, f.policy.RequireWorkerRevision = true, true
			f.headers = func(_ *http.Request, header http.Header) { header.Set(models.BuildRevisionHeader, f.policy.Revision) }
			c, entry := &f.policy.Cases[0], &f.records[0]
			view := operations.CacheRecoveryView{TargetID: "crs-releasetarget", CacheRecovery: provider.CacheRecovery{
				SourceID: "crs-releasesource", Name: "recovered-cache", BackupID: "original-backup",
				CacheRecoveryPlacement: provider.CacheRecoveryPlacement{VPC: "vpc-isolated", Subnet: "subnet-isolated",
					SecurityGroup: "sg-isolated", Zone: "ap-guangzhou-3"},
			}}
			if tc.classic {
				c.Provider, c.Region = provider.AlibabaECS, "cn-shanghai"
				view.TargetID, view.SourceID = "r-releasetarget", "r-releasesource"
				view.Subnet, view.SecurityGroup, view.Zone = "vsw-isolated", "", "cn-shanghai-b"
				view.BackupID, view.BackupOperationID, view.ClassicBackupSHA256 = "", strings.Repeat("A", 26), strings.Repeat("a", 64)
			}
			hash, err := operations.CacheRecoverySpecSHA256(view.CacheRecovery)
			if err != nil {
				t.Fatal(err)
			}
			intent := operations.CacheRecoveryEvidenceIntent{
				Product: provider.CacheRecoveryProduct(c.Provider), TargetID: view.TargetID, ClassicBackupSHA256: view.ClassicBackupSHA256,
				SpecSHA256: hash, OwnershipRevision: 2, CredentialRevision: 2, TargetOwnershipRevision: 3,
			}
			c.Action, c.ProviderAPIVersion = cacheRecoveryReleaseAction, intent.APIVersion(c.Provider, view.SourceID)
			c.Target = &releaseOperationTarget{AssetID: view.SourceID, ResourceKind: provider.CacheInstance}
			c.CacheRecovery = &releaseCacheRecoveryCase{CacheRecoveryEvidenceIntent: intent, Receipt: "native"}
			entry.AssetID, entry.ProviderAPIVersion = view.SourceID, c.ProviderAPIVersion
			if tc.absent {
				c.CacheRecovery.Receipt, entry.ProviderRequestID = "absent", ""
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
			report := operations.CacheRecoveryEvidenceReport{Version: operations.CacheRecoveryEvidenceVersion, Tenant: f.policy.Tenant,
				Project: f.policy.Project, Operation: entry.Operation, Provider: c.Provider, ProviderAPIVersion: c.ProviderAPIVersion,
				Account: c.Account, Region: c.Region, AssetID: entry.AssetID, Intent: intent, ReadbackFingerprint: intent.ReadbackFingerprint(entry.ProviderRequestID),
				Lifecycle:     operations.OperationEvidenceLifecycle{Approval: events[1], Dispatch: events[2], Complete: events[4]},
				BuildRevision: f.policy.Revision, StartedAt: completed.Add(time.Second), CheckedAt: completed.Add(2 * time.Second), Passed: true}
			witnessKey, signer, err := ed25519.GenerateKey(nil)
			if err != nil {
				t.Fatal(err)
			}
			point := created.Add(-time.Minute)
			plan := models.RecoveryDataPlan{
				Baseline:      models.RecoveryDataBaseline{RunID: strings.Repeat("a", 32), SHA256: strings.Repeat("d", 64), Rows: 2, CapturedAt: point.Add(-time.Second)},
				RecoveryPoint: point, PostCutSHA256: strings.Repeat("a", 64),
			}
			c.CacheRecovery.Data = releaseRecoveryDataCase{Plan: plan, WitnessPublicKey: hex.EncodeToString(witnessKey),
				MaxDispatchToCompletionMS: completionMS, MaxDispatchToTargetSampleMS: sampleMS}
			if tc.sharedSigner {
				c.CacheRecovery.Data.WitnessPublicKey = f.policy.ReviewerPublicKey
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
				data := models.RecoveryDataEvidence{
					Version: models.RecoveryDataVersion, OperationID: entry.Operation, TargetID: intent.TargetID,
					Plan: plan, ControlPlaneSHA256: entry.RawResult.SHA256, PostCutCommittedAt: point.Add(time.Second),
					SourceCapturedAt: created, TargetCapturedAt: completed.Add(500 * time.Microsecond), CheckedAt: completed.Add(3 * time.Second),
				}
				if tc.editData != nil {
					tc.editData(&data)
				}
				body := marshalReleasePreflightFixture(t, data)
				signature := ed25519.Sign(signer, body)
				if tc.badSignature {
					signature[0] ^= 1
				}
				writeReleaseFixture(t, f.root, "cache-data.json", body)
				writeReleaseFixture(t, f.root, "cache-data.sig", signature)
				entry.CacheRecoveryData = &releaseRecoveryDataArchive{
					Evidence:  releaseArtifact{Path: "cache-data.json", SHA256: releaseSHA256(body)},
					Signature: releaseArtifact{Path: "cache-data.sig", SHA256: releaseSHA256(signature)},
				}
			}
			server := serveReleaseFixture(t, f, func(_ *http.Request, data any) (int, any) {
				switch response := data.(type) {
				case operations.Operation:
					response.ResourceKind = provider.CacheInstance
					response.OutcomeReason, response.CacheRecoveryIntent = operations.CacheRecoveryObserved, &view
					return http.StatusOK, response
				case operations.EventPage:
					return http.StatusOK, operations.EventPage{Events: events, NextAfter: events[4].Sequence}
				default:
					return http.StatusOK, data
				}
			})
			if strings.HasSuffix(tc.issue, "_budget_exceeded") {
				_, policyPath, digest := prepareReleaseFixturePolicy(t, instanceLifecycleFixture{releaseGateFixture: f}, server)
				var prepared bytes.Buffer
				selection := signedOperationEvidence{Version: 1, PolicySHA256: digest, Cases: f.records}
				err := runReleaseSelection(t, server, f.root, policyPath, selection, &prepared)
				if err == nil || !strings.Contains(err.Error(), tc.issue) || prepared.Len() != 0 {
					t.Fatalf("超限证据仍可待签，输出=%q，错误=%v", &prepared, err)
				}
			}
			verified, err := f.run(t, server, nil, nil)
			if tc.issue == "policy" {
				if err == nil || verified.Version != 0 {
					t.Fatalf("接受了无效的缓存恢复发布策略 %+v %v", verified, err)
				}
				return
			}
			if (err == nil) != (tc.issue == "") || verified.Passed != (tc.issue == "") || len(verified.Cases) != 1 ||
				(tc.issue != "" && !slices.Contains(verified.Cases[0].Issues, tc.issue)) {
				t.Fatalf("缓存恢复签验期望 %q，报告=%+v，错误=%v", tc.issue, verified, err)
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
