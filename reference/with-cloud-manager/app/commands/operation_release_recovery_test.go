package commands

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/delivery"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestOperationReleaseRecoveryBindsLiveThawProof(t *testing.T) {
	for _, scenario := range []struct {
		name, issue  string
		editProof    func(*operations.RecoveryProof)
		editLive     func(*operations.ProjectRolloutSnapshot)
		editTimeline func(*releaseRecoveryTimeline)
	}{
		{name: "actual committed proof"},
		{name: "legacy API without digest", issue: "recovery_live_thaw_mismatch", editLive: func(s *operations.ProjectRolloutSnapshot) {
			s.ThawProofSHA256 = ""
		}},
		{name: "another archived proof", issue: "recovery_live_thaw_mismatch", editLive: func(s *operations.ProjectRolloutSnapshot) {
			s.ThawProofSHA256 = strings.Repeat("b", 64)
		}},
		{name: "another generation", issue: "recovery_live_thaw_mismatch", editLive: func(s *operations.ProjectRolloutSnapshot) {
			s.Recovery.Generation++
		}},
		{name: "different thaw time", issue: "recovery_live_thaw_mismatch", editLive: func(s *operations.ProjectRolloutSnapshot) {
			s.Recovery.ThawedAt = s.Recovery.ThawedAt.Add(time.Microsecond)
		}},
		{name: "legacy API without committed freeze timing", issue: "recovery_live_freeze_mismatch", editLive: func(s *operations.ProjectRolloutSnapshot) {
			s.RecoveryFrozenAt, s.RecoveryCutoffAt = time.Time{}, time.Time{}
		}},
		{name: "signed timeline changes the freeze time", issue: "recovery_live_freeze_mismatch", editTimeline: func(timeline *releaseRecoveryTimeline) {
			timeline.FrozenAt = timeline.FrozenAt.Add(-time.Microsecond)
		}},
		{name: "signed cutoff differs from the live cutoff", issue: "recovery_live_freeze_mismatch", editProof: func(p *operations.RecoveryProof) {
			p.CutoffAt = p.CutoffAt.Add(time.Microsecond)
		}},
		{name: "new freeze", issue: "recovery_live_thaw_mismatch", editLive: func(s *operations.ProjectRolloutSnapshot) {
			s.Recovery = &dbschema.OperationRecoveryState{Generation: s.Recovery.Generation + 1, Frozen: true}
			s.ThawProofSHA256 = ""
		}},
		{name: "proof omits approved operation", issue: "recovery_thaw_effect_mismatch", editProof: func(p *operations.RecoveryProof) {
			p.ExpectedOperations = p.ExpectedOperations[:1]
		}},
		{name: "proof targets another instance", issue: "recovery_thaw_effect_mismatch", editProof: func(p *operations.RecoveryProof) {
			*p.ExpectedOperations[1].AssetID = "other-instance"
		}},
		{name: "proof targets another volume", issue: "recovery_thaw_effect_mismatch", editProof: func(p *operations.RecoveryProof) {
			*p.ExpectedOperations[1].VolumeID = "other-volume"
		}},
		{name: "proof has another acceptance time", issue: "recovery_thaw_effect_mismatch", editProof: func(p *operations.RecoveryProof) {
			p.ExpectedOperations[1].AcceptedAt = p.ExpectedOperations[1].AcceptedAt.Add(time.Microsecond)
		}},
		{name: "malformed proof", issue: "recovery_thaw_proof_unverified", editProof: func(p *operations.RecoveryProof) {
			p.Evidence = p.FreezeEvidence
		}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			f := newReleaseRecoveryFixture(t)
			f.gate.policy.Recovery[0].RequireLiveThawProof = true
			frozenAt, cutoffAt := f.timeline.FrozenAt, f.timeline.DisruptedAt
			if scenario.editTimeline != nil {
				scenario.editTimeline(&f.timeline)
			}
			f.writeArchive(t)
			proof := operations.RecoveryProof{Version: operations.RecoveryProofVersion, Generation: 2,
				FreezeEvidence: "fixture/freeze", Evidence: "fixture/reviewed", CoverageFrom: f.gate.policy.From, CutoffAt: cutoffAt,
				RequireArchiveResourceBinding: true}
			for _, receipt := range f.manifest.Receipts {
				asset, volume := receipt.Asset, receipt.Volume
				proof.ExpectedOperations = append(proof.ExpectedOperations, operations.RecoveryAdmission{ID: receipt.OperationID,
					Tenant: f.timeline.Tenant, Project: f.timeline.Project, Account: receipt.Account, Region: receipt.Region, Action: receipt.Action,
					AcceptedAt: f.gate.policy.From.Add(time.Minute), Status: "succeeded", ResourceKind: "instance", AssetID: &asset, VolumeID: &volume})
			}
			if scenario.editProof != nil {
				scenario.editProof(&proof)
			}
			body, err := json.Marshal(proof)
			if err != nil {
				t.Fatal(err)
			}
			writeReleaseFixture(t, f.gate.root, "thaw.json", body)
			f.gate.recovery[0].ThawProof = &releaseArtifact{Path: "thaw.json", SHA256: releaseSHA256(body)}
			f.gate.rollout = &operations.ProjectRolloutSnapshot{AsOf: f.gate.policy.Until, Tenant: f.timeline.Tenant, Project: f.timeline.Project,
				Accounts: []operations.AccountRollout{}, ThawProofSHA256: releaseSHA256(body),
				RecoveryFrozenAt: frozenAt, RecoveryCutoffAt: cutoffAt,
				Recovery: &dbschema.OperationRecoveryState{Generation: proof.Generation, ThawedAt: f.timeline.ThawedAt}}
			if scenario.editLive != nil {
				scenario.editLive(f.gate.rollout)
			}
			report, err := f.run(t)
			passed := scenario.issue == ""
			if (err == nil) != passed || report.Passed != passed || len(report.Recovery) != 1 {
				t.Fatalf("unexpected release decision: %+v (%v)", report, err)
			}
			result := report.Recovery[0]
			if result.ThawProofVerified == nil || *result.ThawProofVerified != passed || (!passed && !slices.Contains(result.Issues, scenario.issue)) {
				t.Fatalf("unexpected live thaw evidence: %+v", result)
			}
		})
	}
}

