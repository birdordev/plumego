package commands

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceCapacityWorkerLossPolicy(t *testing.T) {
	raw := []byte(`{
		"from":"2026-12-04T10:00:00Z","until":"2026-12-04T10:00:15Z",
		"asset_workload_sha256":"1111111111111111111111111111111111111111111111111111111111111111",
		"admission_workload_sha256":"2222222222222222222222222222222222222222222222222222222222222222",
		"require_workload_api_revision":true,
		"admission_archive":{"source":"remote-archive"},
		"worker_loss":[{"name":"loss-ap-guangzhou","lost_case":"original","survivor_case":"survivor","require_ledger_lease_expiry":true,
			"maximum_survivor_dispatch_ms":1000,"maximum_takeover_lag_ms":5000,"maximum_reconciliation_ms":5000}]
	}`)
	var plan releaseCapacityPolicy
	if !models.DecodeUniqueJSONObject(raw, &plan, true) || !plan.valid(plan.From, plan.Until.Add(3*time.Minute)) || !plan.WorkerLoss[0].RequireLedgerLeaseExpiry {
		t.Fatal("Worker 减员策略应能引用两项获批操作和独立受理归档")
	}
	files := releaseCapacityArchive{AssetWorkload: releaseArtifact{Path: "assets.json"}, AssetReport: releaseArtifact{Path: "assets-report.json"},
		AdmissionWorkload: releaseArtifact{Path: "admission.json"}, AdmissionReport: releaseArtifact{Path: "admission-report.json"},
		AdmissionArchive: &releaseArtifact{Path: "archive.json"}, WorkerLoss: &releaseArtifact{Path: "worker-loss.json"}}
	if !files.matches(&plan, true) || files.matches(&plan, false) {
		t.Fatal("待签选择可以省略 Worker 减员证据摘要，正式证据必须包含摘要")
	}
	files.WorkerLoss = nil
	if files.matches(&plan, true) {
		t.Fatal("策略要求的 Worker 减员归档不得省略")
	}
	plan.AdmissionArchive = nil
	if plan.valid(plan.From, plan.Until.Add(3*time.Minute)) {
		t.Fatal("Worker 减员验收须包含独立受理归档")
	}
}

