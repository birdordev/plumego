//go:build linux || darwin

package delivery

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestPostgresWALArchiveBindsClusterAndReplaysWithoutOverwrite(t *testing.T) {
	root := t.TempDir()
	data, archive := filepath.Join(root, "data"), filepath.Join(root, "archive")
	for _, path := range []string{filepath.Join(data, "pg_wal", "archive_status"), archive} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	const identity = "7654321098765432100"
	control := filepath.Join(root, "pg_controldata")
	if err := os.WriteFile(control, []byte("#!/bin/sh\nprintf 'Database system identifier: "+identity+"\\nBytes per WAL segment: 1048576\\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(root, "archive.json")
	fixtureJSON(t, profile, PostgresArchiveProfile{DataDirectory: data, Archive: archive, ControlData: control, SystemID: identity})
	const name = "00000002.history"
	source := filepath.Join(data, "pg_wal", name)
	if err := os.WriteFile(source, []byte("valid history"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ArchivePostgresWAL(t.Context(), profile, name); !errors.Is(err, errPostgresArchive) {
		t.Fatalf("accepted a WAL file that PostgreSQL did not mark complete: %v", err)
	}
	if err := os.WriteFile(filepath.Join(data, "pg_wal", "archive_status", name+".ready"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, first := range []bool{true, false} {
		if !first {
			if err := os.WriteFile(filepath.Join(archive, databaseLogPending), []byte("interrupted write"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		archived, err := ArchivePostgresWAL(t.Context(), profile, name)
		if err != nil || archived.Created != first || archived.SHA256 != sum([]byte("valid history")) {
			t.Fatalf("unexpected archive receipt: %+v %v", archived, err)
		}
		if _, err := os.Lstat(filepath.Join(archive, databaseLogPending)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("staging file survived successful archive: %v", err)
		}
	}
	if err := os.WriteFile(source, []byte("other history"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ArchivePostgresWAL(t.Context(), profile, name); !errors.Is(err, errPostgresArchive) {
		t.Fatalf("different WAL contents were accepted as replay: %v", err)
	}
	if contents, err := os.ReadFile(filepath.Join(archive, name)); err != nil || string(contents) != "valid history" {
		t.Fatalf("archived history changed: %v", err)
	}
	if err := verifyPostgresArchiveIdentity(archive, []byte(`{"System-Identifier":`+identity+`}`)); err != nil {
		t.Fatal(err)
	}
	if err := verifyPostgresArchiveIdentity(archive, []byte(`{"System-Identifier":123}`)); !errors.Is(err, errPostgresArchive) {
		t.Fatalf("manifest from another cluster was accepted: %v", err)
	}
}