func TestOperationReleaseRecoveryEvidence(t *testing.T) {
	for _, scenario := range []struct {
		name  string
		issue string
		edit  func(*releaseRecoveryFixture)
	}{
		{name: "pitr"},
		{name: "failover", edit: func(f *releaseRecoveryFixture) {
			f.gate.policy.Recovery[0].Kind, f.timeline.Kind = "failover", "failover"
		}},
		{name: "wrong-environment", issue: "recovery_timeline_unverified", edit: func(f *releaseRecoveryFixture) {
			f.timeline.Environment = "other"
		}},
		{name: "overlapping-write-authority", issue: "recovery_timeline_unverified", edit: func(f *releaseRecoveryFixture) {
			f.timeline.TargetWritableAt = f.timeline.SourceFencedAt
		}},
		{name: "thaw-before-cloud-reconciliation", issue: "recovery_timeline_unverified", edit: func(f *releaseRecoveryFixture) {
			f.timeline.ThawedAt = f.timeline.APIReadyAt
		}},
		{name: "early-recovery-claim", issue: "recovery_operation_unverified", edit: func(f *releaseRecoveryFixture) {
			f.finishedAt = f.timeline.APIReadyAt.Add(-time.Second)
		}},
		{name: "late-first-dispatch", issue: "recovery_operation_unverified", edit: func(f *releaseRecoveryFixture) {
			f.dispatchedAt = f.timeline.DisruptedAt
		}},
		{name: "manual-settlement", issue: "recovery_operation_unverified", edit: func(f *releaseRecoveryFixture) {
			f.outcomeReason = "manual_review"
		}},
		{name: "positive-lag-fails-zero-budget", issue: "recovery_point_threshold_failed", edit: func(f *releaseRecoveryFixture) {
			*f.gate.policy.Recovery[0].MaximumRecoveryPointMS = 0
		}},
		{name: "api-over-threshold-by-one-nanosecond", issue: "recovery_api_threshold_failed", edit: func(f *releaseRecoveryFixture) {
			f.timeline.APIReadyAt = f.timeline.APIReadyAt.Add(time.Nanosecond)
		}},
		{name: "slow-cloud-reconciliation", issue: "recovery_reconciliation_threshold_failed", edit: func(f *releaseRecoveryFixture) {
			f.gate.policy.Recovery[0].MaximumReconciliationMS--
		}},
		{name: "duplicate-effect", issue: "duplicate_effects", edit: func(f *releaseRecoveryFixture) {
			one := uint64(1)
			f.timeline.Failures.DuplicateEffects = &one
		}},
		{name: "missing-zero-counter", issue: "stale_writer_success", edit: func(f *releaseRecoveryFixture) {
			f.timeline.Failures.StaleWriterSuccess = nil
		}},
		{name: "missing-post-point-receipt", issue: "recovery_receipts_unverified", edit: func(f *releaseRecoveryFixture) {
			f.manifest.ExpectedEffects = append(f.manifest.ExpectedEffects, delivery.ExpectedTerminalEffect{OperationID: "op-post-point", Status: "succeeded"})
			f.report.ExpectedEffects = append(f.report.ExpectedEffects, delivery.ExpectedTerminalEffectCheck{
				ExpectedTerminalEffect: f.manifest.ExpectedEffects[2], State: "receipt_missing",
			})
			f.report.Clean = false
		}},
		{name: "clean-report-omits-approved-operation", issue: "recovery_receipts_unverified", edit: func(f *releaseRecoveryFixture) {
			f.gate.policy.Recovery[0].ExpectedEffectsSHA256 = recoveryExpectedEffectsSHA256(map[string]string{
				"op-confirmed": "succeeded", "op-recovered": "succeeded", "op-post-point": "succeeded",
			})
		}},
		{name: "report-generated-after-thaw", issue: "recovery_receipts_unverified", edit: func(f *releaseRecoveryFixture) {
			f.report.CheckedAt = f.timeline.ThawedAt.Add(time.Nanosecond)
		}},
		{name: "confirmed-delivery-was-regenerated", issue: "recovery_receipts_unverified", edit: func(f *releaseRecoveryFixture) {
			f.report.Items[0].State, f.report.Items[0].SourceDelivery = "regenerated", "replacement-confirmed-delivery"
			f.report.Counts = map[string]int{"regenerated": 2}
		}},
		{name: "preserves-earlier-original-for-regenerated-delivery", edit: func(f *releaseRecoveryFixture) {
			stamp := f.dispatchedAt.Add(time.Second)
			f.manifest.Receipts[1].OccurredAt = &stamp
		}},
		{name: "confirmed-receipt-has-wrong-event-time", issue: "recovery_receipts_unverified", edit: func(f *releaseRecoveryFixture) {
			stamp := f.manifest.Receipts[0].OccurredAt.Add(time.Microsecond)
			f.manifest.Receipts[0].OccurredAt = &stamp
		}},
		{name: "regenerated-receipt-predates-dispatch", issue: "recovery_receipts_unverified", edit: func(f *releaseRecoveryFixture) {
			stamp := f.dispatchedAt.Add(-time.Microsecond)
			f.manifest.Receipts[1].OccurredAt = &stamp
		}},
		{name: "regenerated-receipt-postdates-restored-terminal", issue: "recovery_receipts_unverified", edit: func(f *releaseRecoveryFixture) {
			stamp := f.finishedAt.Add(time.Microsecond)
			f.manifest.Receipts[1].OccurredAt = &stamp
		}},
		{name: "receipt-uses-other-action", issue: "recovery_receipts_unverified", edit: func(f *releaseRecoveryFixture) {
			f.manifest.Receipts[1].Action = "stop"
		}},
		{name: "receipt-uses-other-asset", issue: "recovery_receipts_unverified", edit: func(f *releaseRecoveryFixture) {
			f.manifest.Receipts[0].Asset = "ins-other"
		}},
		{name: "receipt-uses-other-kind", issue: "recovery_receipts_unverified", edit: func(f *releaseRecoveryFixture) {
			f.manifest.Receipts[1].Type = "volume.operation.succeeded"
		}},
		{name: "receipt-uses-other-volume", issue: "recovery_receipts_unverified", edit: func(f *releaseRecoveryFixture) {
			f.manifest.Receipts[1].Volume = "vol-other"
		}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			f := newReleaseRecoveryFixture(t)
			if scenario.edit != nil {
				scenario.edit(&f)
			}
			f.writeArchive(t)
			report, err := f.run(t)
			passed := scenario.issue == ""
			if (err == nil) != passed || report.Passed != passed || len(report.Recovery) != 1 || report.Recovery[0].Passed != passed {
				t.Fatalf("unexpected recovery gate result: %+v, error %v", report, err)
			}
			result := report.Recovery[0]
			if !passed && !slices.Contains(result.Issues, scenario.issue) {
				t.Fatalf("missing %s in %+v", scenario.issue, result)
			}
			if passed && (result.RecoveryPointLagMS == nil || *result.RecoveryPointLagMS != 1000 ||
				result.APIRecoveryMS == nil || *result.APIRecoveryMS != 3000 || result.ReconciliationMS == nil || *result.ReconciliationMS != 2000) {
				t.Fatalf("unexpected recovery measurements: %+v", result)
			}
			if result.EventContinuityVerified != nil {
				t.Fatal("legacy evidence reported event continuity without an event anchor")
			}
		})
	}
}

