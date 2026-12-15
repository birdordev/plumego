package localruntime

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func TestProtectionMonitorFirstScheduledAttempt(t *testing.T) {
	dir := t.TempDir()
	scheduleFile, receiptFile := filepath.Join(dir, "schedule.json"), filepath.Join(dir, "daily.json")
	raw, err := json.Marshal(delivery.ProtectionSchedule{Name: "daily", Source: "website-files", SourceProfile: filepath.Join(dir, "source.json"),
		StatusFile: receiptFile, Timezone: "UTC", At: "07:00", Missed: "skip"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(scheduleFile, raw, 0600); err != nil {
		t.Fatal(err)
	}
	slot := time.Date(2026, time.November, 1, 7, 0, 0, 0, time.UTC)
	source := protectionStatusSource{Name: "daily", File: receiptFile, ScheduleFile: scheduleFile, ActiveAt: slot}
	if !validProtectionSources([]protectionStatusSource{source}) {
		t.Fatal("valid protection schedule was rejected")
	}
	for _, tc := range []struct {
		name         string
		now          time.Time
		wantStatus   string
		wantExpected time.Time
		wantNext     time.Time
	}{
		{"before activation", slot.Add(-time.Second), "waiting", time.Time{}, slot},
		{"in grace", slot.Add(protectionScheduleGrace - time.Second), "waiting", slot, slot.Add(24 * time.Hour)},
		{"missed first attempt", slot.Add(protectionScheduleGrace), "overdue", slot, slot.Add(24 * time.Hour)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			observed, err := collectProtectionStatuses([]protectionStatusSource{source}, tc.now)
			if err != nil || len(observed) != 1 || !observed[0].valid() {
				t.Fatalf("invalid protection observation: %+v %v", observed, err)
			}
			report := observed[0].Protection
			if report.Status != tc.wantStatus || report.Receipt != nil ||
				!report.ExpectedSlot.Equal(tc.wantExpected) || !report.NextDue.Equal(tc.wantNext) {
				t.Fatalf("unexpected protection window: %+v", report)
			}
		})
	}
	source.ActiveAt = time.Time{}
	if validProtectionSources([]protectionStatusSource{source}) {
		t.Fatal("an activation time is required with a schedule file")
	}
}
