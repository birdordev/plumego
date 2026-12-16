package localruntime

import (
	"errors"
	"math"
	"strings"
	"testing"
	"time"
)

func TestRecoveryLedgerTimelineBeforeReceipt(t *testing.T) {
	t.Parallel()
	const budget = `"max_rpo_ms":10000,"max_rto_ms":30000`
	for _, tc := range []struct {
		name, kind, manifest, point string
	}{
		{"legacy", pvcRecoveryKind, "{" + budget + "}", ""},
		{"PVC", pvcRecoveryKind, "{" + budget + `,"recovery_point_at":"2026-12-16T10:00:00+08:00"}`, "2026-12-16T02:00:00Z"},
		{"keeper", keeperApprovalKind, "{" + budget + `,"recovery_point_at":"2026-12-16T10:00:00Z"}`, "2026-12-16T10:00:00Z"},
		{"project", "site-project-data-restore", `{"data_restore":{"plan":{"snapshot_at":"2026-12-16T10:00:00Z","reference_at":"2026-12-16T10:00:01Z"}}}`, "2026-12-16T10:00:00Z"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entry := recoveryLedgerEntry{Kind: tc.kind}
			if err := entry.setMeasurements(tc.manifest, "", nil); err != nil {
				t.Fatal(err)
			}
			if tc.point == "" {
				if entry.Timeline != nil {
					t.Fatalf("legacy timeline must be absent: %+v", entry.Timeline)
				}
				return
			}
			if entry.Timeline == nil || entry.Timeline.RecoveryPointAt.Format("2006-01-02T15:04:05Z07:00") != tc.point ||
				!entry.Timeline.StartedAt.IsZero() || entry.Measurement != nil {
				t.Fatalf("unexpected pending recovery data: %+v", entry.Timeline)
			}
			if tc.name == "project" && (entry.Timeline.ReferenceAt.IsZero() || !entry.Timeline.FailureAt.IsZero()) {
				t.Fatalf("unexpected project measurement reference: %+v", entry.Timeline)
			}
		})
	}
}

func TestRecoveryLedgerSiteDrillTimeline(t *testing.T) {
	t.Parallel()
	const manifest = `{"max_rpo_ms":2000,"max_rto_ms":3000,"failure_at":"2026-12-16T10:00:02Z"}`
	const proof = `{"operation_id":"drill","plan_sha256":"fingerprint","observed_rpo_ms":2000,"observed_rto_ms":3000,
		"objectives_met":true,"recovery_point_at":"2026-12-16T10:00:00Z","read_back_at":"2026-12-16T10:00:05Z"}`
	entry := recoveryLedgerEntry{ID: "drill", Kind: SiteRecoveryDrillKind, Status: operationSucceeded, ReceiptState: "restored"}
	if err := entry.setMeasurements(manifest, "fingerprint", []byte(proof)); err != nil {
		t.Fatal(err)
	}
	if entry.Timeline == nil || entry.Measurement == nil ||
		entry.Timeline.FailureAt.Sub(entry.Timeline.RecoveryPointAt).Milliseconds() != entry.Measurement.ObservedRPOMS ||
		entry.Measurement.ReadBackAt.Sub(entry.Timeline.FailureAt).Milliseconds() != entry.Measurement.ObservedRTOMS {
		t.Fatalf("timeline and measurements disagree: %+v %+v", entry.Timeline, entry.Measurement)
	}
	invalid := strings.Replace(proof, "10:00:00Z", "10:00:03Z", 1)
	if err := entry.setMeasurements(manifest, "fingerprint", []byte(invalid)); !errors.Is(err, errRecoveryLedgerEvidence) {
		t.Fatalf("accepted a point after the failure: %v", err)
	}
}

func TestRecoveryLedgerDeadline(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 999999999, time.UTC)
	deadline := start.Add(1001 * time.Millisecond)
	for _, tc := range []struct {
		name    string
		at      time.Time
		status  string
		overdue bool
	}{
		{"before", start, "approved", false}, {"exact", deadline, "claimed", false},
		{"late", deadline.Add(time.Nanosecond), "uncertain", true}, {"terminal", deadline.Add(time.Hour), "rejected", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entry := recoveryLedgerEntry{Status: tc.status, Budget: &recoveryLedgerBudget{MaxRTOMS: 1001}, Timeline: &recoveryLedgerTimeline{FailureAt: start}}
			entry.assessDeadline(tc.at)
			if !entry.RTODeadlineAt.Equal(deadline) || entry.matchesOutcome("overdue") != tc.overdue || entry.matchesOutcome("missed_rto") {
				t.Fatalf("等待状态判定异常 %+v", entry)
			}
		})
	}
	entry := recoveryLedgerEntry{Kind: "site-project-data-restore", Status: "claimed", Budget: &recoveryLedgerBudget{MaxRTOMS: 1}, Timeline: &recoveryLedgerTimeline{ReferenceAt: start}}
	entry.assessDeadline(deadline)
	if !entry.RTODeadlineAt.IsZero() {
		t.Fatal("不可使用参考时间推算执行起点")
	}
	entry.Timeline.StartedAt = start
	entry.Budget.MaxRTOMS = math.MaxInt64
	entry.assessDeadline(deadline)
	if !entry.RTODeadlineAt.IsZero() {
		t.Fatal("超大预算不应溢出")
	}
	entry.Budget.MaxRTOMS = 1001
	entry.assessDeadline(deadline)
	if !entry.RTODeadlineAt.Equal(deadline) {
		t.Fatal("原生项目恢复截止时间不符")
	}
}

func TestProjectRecoveryReceiptDeadline(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 999000000, time.UTC)
	deadline := at.Add(time.Millisecond)
	for _, status := range []string{"claimed", "uncertain", "rejected", "cancelled"} {
		entry := recoveryLedgerEntry{Kind: "site-project-data-restore", Status: status, Timeline: &recoveryLedgerTimeline{}, Budget: &recoveryLedgerBudget{MaxRTOMS: 1}, WriteAuthorizedAt: at}
		entry.assessDeadline(deadline)
		if !entry.OverdueAsOf.IsZero() {
			t.Fatal("截止时刻仍在预算内")
		}
		entry.assessDeadline(deadline.Add(time.Nanosecond))
		pending := status == "claimed" || status == "uncertain"
		if entry.matchesOutcome("overdue") != pending || !entry.RTODeadlineAt.IsZero() || entry.WaitDeadlineAt.Equal(deadline) != pending || entry.matchesOutcome("missed_rto") {
			t.Fatalf("回执等待与执行计时混淆 %+v", entry)
		}
	}
}