func TestOperationReleaseRecoveryReceiptTimes(t *testing.T) {
	const issue = "recovery_receipts_unverified"
	for _, tc := range []struct {
		name, state, issue string
		edit               func(*releaseRecoveryFixture)
	}{
		{name: "legacy representative report"},
		{name: "representative times match live API", edit: func(f *releaseRecoveryFixture) {
			accepted := f.gate.policy.From.Add(time.Minute)
			for i := range f.report.Items {
				f.report.Items[i].SourceAcceptedAt = &accepted
				f.report.Items[i].SourceOccurredAt = f.manifest.Receipts[i].OccurredAt
			}
		}},
		{name: "additional matched", state: "matched"},
		{name: "additional regenerated", state: "regenerated"},
		{name: "additional missing admission", state: "regenerated", issue: issue, edit: func(f *releaseRecoveryFixture) {
			f.report.Items[2].SourceAcceptedAt = nil
		}},
		{name: "additional missing terminal", state: "matched", issue: issue, edit: func(f *releaseRecoveryFixture) {
			f.report.Items[2].SourceOccurredAt = nil
		}},
		{name: "additional matched time differs", state: "matched", issue: issue, edit: func(f *releaseRecoveryFixture) {
			different := f.manifest.Receipts[2].OccurredAt.Add(-time.Microsecond)
			f.manifest.Receipts[2].OccurredAt = &different
		}},
		{name: "additional original predates admission", state: "regenerated", issue: issue, edit: func(f *releaseRecoveryFixture) {
			early := f.report.Items[2].SourceAcceptedAt.Add(-time.Microsecond)
			f.manifest.Receipts[2].OccurredAt = &early
		}},
		{name: "additional original postdates terminal", state: "regenerated", issue: issue, edit: func(f *releaseRecoveryFixture) {
			late := f.report.Items[2].SourceOccurredAt.Add(time.Microsecond)
			f.manifest.Receipts[2].OccurredAt = &late
		}},
		{name: "additional terminal postdates report", state: "regenerated", issue: issue, edit: func(f *releaseRecoveryFixture) {
			late := f.report.CheckedAt.Add(time.Microsecond)
			f.report.Items[2].SourceOccurredAt = &late
		}},
		{name: "representative admission differs from live API", issue: issue, edit: func(f *releaseRecoveryFixture) {
			changed := f.gate.policy.From.Add(time.Minute + time.Microsecond)
			f.report.Items[0].SourceAcceptedAt = &changed
		}},
		{name: "representative terminal differs from live API", issue: issue, edit: func(f *releaseRecoveryFixture) {
			changed := f.finishedAt.Add(time.Microsecond)
			f.report.Items[1].SourceOccurredAt = &changed
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newReleaseRecoveryFixture(t)
			if tc.state != "" {
				f.addSupplementalReceipt(tc.state)
			}
			if tc.edit != nil {
				tc.edit(&f)
			}
			f.writeArchive(t)
			report, err := f.run(t)
			passed := tc.issue == ""
			if (err == nil) != passed || report.Passed != passed || len(report.Recovery) != 1 || report.Recovery[0].Passed != passed {
				t.Fatalf("unexpected recovery gate result: %+v, error %v", report, err)
			}
			if !passed && !slices.Contains(report.Recovery[0].Issues, tc.issue) {
				t.Fatalf("missing %s in %+v", tc.issue, report.Recovery[0])
			}
		})
	}
}