func TestAcceptanceCapacityWorkerLossBindsReceiptsAndLiveEvents(t *testing.T) {
	for _, test := range []struct {
		name, issue string
		edit        func(*workerLossReleaseTestFixture, *releaseCapacityWorkerLossRun)
	}{
		{name: "same batch window, recovery after lease expiry"},
		{name: "different admission report", issue: "capacity_worker_loss_archive_unverified",
			edit: func(f *workerLossReleaseTestFixture, _ *releaseCapacityWorkerLossRun) {
				f.evidence.AdmissionReportSHA256 = strings.Repeat("0", 64)
			}},
		{name: "Worker version unchecked", issue: "capacity_worker_loss_worker_revision_required",
			edit: func(f *workerLossReleaseTestFixture, _ *releaseCapacityWorkerLossRun) {
				f.policy.RequireWorkerRevision = false
			}},
		{name: "surviving operation missing from client receipts", issue: "capacity_worker_loss_admission_unverified",
			edit: func(f *workerLossReleaseTestFixture, _ *releaseCapacityWorkerLossRun) {
				f.admission.Samples = f.admission.Samples[:1]
			}},
		{name: "original HTTP response completed after kill", issue: "capacity_worker_loss_admission_unverified",
			edit: func(f *workerLossReleaseTestFixture, _ *releaseCapacityWorkerLossRun) {
				f.admission.Samples[0].RTTMS = 2200
			}},
		{name: "survivor case approved in another region", issue: "capacity_worker_loss_operation_unverified",
			edit: func(f *workerLossReleaseTestFixture, _ *releaseCapacityWorkerLossRun) {
				f.policy.Cases[1].Region = "ap-other"
			}},
		{name: "different persisted observation", issue: "capacity_worker_loss_event_mismatch",
			edit: func(_ *workerLossReleaseTestFixture, r *releaseCapacityWorkerLossRun) {
				r.LostObservation.Sequence = "100"
			}},
		{name: "observation before original lease expired", issue: "capacity_worker_loss_timeline_invalid",
			edit: func(_ *workerLossReleaseTestFixture, r *releaseCapacityWorkerLossRun) {
				r.OriginalLeaseUntil = r.TakeoverAt
			}},
		{name: "survivor finished before outage", issue: "capacity_worker_loss_timeline_invalid",
			edit: func(_ *workerLossReleaseTestFixture, r *releaseCapacityWorkerLossRun) {
				r.WorkerAbsentAt = r.SurvivorEffectAt
			}},
		{name: "stale acknowledgment accepted", issue: "capacity_worker_loss_effects_unverified",
			edit: func(_ *workerLossReleaseTestFixture, r *releaseCapacityWorkerLossRun) { r.OldLeaseAckRejected = false }},
		{name: "recovery repeated provider write", issue: "capacity_worker_loss_effects_unverified",
			edit: func(_ *workerLossReleaseTestFixture, r *releaseCapacityWorkerLossRun) {
				r.RecoveryProviderWrites = new(1)
			}},
		{name: "missing zero failures evidence", issue: "capacity_worker_loss_effects_unverified",
			edit: func(_ *workerLossReleaseTestFixture, r *releaseCapacityWorkerLossRun) { r.Failures.AcceptedLost = nil }},
		{name: "survivor dispatch limit exceeded", issue: "capacity_worker_loss_survivor_threshold_exceeded",
			edit: func(f *workerLossReleaseTestFixture, _ *releaseCapacityWorkerLossRun) {
				f.policy.Capacity.WorkerLoss[0].MaximumSurvivorDispatchMS = 2299
			}},
		{name: "fractional millisecond exceeds takeover limit", issue: "capacity_worker_loss_takeover_threshold_exceeded",
			edit: func(f *workerLossReleaseTestFixture, r *releaseCapacityWorkerLossRun) {
				f.policy.Capacity.WorkerLoss[0].MaximumTakeoverLagMS = 1250
				r.TakeoverAt = r.TakeoverAt.Add(time.Microsecond)
			}},
		{name: "reconciliation limit exceeded", issue: "capacity_worker_loss_reconciliation_threshold_exceeded",
			edit: func(f *workerLossReleaseTestFixture, _ *releaseCapacityWorkerLossRun) {
				f.policy.Capacity.WorkerLoss[0].MaximumReconciliationMS = 1749
			}},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newWorkerLossReleaseTestFixture()
			if test.edit != nil {
				test.edit(&f, &f.run)
			}
			f.evidence.Cases = map[string]releaseCapacityWorkerLossRun{"loss-ap-guangzhou": f.run}
			data, err := json.Marshal(f.evidence)
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			writeReleaseFixture(t, dir, "worker-loss.json", data)
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := root.Close(); err != nil {
					t.Error(err)
				}
			})
			f.files.WorkerLoss = &releaseArtifact{Path: "worker-loss.json", SHA256: releaseSHA256(data)}
			result, issue := verifyCapacityWorkerLoss(releaseArchive{root: root}, f.policy, f.files, f.admission, f.verified)
			if issue != test.issue {
				t.Fatalf("Worker 减员核验结果不符: %s %+v", issue, result)
			}
			if issue == "" && (len(result) != 1 || !result[0].Passed || *result[0].SurvivorDispatchMS != 2300 ||
				*result[0].TakeoverLagMS != 1250 || *result[0].ReconciliationMS != 1750) {
				t.Fatalf("时间门槛应按各阶段分别计算: %+v", result)
			}
		})
	}
}

func TestAcceptanceCapacityWorkerLossChecksRecordedLease(t *testing.T) {
	const mismatch = "capacity_worker_loss_lease_evidence_unverified"
	for _, test := range []struct {
		name, issue string
		strict      bool
		ledger      bool
		shift       time.Duration
	}{
		{name: "same expiry", strict: true, ledger: true},
		{name: "shifted expiry still inside timing thresholds", strict: true, ledger: true, shift: -time.Millisecond, issue: mismatch},
		{name: "missing expiry in online ledger", strict: true, issue: mismatch},
		{name: "historical policy remains verifiable"},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newWorkerLossReleaseTestFixture()
			plan := f.policy.Capacity.WorkerLoss[0]
			plan.RequireLedgerLeaseExpiry = test.strict
			lost, survivor := f.verified["original"], f.verified["survivor"]
			if test.ledger {
				lost.receiptLossEvent.PowerEvidence = &operations.OperationEventPowerEvidence{
					OutcomeReason: "submission_outcome_unknown", ProviderReceiptPresent: new(false),
					ExpiredDispatchLeaseUntil: new(f.run.OriginalLeaseUntil),
				}
			}
			f.run.OriginalLeaseUntil = f.run.OriginalLeaseUntil.Add(test.shift)
			result := releaseCapacityWorkerLossResult{LostOperation: lost.operation.ID, SurvivorOperation: survivor.operation.ID}
			receipts := map[string]time.Time{lost.operation.ID: f.admission.Samples[0].observedAt(), survivor.operation.ID: f.admission.Samples[1].observedAt()}
			result.verify(f.policy.Capacity, f.policy.Until, plan, f.run, lost, survivor, receipts)
			if result.Issue != test.issue || result.Passed != (test.issue == "") ||
				result.LedgerLeaseExpiryVerified != (test.strict && test.issue == "") {
				t.Fatalf("在线租约与归档对账结果不符: %+v", result)
			}
		})
	}
}

