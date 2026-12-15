//go:build linux || darwin

package delivery

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestProtectionStatusRetainsMostRecentSuccess(t *testing.T) {
	f := newBundleScheduleFixture(t, false)
	f.schedule.StatusFile = protectionStatusFixturePath(t, f.schedule.Name)
	fixtureJSON(t, f.config, f.schedule)
	if _, err := RunProtectionTick(t.Context(), f.config, f.slot.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	status, err := ReadProtectionStatus(f.schedule.StatusFile)
	if err != nil || status.Current.State != protectionComplete || !status.NextDue.Equal(f.slot.Add(24*time.Hour)) || status.LastSuccess == nil ||
		status.LastSuccess.RecoveryPoint == nil || status.LastSuccess.RecoveryPoint.SHA256 != f.point.SHA256 {
		t.Fatalf("successful bundle status: %+v %v", status, err)
	}
	if _, err := RunProtectionTick(t.Context(), f.config, f.slot.Add(24*time.Hour)); !errors.Is(err, errNoScheduledRecoveryPoint) {
		t.Fatalf("expected source failure: %v", err)
	}
	failed, err := ReadProtectionStatus(f.schedule.StatusFile)
	if err != nil || failed.Current.State != protectionCaptureFailed || failed.Current.BackupID != "" ||
		failed.LastSuccess == nil || !sameProtectionAttempt(*failed.LastSuccess, *status.LastSuccess) {
		t.Fatalf("source failure discarded prior evidence: %+v %v", failed, err)
	}
	if _, err := RunProtectionTick(t.Context(), f.config, f.slot.Add(time.Minute)); !errors.Is(err, errProtectionStatus) {
		t.Fatalf("stale invocation was accepted: %v", err)
	}
	unchanged, err := ReadProtectionStatus(f.schedule.StatusFile)
	if err != nil || !unchanged.Current.Slot.Equal(failed.Current.Slot) || unchanged.Current.State != failed.Current.State {
		t.Fatalf("old invocation replaced current status: %+v %v", unchanged, err)
	}
	if info, err := os.Lstat(f.schedule.StatusFile); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("unexpected status permissions: %v %v", info, err)
	}
}

func TestProtectionStatusRejectsMalformedEvidence(t *testing.T) {
	now := time.Now().UTC()
	status := ProtectionStatus{Version: 1, Schedule: "test", Source: "website-files", NextDue: now.Add(24 * time.Hour),
		Current: ProtectionAttempt{Slot: now, StartedAt: now, FinishedAt: &now, State: protectionComplete, BackupID: "x"}}
	if status.Valid() {
		t.Fatal("invalid backup ID was accepted")
	}
	if _, err := ReadProtectionStatus(filepath.Join(t.TempDir(), "absent.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing status could not be distinguished: %v", err)
	}
}

func TestProtectionStatusNextDueSkipsMissingLocalTime(t *testing.T) {
	location, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	slot := time.Date(2026, time.March, 7, 2, 30, 0, 0, location)
	want := time.Date(2026, time.March, 9, 2, 30, 0, 0, location)
	if got := nextProtectionSlot(slot); !got.Equal(want) {
		t.Fatalf("next due across the DST gap: got %s want %s", got, want)
	}
}

func protectionStatusFixturePath(t *testing.T, schedule string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "status")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, schedule+".json")
}