func TestOperationReleaseRecoveryBindsCompletionToExpectedTerminals(t *testing.T) {
	for _, tc := range []struct {
		name, state string
		late        bool
		unapproved  bool
	}{
		{name: "approved terminal exactly at completion", state: "matched"},
		{name: "approved matched terminal after declared completion", state: "matched", late: true},
		{name: "approved regenerated terminal after declared completion", state: "regenerated", late: true},
		{name: "unapproved receipt after declared completion", state: "matched", late: true, unapproved: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newReleaseRecoveryFixture(t)
			policy := &f.gate.policy.Recovery[0]
			approvedDigest := policy.ExpectedEffectsSHA256
			f.addSupplementalReceipt(tc.state)
			terminal := f.timeline.CloudReconciledAt
			if tc.late {
				terminal = terminal.Add(time.Microsecond)
			}
			f.report.Items[2].SourceOccurredAt = &terminal
			if tc.state == "matched" {
				f.manifest.Receipts[2].OccurredAt = &terminal
			} else {
				receipt, item := f.manifest.Receipts[2], f.report.Items[2]
				receipt.DeliveryID, receipt.OccurredAt = "supplemental-exact", &f.finishedAt
				item.DeliveryID, item.SourceDelivery = receipt.DeliveryID, receipt.DeliveryID
				item.State, item.SourceOccurredAt = "matched", receipt.OccurredAt
				f.manifest.Receipts = append(f.manifest.Receipts, receipt)
				f.report.Items = append(f.report.Items, item)
				f.report.Counts["matched"]++
			}
			want := releaseRecoveryTerminal{OperationID: f.manifest.Receipts[2].OperationID, RecordedAt: terminal}
			if tc.unapproved {
				policy.ExpectedEffectsSHA256 = approvedDigest
				f.manifest.ExpectedEffects = f.manifest.ExpectedEffects[:2]
				f.report.ExpectedEffects = f.report.ExpectedEffects[:2]
				want = releaseRecoveryTerminal{OperationID: f.timeline.RecoveredOperation, RecordedAt: f.finishedAt}
			}
			rejected := tc.late && !tc.unapproved
			f.writeArchive(t)
			server := f.serve(t)
			_, policyPath, digest := prepareReleaseFixturePolicy(t, instanceLifecycleFixture{releaseGateFixture: f.gate}, server)
			selection := signedOperationEvidence{Version: 1, PolicySHA256: digest, Cases: f.gate.records, Recovery: f.gate.recovery}
			const issue = "recovery_completion_before_expected_terminal"
			var prepared bytes.Buffer
			err := runReleaseSelection(t, server, f.gate.root, policyPath, selection, &prepared)
			if rejected {
				if err == nil || !strings.Contains(err.Error(), issue) || prepared.Len() != 0 {
					t.Errorf("待签未按预期拒绝迟到的已批准终态，输出长度=%d，错误=%v", prepared.Len(), err)
				}
			} else if err != nil || prepared.Len() == 0 {
				t.Errorf("符合时序的恢复证据被拒绝: %v", err)
			}
			report, err := f.gate.run(t, server, nil, nil)
			if (err != nil) != rejected || report.Passed == rejected || len(report.Recovery) != 1 {
				t.Fatalf("签验拒绝预期=%t，报告通过=%t，恢复用例数=%d，错误=%v", rejected, report.Passed, len(report.Recovery), err)
			}
			result := report.Recovery[0]
			if latest := result.LatestExpectedTerminal; latest == nil || latest.OperationID != want.OperationID || !latest.RecordedAt.Equal(want.RecordedAt) {
				t.Fatalf("报告中的最晚已批准终态为 %+v，期望 %+v", latest, want)
			}
			if slices.Contains(result.Issues, issue) != rejected {
				t.Fatalf("预期拒绝=%t，签验问题=%v", rejected, result.Issues)
			}
		})
	}
}

