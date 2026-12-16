//go:build linux || darwin

package localruntime

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCollectorReportsPostgresWALHealthAndPartialFailure(t *testing.T) {
	dir := t.TempDir()
	archive, data := filepath.Join(dir, "archive"), filepath.Join(dir, "data")
	if err := os.Mkdir(archive, 0700); err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(dir, "archive.json")
	write := func(path string, content []byte, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(path, content, mode); err != nil {
			t.Fatal(err)
		}
	}
	encode := func(value any) []byte {
		t.Helper()
		body, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return body
	}
	const systemID = "7654321098765432100"
	write(profile, encode(map[string]string{"data_directory": data, "archive": archive, "system_identifier": systemID}), 0600)
	psql := filepath.Join(dir, "psql")
	write(psql, []byte("#!/bin/sh\ncat <<'JSON'\n"+`{"enabled":false,"data_directory":`+
		string(encode(data))+`,"system_id":"`+systemID+`","segment_bytes":1048576,"pending_files":0}`+"\nJSON\n"), 0700)
	cfg := collectorConfig{TokenFile: filepath.Join(dir, "token"), PostgresWALSources: []postgresWALSource{
		{Name: "orders", Profile: profile, PSQL: psql, Socket: dir},
		{Name: "missing", Profile: profile + ".missing", PSQL: psql, Socket: dir},
	}}
	configPath := filepath.Join(dir, "connector.json")
	write(configPath, encode(cfg), 0600)
	loaded, err := readCollectorConfig(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if validPostgresWALSources(append(loaded.PostgresWALSources, loaded.PostgresWALSources[0])) {
		t.Fatal("duplicate archive accepted")
	}
	items, err := collectRuntime(t.Context(), loaded)
	if err == nil || len(items) != 2 || items[0].PostgresWAL.Status != "unavailable" ||
		items[1].PostgresWAL.Report == nil || items[1].PostgresWAL.Report.State != "disabled" ||
		items[1].PostgresWAL.MaxBacklogAgeSeconds != 300 {
		t.Fatalf("unexpected partial report: %+v, %v", items, err)
	}
	wire := string(encode(items))
	if strings.Contains(wire, dir) || strings.Contains(wire, systemID) {
		t.Fatalf("private collector details included: %s", wire)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	items, err = collectPostgresWALHealth(ctx, loaded.PostgresWALSources[:1])
	if err == nil || items[0].PostgresWAL.Status != "unavailable" {
		t.Fatalf("canceled probe was reported as available: %+v, %v", items, err)
	}
}

func TestLiveCollectorReadsPostgresWAL(t *testing.T) {
	profile := os.Getenv("PLUMEGO_POSTGRES_WAL_TEST_PROFILE")
	bin := os.Getenv("PLUMEGO_POSTGRES_TEST_BIN")
	socket := os.Getenv("PLUMEGO_POSTGRES_WAL_TEST_SOCKET")
	if profile == "" || bin == "" || socket == "" {
		t.Skip("a local PostgreSQL instance with archiving disabled is required")
	}
	cfg := collectorConfig{PostgresWALSources: []postgresWALSource{
		{Name: "live", Profile: profile, PSQL: filepath.Join(bin, "psql"), Socket: socket},
	}}
	items, err := collectRuntime(t.Context(), cfg)
	if err != nil || len(items) != 1 || items[0].State != "stopped" || items[0].PostgresWAL.Report == nil ||
		items[0].PostgresWAL.Report.State != "disabled" {
		t.Fatalf("live collector returned %+v, %v", items, err)
	}
}
