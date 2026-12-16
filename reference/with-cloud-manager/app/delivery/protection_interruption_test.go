//go:build linux || darwin

package delivery

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestProtectionObservationAfterProcessExit(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "source")
	repository := filepath.Join(dir, "repository")
	for _, path := range []string{source, repository} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(source, "index.html"), []byte("backup fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	profile := filepath.Join(dir, "schedule.json")
	status := protectionStatusFixturePath(t, "daily")
	sourceProfile := filepath.Join(dir, "source.json")
	fixtureJSON(t, sourceProfile, FilesBackupProfile{Name: "website", BackupID: "baseline", Root: source, Repository: repository})
	fixtureJSON(t, profile, ProtectionSchedule{Name: "daily", Source: "website-files", SourceProfile: sourceProfile,
		StatusFile: status, Timezone: "UTC", At: now.Format("15:04"), Missed: "latest"})
	if _, err := RunProtectionTick(t.Context(), profile, now.Add(-24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	repo, err := openSnapshotRepository(t.Context(), repository)
	if err != nil {
		t.Fatal(err)
	}
	held := true
	t.Cleanup(func() {
		if held {
			if err := repo.closeChecked(); err != nil {
				t.Error(err)
			}
		}
	})
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestProtectionObservationWorker$")
	cmd.Env = append(os.Environ(), "CMP_TEST_INTERRUPTED_BACKUP_PROFILE="+profile,
		"CMP_TEST_INTERRUPTED_BACKUP_TIME="+now.Format(time.RFC3339Nano))
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
				t.Error(err)
			}
			if err := cmd.Wait(); err != nil && cmd.ProcessState == nil {
				t.Error(err)
			}
		}
	})
	deadline := time.Now().Add(8 * time.Second)
	for {
		report, interrupted, err := ObserveProtectionStatus(status)
		if err != nil || interrupted {
			t.Fatalf("a live execution was treated as interrupted: %v", err)
		}
		if report.Current.State == protectionRunning {
			break
		}
		if !time.Now().Before(deadline) {
			t.Fatal("backup worker did not begin recording")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	var exitErr *exec.ExitError
	if err := cmd.Wait(); !errors.As(err, &exitErr) || exitErr.ExitCode() != -1 {
		t.Fatalf("backup worker was not killed: %v", err)
	}
	report, interrupted, err := ObserveProtectionStatus(status)
	if err != nil || !interrupted || report.Current.State != protectionRunning || report.LastSuccess == nil ||
		!report.LastSuccess.Slot.Before(report.Current.Slot) {
		t.Fatalf("lost interruption or previous success: %+v, interrupted=%t, err=%v", report, interrupted, err)
	}
	held = false
	if err := repo.closeChecked(); err != nil {
		t.Fatal(err)
	}
	if _, err := RunProtectionTick(t.Context(), profile, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	report, interrupted, err = ObserveProtectionStatus(status)
	if err != nil || interrupted || report.Current.State != protectionComplete {
		t.Fatalf("retry did not publish completion: %+v, interrupted=%t, err=%v", report, interrupted, err)
	}
}

func TestProtectionObservationWorker(t *testing.T) {
	profile := os.Getenv("CMP_TEST_INTERRUPTED_BACKUP_PROFILE")
	if profile == "" {
		t.Skip("runs in the isolated backup interruption test process")
	}
	now, err := time.Parse(time.RFC3339Nano, os.Getenv("CMP_TEST_INTERRUPTED_BACKUP_TIME"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RunProtectionTick(t.Context(), profile, now); err != nil {
		t.Fatal(err)
	}
}
