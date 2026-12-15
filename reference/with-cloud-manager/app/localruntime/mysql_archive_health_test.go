package localruntime

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func TestCollectorReadsMySQLArchiveHealth(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	source := mysqlArchiveSource{Name: "orders", Profile: filepath.Join(dir, "archive.json"), StatusDirectory: filepath.Join(dir, "status")}
	if !validMySQLArchiveSources([]mysqlArchiveSource{source}) || validMySQLArchiveSources([]mysqlArchiveSource{source, source}) {
		t.Fatal("source validation did not enforce unique names and status directories")
	}
	config, err := json.Marshal(collectorConfig{TokenFile: filepath.Join(dir, "token"), MySQLArchiveSources: []mysqlArchiveSource{source}})
	if err != nil {
		t.Fatal(err)
	}
	configFile := filepath.Join(dir, "connector.json")
	if err := os.WriteFile(configFile, config, 0600); err != nil {
		t.Fatal(err)
	}
	loaded, err := readCollectorConfig(configFile)
	if err != nil {
		t.Fatal(err)
	}
	check := func(now time.Time, status, health string) {
		t.Helper()
		var items []Resource
		var err error
		if now.IsZero() {
			items, err = collectRuntime(t.Context(), loaded)
		} else {
			items, err = collectMySQLArchiveHealth(loaded.MySQLArchiveSources, now)
		}
		if err != nil || len(items) != 1 || !items[0].valid() {
			t.Fatalf("invalid collected resources: %+v %v", items, err)
		}
		report := items[0].MySQLArchive
		if report.Status != status || (health == "") != (report.Report == nil) ||
			report.Report != nil && report.Report.Health != health || report.MaxStatusAgeSeconds != 300 {
			t.Fatalf("unexpected archive health: %+v", report)
		}
	}
	p := delivery.MySQLArchiveProfile{Archive: filepath.Join(dir, "archive"), DataDirectory: filepath.Join(dir, "data"),
		LogDirectory: filepath.Join(dir, "logs")}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source.Profile, raw, 0600); err != nil {
		t.Fatal(err)
	}
	check(time.Time{}, "missing", "")
	if err := os.Mkdir(source.StatusDirectory, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := delivery.ArchiveMySQLBinlogsWithStatus(t.Context(), source.Profile, source.StatusDirectory); err == nil {
		t.Fatal("intentionally incomplete profile unexpectedly archived logs")
	}
	check(time.Time{}, "observed", "failed")
	check(time.Now().Add(time.Hour), "observed", "stale")
	items, err := collectRuntime(t.Context(), loaded)
	if err != nil || len(items) != 1 {
		t.Fatalf("could not serialize archive report: %v", err)
	}
	body, err := json.Marshal(items[0])
	if err != nil || strings.Contains(string(body), dir) || strings.Contains(string(body), "generation") {
		t.Fatalf("private archive configuration entered the resource report: %s %v", body, err)
	}
}