func TestOperationReleaseRecoveryEventContinuity(t *testing.T) {
	for _, scenario := range []struct {
		name  string
		issue string
		edit  func(*releaseRecoveryFixture)
	}{
		{name: "preserved"},
		{name: "also checks submitted optional evidence", edit: func(f *releaseRecoveryFixture) {
			f.gate.policy.Recovery[0].RequireEventContinuity = false
		}},
		{name: "rejects mismatching optional evidence", issue: "recovery_dispatch_event_unverified", edit: func(f *releaseRecoveryFixture) {
			f.gate.policy.Recovery[0].RequireEventContinuity = false
			f.timeline.EventContinuity.RecoveredDispatch = f.timeline.EventContinuity.ConfirmedTerminal
		}},
		{name: "missing signed event anchors", issue: "recovery_event_continuity_missing", edit: func(f *releaseRecoveryFixture) {
			f.timeline.EventContinuity = nil
		}},
		{name: "retained terminal replaced at same sequence and time", issue: "recovery_confirmed_terminal_event_unverified", edit: func(f *releaseRecoveryFixture) {
			f.liveEventContinuity.ConfirmedTerminal.Fingerprint = strings.Repeat("d", 64)
		}},
		{name: "dispatch sequence differs by one", issue: "recovery_dispatch_event_unverified", edit: func(f *releaseRecoveryFixture) {
			f.timeline.EventContinuity.RecoveredDispatch.Sequence = "9007199254740992"
		}},
		{name: "dispatch timestamp differs with preserved fingerprint", issue: "recovery_dispatch_event_unverified", edit: func(f *releaseRecoveryFixture) {
			f.dispatchedAt = f.dispatchedAt.Add(time.Microsecond)
		}},
		{name: "older API omits fingerprint", issue: "recovery_settlement_event_unverified", edit: func(f *releaseRecoveryFixture) {
			f.liveEventContinuity.RecoveredTerminal.Fingerprint = ""
		}},
		{name: "signed anchor has malformed fingerprint", issue: "recovery_settlement_event_unverified", edit: func(f *releaseRecoveryFixture) {
			f.timeline.EventContinuity.RecoveredTerminal.Fingerprint = strings.Repeat("C", 64)
		}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			f := newReleaseRecoveryFixture(t)
			want := f.liveEventContinuity
			f.timeline.EventContinuity = &want
			f.gate.policy.Recovery[0].RequireEventContinuity = true
			if scenario.edit != nil {
				scenario.edit(&f)
			}
			f.writeArchive(t)
			report, err := f.run(t)
			passed := scenario.issue == ""
			if (err == nil) != passed || report.Passed != passed || len(report.Recovery) != 1 {
				t.Fatalf("unexpected recovery report: %+v, %v", report, err)
			}
			result := report.Recovery[0]
			if result.EventContinuityVerified == nil || *result.EventContinuityVerified != passed ||
				result.Passed != passed || (!passed && !slices.Contains(result.Issues, scenario.issue)) {
				t.Fatalf("unexpected event continuity result: %+v", result)
			}
		})
	}
}

