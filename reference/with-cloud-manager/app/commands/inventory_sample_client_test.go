package commands

import (
	"testing"
	"time"

	"with-cloud-manager/internal/inventory"
)

func TestInventoryRepeatRequiresFullWindowEvidence(t *testing.T) {
	since := time.Date(2026, 11, 28, 8, 0, 0, 0, time.UTC)
	repeat := inventory.FreshnessRepeatSummary{Since: since, CompletedTwice: 2}
	asOf := since.Add(time.Hour)
	if validInventoryRepeatSummary(&repeat, since, asOf, 2) {
		t.Fatal("accepted a completion-only report without full-window evidence")
	}
	repeat.WindowBasis = "scan_started_and_completed"
	if validInventoryRepeatSummary(&repeat, since, asOf, 2) {
		t.Fatal("accepted a report that does not bind scan start to schedule activation")
	}
	repeat.WindowBasis = inventory.FreshnessRepeatWindowBasis
	if !validInventoryRepeatSummary(&repeat, since, asOf, 2) {
		t.Fatal("rejected a consistent full-window report")
	}
	if validInventoryRepeatSummary(&repeat, since, asOf, 3) {
		t.Fatal("accepted a full-window report with inconsistent counts")
	}
}
