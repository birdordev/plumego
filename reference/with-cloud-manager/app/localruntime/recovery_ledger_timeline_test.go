package localruntime

import (
	"errors"
	"strings"
	"testing"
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