func TestOperationReleaseRecoveryRejectsIncompleteSignedArchives(t *testing.T) {
	for _, scenario := range []struct {
		name string
		edit func(*releaseRecoveryFixture)
	}{
		{"missing-archive", func(f *releaseRecoveryFixture) { f.gate.recovery = nil }},
		{"wrong-archive-name", func(f *releaseRecoveryFixture) { f.gate.recovery[0].Name = "other" }},
		{"duplicate-artifact", func(f *releaseRecoveryFixture) { f.gate.recovery[0].ReceiptReport = f.gate.recovery[0].Timeline }},
		{"missing-required-thaw-proof", func(f *releaseRecoveryFixture) { f.gate.policy.Recovery[0].RequireLiveThawProof = true }},
		{"no-build-provenance", func(f *releaseRecoveryFixture) { f.gate.policy.RequireWorkerRevision = false }},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			f := newReleaseRecoveryFixture(t)
			f.writeArchive(t)
			scenario.edit(&f)
			if report, err := f.run(t); err == nil || report.Passed || len(report.Cases) != 0 {
				t.Fatalf("invalid recovery material was accepted: %+v, error %v", report, err)
			}
		})
	}
}

type releaseRecoveryFixture struct {
	gate                     releaseGateFixture
	timeline                 releaseRecoveryTimeline
	manifest                 delivery.ReceiptManifest
	report                   delivery.Reconciliation
	finishedAt, dispatchedAt time.Time
	outcomeReason            string
	liveEventContinuity      releaseRecoveryEventContinuity
}

const recoveryDispatchSequence = int64(9007199254740993)

