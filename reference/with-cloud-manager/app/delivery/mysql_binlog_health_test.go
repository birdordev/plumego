package delivery

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMySQLArchiveHealthTracksBacklogAcrossFailures(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	statusDirectory := filepath.Join(dir, "status")
	if err := os.Mkdir(statusDirectory, 0700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(statusDirectory)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := root.Close(); err != nil {
			t.Error(err)
		}
	}()
	profile := filepath.Join(dir, "profile.json")
	p := MySQLArchiveProfile{Archive: filepath.Join(dir, "archive"), LogDirectory: filepath.Join(dir, "logs"),
		DataDirectory: filepath.Join(dir, "data")}
	saveProfile := func(p MySQLArchiveProfile) {
		t.Helper()
		raw, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(profile, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	saveProfile(p)
	generation, err := p.statusGeneration(statusDirectory)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	const maxAge = 5 * time.Minute
	const maxBacklog = 3 * time.Minute
	status := mysqlArchiveStatus{Generation: generation}
	assertHealth := func(now time.Time, health, state string, pending int) MySQLArchiveHealth {
		t.Helper()
		if err := writeMySQLArchiveStatus(root, status); err != nil {
			t.Fatal(err)
		}
		report, err := ReadMySQLArchiveHealth(profile, statusDirectory, now, maxAge, maxBacklog)
		if err != nil || report.Health != health || report.State != state || report.PendingLogs != pending {
			t.Fatalf("health = %+v, %v; want %s / %s / %d", report, err, health, state, pending)
		}
		return report
	}
	backlog := MySQLArchiveReceipt{ActiveLog: "bin.000005", NextLog: "bin.000002"}
	status.record(backlog, nil, start, start.Add(time.Second))
	assertHealth(start.Add(time.Minute), "healthy", "backlog", 3)
	status.record(MySQLArchiveReceipt{}, errors.New("archive failed"), start.Add(time.Minute), start.Add(time.Minute))
	assertHealth(start.Add(time.Minute), "failed", "failed", 0)
	status.record(backlog, nil, start.Add(2*time.Minute), start.Add(2*time.Minute))
	if report := assertHealth(start.Add(maxBacklog), "lagging", "backlog", 3); !report.BacklogSince.Equal(start) {
		t.Fatal("a failed attempt reset the backlog age")
	}
	recovered := start.Add(4 * time.Minute)
	status.record(MySQLArchiveReceipt{CaughtUp: true}, nil, recovered, recovered)
	if report := assertHealth(recovered, "healthy", "caught_up", 0); !report.BacklogSince.IsZero() || !report.LastCaughtUpAt.Equal(recovered) {
		t.Fatal("successful catch-up did not clear the previous backlog")
	}
	assertHealth(recovered.Add(maxAge), "stale", "caught_up", 0)
	assertHealth(recovered.Add(-time.Second), "stale", "caught_up", 0)
	p.FirstLog = "bin.000018"
	saveProfile(p)
	if _, err := ReadMySQLArchiveHealth(profile, statusDirectory, recovered, maxAge, maxBacklog); !errors.Is(err, errMySQLArchiveStatus) {
		t.Fatalf("changed archive generation was accepted: %v", err)
	}
	if _, err := ArchiveMySQLBinlogsWithStatus(t.Context(), profile, statusDirectory); !errors.Is(err, errMySQLArchiveStatus) {
		t.Fatalf("changed archive generation could replace status: %v", err)
	}
	p.Archive = statusDirectory
	if _, err := p.statusGeneration(statusDirectory); !errors.Is(err, errMySQLArchiveStatus) {
		t.Fatalf("overlapping archive and status directories were accepted: %v", err)
	}
}