type workerLossReleaseTestFixture struct {
	policy    operationReleasePolicy
	files     releaseCapacityArchive
	admission operationAdmissionReport
	verified  map[string]releaseVerifiedOperation
	evidence  releaseCapacityWorkerLossEvidence
	run       releaseCapacityWorkerLossRun
}

func newWorkerLossReleaseTestFixture() workerLossReleaseTestFixture {
	from := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	at := func(ms int) time.Time { return from.Add(time.Duration(ms) * time.Millisecond) }
	revision := strings.Repeat("a", 40)
	caseFor := func(name string, lost bool) operationReleaseCase {
		return operationReleaseCase{Name: name, Provider: provider.TencentCVM, Account: "example-account", Region: "ap-guangzhou",
			Action: "start", ExpectedStatus: "succeeded", ExpectedResourceKind: provider.Instance, RequireReceiptLossReadback: lost}
	}
	event := func(id, status string, sequence int64, timestamp time.Time) operations.OperationEvent {
		e := operations.OperationEvent{Sequence: sequence, Status: status, RecordedAt: timestamp}
		if status == "applying" {
			e.DispatchWorkerRevision = revision
		}
		e.CursorFingerprint = e.CursorFingerprintFor(id)
		return e
	}
	anchor := func(e operations.OperationEvent) releaseRecoveryEventAnchor {
		return releaseRecoveryEventAnchor{Sequence: strconv.FormatInt(e.Sequence, 10), Fingerprint: e.CursorFingerprint}
	}
	operation := func(id, asset string, created time.Time) operations.Operation {
		return operations.Operation{ID: id, AssetID: asset, ResourceKind: provider.Instance, Account: "example-account", Region: "ap-guangzhou",
			Action: "start", Status: "succeeded", CreatedAt: created}
	}
	lost := releaseVerifiedOperation{operation: operation("lost-operation", "ins-original", at(200)),
		dispatchEvent: event("lost-operation", "applying", 2, at(1000)), receiptLossEvent: event("lost-operation", "observing", 3, at(91000)),
		terminalEvent: event("lost-operation", "succeeded", 4, at(92000))}
	survivor := releaseVerifiedOperation{operation: operation("survivor-operation", "ins-survivor", at(4000)),
		dispatchEvent: event("survivor-operation", "applying", 6, at(4200)), terminalEvent: event("survivor-operation", "succeeded", 7, at(5000))}
	digest := releaseSHA256([]byte("client admission report"))
	return workerLossReleaseTestFixture{
		policy: operationReleasePolicy{RequireWorkerRevision: true, Environment: "test", Revision: revision, Tenant: "tenant", Project: "project",
			Until: at(120000), Cases: []operationReleaseCase{caseFor("original", true), caseFor("survivor", false)},
			Capacity: &releaseCapacityPolicy{From: from, Until: at(15000), WorkerLoss: []releaseCapacityWorkerLossPlan{{
				Name: "loss-ap-guangzhou", LostCase: "original", SurvivorCase: "survivor", MaximumSurvivorDispatchMS: 2300,
				MaximumTakeoverLagMS: 1500, MaximumReconciliationMS: 1750,
			}}}},
		files: releaseCapacityArchive{AdmissionReport: releaseArtifact{SHA256: digest}},
		admission: operationAdmissionReport{Samples: []operationAdmissionSample{
			{SentAt: new(at(100)), RTTMS: 250, OperationIDs: []string{lost.operation.ID}},
			{SentAt: new(at(3900)), RTTMS: 250, OperationIDs: []string{survivor.operation.ID}},
		}},
		verified: map[string]releaseVerifiedOperation{"original": lost, "survivor": survivor},
		evidence: releaseCapacityWorkerLossEvidence{Version: 1, Environment: "test", Tenant: "tenant", Project: "project", Revision: revision,
			From: from, Until: at(15000), AdmissionReportSHA256: digest},
		run: releaseCapacityWorkerLossRun{LostOperation: lost.operation.ID, SurvivorOperation: survivor.operation.ID,
			OriginalEffectAt: at(1200), KillRequestedAt: at(2000), WorkerAbsentAt: at(2200), SurvivorEffectAt: at(4500),
			OriginalLeaseUntil: at(90000), TakeoverAt: at(91250), SettledAt: at(93000), OldLeaseAckRejected: true,
			OriginalProviderWrites: 1, SurvivorProviderWrites: 1, RecoveryProviderWrites: new(0),
			Failures: releaseFailureCounters{CrossTenantLeaks: new(uint64(0)), UnintendedDeletions: new(uint64(0)), AcceptedLost: new(uint64(0)),
				DuplicateEffects: new(uint64(0)), StaleWriterSuccess: new(uint64(0))},
			LostDispatch: anchor(lost.dispatchEvent), LostObservation: anchor(lost.receiptLossEvent), LostTerminal: anchor(lost.terminalEvent),
			SurvivorDispatch: anchor(survivor.dispatchEvent), SurvivorTerminal: anchor(survivor.terminalEvent)},
	}
}