func newReleaseRecoveryFixture(t *testing.T) releaseRecoveryFixture {
	t.Helper()
	f := releaseRecoveryFixture{gate: newReleaseGateFixture(t)}
	f.gate.customDispatch = true
	p := &f.gate.policy
	start := p.From
	p.RequireWorkerRevision, p.RequireAPIRevision = true, true
	f.gate.headers = func(_ *http.Request, header http.Header) { header.Set(models.BuildRevisionHeader, p.Revision) }
	for i, name := range []string{"confirmed", "recovered"} {
		p.Cases[i].Name, p.Cases[i].ExpectedStatus = name, "succeeded"
		p.Cases[i].ExpectNoDispatch = false
		f.gate.records[i].Name, f.gate.records[i].Operation = name, "op-"+name
	}
	pointBudget := int64(1000)
	p.Recovery = []releaseRecoveryCase{{Name: "pg-recovery", Kind: "pitr", ConfirmedCase: "confirmed", RecoveredCase: "recovered",
		MaximumRecoveryPointMS: &pointBudget, MaximumAPIRecoveryMS: 3000, MaximumReconciliationMS: 2000,
		ExpectedEffectsSHA256: recoveryExpectedEffectsSHA256(map[string]string{"op-confirmed": "succeeded", "op-recovered": "succeeded"})}}
	point := start.Add(3 * time.Minute)
	f.timeline = releaseRecoveryTimeline{Version: 1, Name: "pg-recovery", Kind: "pitr", Revision: p.Revision, Environment: p.Environment,
		Tenant: p.Tenant, Project: p.Project, Provider: p.Cases[0].Provider, Account: p.Cases[0].Account, Region: p.Cases[0].Region,
		ConfirmedOperation: "op-confirmed", RecoveredOperation: "op-recovered", FrozenAt: point.Add(-time.Second), RecoveryPointAt: point,
		DisruptedAt: point.Add(time.Second), SourceFencedAt: point.Add(2 * time.Second), TargetWritableAt: point.Add(3 * time.Second),
		APIReadyAt: point.Add(4 * time.Second), CloudReconciledAt: point.Add(6 * time.Second), ThawedAt: point.Add(9 * time.Second),
		Failures: f.gate.records[0].Failures}
	f.finishedAt, f.dispatchedAt = point.Add(5*time.Second), start.Add(90*time.Second)
	f.outcomeReason = "desired_state_observed"
	anchor := func(operation string, sequence int64, status string, at time.Time, revision string) releaseRecoveryEventAnchor {
		event := operations.OperationEvent{Sequence: sequence, Status: status, RecordedAt: at, DispatchWorkerRevision: revision}
		return releaseRecoveryEventAnchor{Sequence: strconv.FormatInt(sequence, 10), Fingerprint: event.CursorFingerprintFor(operation)}
	}
	f.liveEventContinuity = releaseRecoveryEventContinuity{
		ConfirmedTerminal: anchor(f.timeline.ConfirmedOperation, 9, "succeeded", start.Add(2*time.Minute), ""),
		RecoveredDispatch: anchor(f.timeline.RecoveredOperation, recoveryDispatchSequence, "applying", f.dispatchedAt, p.Revision),
		RecoveredTerminal: anchor(f.timeline.RecoveredOperation, recoveryDispatchSequence+1, "succeeded", f.finishedAt, ""),
	}
	coverage := &delivery.ReceiptCoverage{From: start, Until: point.Add(7 * time.Second)}
	f.manifest = delivery.ReceiptManifest{Sink: "it-backup", Tenant: p.Tenant, Project: p.Project, Coverage: coverage}
	f.report = delivery.Reconciliation{Sink: f.manifest.Sink, Tenant: p.Tenant, Project: p.Project, Coverage: coverage, CheckedAt: point.Add(8 * time.Second),
		Clean: true, Counts: map[string]int{"matched": 1, "regenerated": 1}}
	for i, id := range []string{"op-confirmed", "op-recovered"} {
		deliveryID, state, source := id+"-event", "matched", id+"-event"
		occurred := start.Add(2 * time.Minute)
		if i == 1 {
			state, source, occurred = "regenerated", id+"-regenerated", f.finishedAt
		}
		effect := delivery.ExpectedTerminalEffect{OperationID: id, Status: "succeeded"}
		receipt := delivery.TerminalReceipt{DeliveryID: deliveryID, OperationID: id, EffectID: "cmp-op-final-v1:" + id,
			Type: "instance.operation.succeeded", Action: "start", Account: f.timeline.Account, Region: f.timeline.Region,
			Asset: f.gate.records[i].AssetID, BodySHA256: releaseSHA256([]byte(id)), OccurredAt: &occurred}
		f.manifest.Receipts = append(f.manifest.Receipts, receipt)
		f.manifest.ExpectedEffects = append(f.manifest.ExpectedEffects, effect)
		f.report.ExpectedEffects = append(f.report.ExpectedEffects, delivery.ExpectedTerminalEffectCheck{
			ExpectedTerminalEffect: effect, State: "verified", SourceStatus: "succeeded",
		})
		f.report.Items = append(f.report.Items, delivery.ReconciliationItem{EffectID: receipt.EffectID, OperationID: id,
			DeliveryID: deliveryID, State: state, SourceStatus: "succeeded", SourceDelivery: source})
	}
	return f
}

func (f *releaseRecoveryFixture) writeArchive(t *testing.T) {
	t.Helper()
	write := func(name string, data any) releaseArtifact {
		t.Helper()
		serialized, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		writeReleaseFixture(t, f.gate.root, name, serialized)
		return releaseArtifact{Path: name, SHA256: releaseSHA256(serialized)}
	}
	f.gate.recovery = []releaseRecoveryArchive{{Name: f.timeline.Name,
		Timeline: write("timeline.json", f.timeline), ReceiptManifest: write("receipts.json", f.manifest), ReceiptReport: write("reconcile.json", f.report)}}
}

func (f *releaseRecoveryFixture) addSupplementalReceipt(state string) {
	const operationID = "op-supplemental"
	receipt := f.manifest.Receipts[1]
	receipt.OperationID, receipt.EffectID, receipt.DeliveryID = operationID, "cmp-op-final-v1:"+operationID, "supplemental-delivery"
	accepted, terminal := f.gate.policy.From.Add(time.Minute), *receipt.OccurredAt
	item := delivery.ReconciliationItem{
		EffectID: receipt.EffectID, OperationID: receipt.OperationID, DeliveryID: receipt.DeliveryID,
		State: state, SourceStatus: "succeeded", SourceDelivery: receipt.DeliveryID,
		SourceAcceptedAt: &accepted, SourceOccurredAt: &terminal,
	}
	if state == "regenerated" {
		item.SourceDelivery = "supplemental-replacement"
		original := terminal.Add(-time.Microsecond)
		receipt.OccurredAt = &original
	}
	effect := delivery.ExpectedTerminalEffect{OperationID: operationID, Status: "succeeded"}
	f.manifest.Receipts = append(f.manifest.Receipts, receipt)
	f.manifest.ExpectedEffects = append(f.manifest.ExpectedEffects, effect)
	f.report.ExpectedEffects = append(f.report.ExpectedEffects, delivery.ExpectedTerminalEffectCheck{
		ExpectedTerminalEffect: effect, State: "verified", SourceStatus: "succeeded",
	})
	f.report.Items = append(f.report.Items, item)
	f.report.Counts[state]++
	f.gate.policy.Recovery[0].ExpectedEffectsSHA256 = recoveryExpectedEffectsSHA256(map[string]string{
		f.timeline.ConfirmedOperation: "succeeded", f.timeline.RecoveredOperation: "succeeded", operationID: "succeeded",
	})
}

func (f releaseRecoveryFixture) run(t *testing.T) (operationReleaseReport, error) {
	t.Helper()
	return f.gate.run(t, f.serve(t), nil, nil)
}

func (f releaseRecoveryFixture) serve(t *testing.T) *httptest.Server {
	t.Helper()
	wire := func(request *http.Request, data any) (int, any) {
		switch value := data.(type) {
		case operations.Operation:
			value.ResourceKind = provider.Instance
			if value.ID == "op-recovered" {
				value.UpdatedAt = &f.finishedAt
				value.OutcomeReason = f.outcomeReason
			}
			data = value
		case operations.EventPage:
			if request.URL.Query().Get("after") == "7" {
				terminal := value.Events[0]
				first := f.gate.policy.From.Add(80 * time.Second)
				dispatch := operations.OperationEvent{Sequence: 8, Status: "applying", DispatchWorkerRevision: f.gate.policy.Revision}
				terminal.CursorFingerprint = f.liveEventContinuity.ConfirmedTerminal.Fingerprint
				if strings.Contains(request.URL.Path, "/op-recovered/") {
					terminal.RecordedAt, first = f.finishedAt, f.dispatchedAt
					dispatch.Sequence = recoveryDispatchSequence
					dispatch.CursorFingerprint = f.liveEventContinuity.RecoveredDispatch.Fingerprint
					terminal.Sequence = recoveryDispatchSequence + 1
					terminal.CursorFingerprint = f.liveEventContinuity.RecoveredTerminal.Fingerprint
				}
				dispatch.RecordedAt = first
				value.Events = []operations.OperationEvent{dispatch, terminal}
				value.NextAfter = terminal.Sequence
				data = value
			}
		}
		return http.StatusOK, data
	}
	return serveReleaseFixture(t, f.gate, wire)
}
