package kvengine

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Captured from 9a087d80c. Do not regenerate these with the serializer under test.
func TestV1UpgradeAndReopen(t *testing.T) {
	for _, fixture := range []struct{ name, snapshot, wal string }{
		{"snapshot.json", "eyJjcmVhdGVkIjoiMjAyNi0xMi0yOFQxNTozNzo0OC45MzU5ODErMDg6MDAiLCJmb3JtYXQiOiJqc29uIiwibWFnaWMiOjEyNjM5NDg2MjgsInZlcnNpb24iOjF9Cnsia2V5IjoiayIsInZhbHVlIjoiYjJ4ayIsImV4cGlyZV9hdCI6IjAwMDEtMDEtMDFUMDA6MDA6MDBaIiwic2l6ZSI6NjgsInZlcnNpb24iOjF9Cg==", "eyJvcCI6MSwia2V5IjoieCIsInZhbHVlIjoiZDJGcyIsImV4cGlyZV9hdCI6IjAwMDEtMDEtMDFUMDA6MDA6MDBaIiwidmVyc2lvbiI6MiwiY3JjIjoyNzA2NDA4MDZ9Cg=="},
		{"snapshot.bin", "S1ZTVAAAAAEY9VrOdCHbwAAAAAFrAAAAA29sZAAAAAAAAAAAAAAAAAAAAAEAAAAAAAAARA==", "V0FMRQEAAAABeAAAAAN3YWwAAAAAAAAAAAAAAAAAAAACECGmpg=="},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			opts := Options{DataDir: t.TempDir()}
			for name, encoded := range map[string]string{fixture.name: fixture.snapshot, "store.wal": fixture.wal} {
				data, err := base64.StdEncoding.DecodeString(encoded)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(opts.DataDir, name), data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			db := openFaultStore(t, opts)
			if db.version != 2 {
				t.Fatalf("recovered version %d", db.version)
			}
			if err := db.Snapshot(); err != nil {
				t.Fatal(err)
			}
			if err := db.Set("more", []byte("new"), 0); err != nil {
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			opts.ReadOnly = true
			db = openFaultStore(t, opts)
			for key, want := range map[string]string{"k": "old", "x": "wal", "more": "new"} {
				if v, err := db.Get(key); err != nil || string(v) != want {
					t.Fatalf("%s: %q, %v", key, v, err)
				}
			}
		})
	}
}

func TestCheckpointRejectsCorruptionBeforeWALMutation(t *testing.T) {
	for _, name := range []string{"changed", "record boundary", "metadata", "metadata CRC", "missing snapshot", "missing WAL", "ambiguous"} {
		t.Run(name, func(t *testing.T) {
			opts := Options{DataDir: t.TempDir()}
			db := openFaultStore(t, opts)
			if err := db.Set("key", []byte("value"), 0); err != nil {
				t.Fatal(err)
			}
			if err := db.Snapshot(); err != nil {
				t.Fatal(err)
			}
			if err := db.Set("tail", nil, 0); err != nil {
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			snapshot := filepath.Join(opts.DataDir, "snapshot.bin")
			wal := filepath.Join(opts.DataDir, "store.wal")
			log := readStoreFile(t, wal)
			var err error
			switch name {
			case "changed":
				data := readStoreFile(t, snapshot)
				data[bytes.Index(data, []byte("value"))] ^= 1
				err = os.WriteFile(snapshot, data, 0600)
			case "record boundary":
				err = os.Truncate(snapshot, 16)
			case "metadata":
				err = os.Truncate(filepath.Join(opts.DataDir, "snapshot.meta"), checkpointSize-1)
			case "metadata CRC":
				path := filepath.Join(opts.DataDir, "snapshot.meta")
				data := readStoreFile(t, path)
				data[checkpointSize-1] ^= 1
				err = os.WriteFile(path, data, 0600)
			case "missing snapshot":
				err = os.Remove(snapshot)
			case "missing WAL":
				err = os.Remove(wal)
			case "ambiguous":
				err = os.WriteFile(filepath.Join(opts.DataDir, "snapshot.json"), nil, 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			if got, err := NewKVStore(opts); !errors.Is(err, ErrInvalidEntry) || got != nil {
				t.Fatalf("corruption accepted: %v", err)
			}
			if name == "missing WAL" {
				if _, err := os.Stat(wal); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("WAL recreated")
				}
			} else if !bytes.Equal(readStoreFile(t, wal), log) {
				t.Fatal("WAL changed on failed recovery")
			}
		})
	}
}

func readStoreFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

type exitAtRotation struct {
	walStorage
	after bool
}

func (f exitAtRotation) Truncate(n int64) error {
	if f.after {
		if err := f.walStorage.Truncate(n); err != nil {
			return err
		}
		if err := f.Sync(); err != nil {
			return err
		}
	}
	os.Exit(17)
	return nil
}

func TestCheckpointProcessExit(t *testing.T) {
	if phase := os.Getenv("PLUMEGO_KV_EXIT_PHASE"); phase != "" {
		if _, err := os.Stat(".test-crash-dir"); err != nil {
			t.Fatal("missing isolated child directory")
		}
		runCrashWriter(t, phase)
		t.Fatal("child did not exit at the selected phase")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, phase := range []string{"wal", "first-prepared", "prepared", "published", "truncated", "committed"} {
		t.Run(phase, func(t *testing.T) {
			dir := t.TempDir()
			cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestCheckpointProcessExit$")
			if err := os.WriteFile(filepath.Join(dir, ".test-crash-dir"), nil, 0600); err != nil {
				t.Fatal(err)
			}
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "PLUMEGO_KV_EXIT_PHASE="+phase)
			output, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 17 {
				t.Fatalf("child: %v: %s", err, output)
			}
			verifyCrashRecovery(t, dir, phase)
		})
	}
}

func verifyCrashRecovery(t *testing.T, dir, phase string) {
	t.Helper()
	wal := filepath.Join(dir, "store.wal")
	before := readStoreFile(t, wal)
	opts := Options{DataDir: dir, ReadOnly: true, EnableCompression: true}
	for _, readOnly := range []bool{true, false} {
		opts.ReadOnly = readOnly
		db := openFaultStore(t, opts)
		if !db.Exists("keep") || !db.Exists("last") || db.Exists("old") {
			t.Fatalf("unexpected keys at %s", phase)
		}
		if (phase == "published" || phase == "truncated" || phase == "committed") && db.Exists("victim") {
			t.Fatal("covered WAL resurrected an evicted key")
		}
		if readOnly && !bytes.Equal(readStoreFile(t, wal), before) {
			t.Fatal("read-only recovery mutated the log")
		}
		if !readOnly {
			if err := db.Set("after", nil, 0); err != nil {
				t.Fatal(err)
			}
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if !openFaultStore(t, opts).Exists("after") {
		t.Fatal("recovery skipped a subsequent write")
	}
}

func runCrashWriter(t *testing.T, phase string) {
	db := openFaultStore(t, Options{DataDir: ".", ShardCount: 1, MaxEntries: 2, SerializerFormat: FormatJSON, EnableCompression: true})
	if phase != "first-prepared" {
		if err := db.Set("old", nil, 0); err != nil {
			t.Fatal(err)
		}
		if err := db.Snapshot(); err != nil {
			t.Fatal(err)
		}
		if err := db.Delete("old"); err != nil {
			t.Fatal(err)
		}
	}
	for _, key := range []string{"victim", "keep", "last"} {
		if err := db.Set(key, nil, 0); err != nil {
			t.Fatal(err)
		}
	}
	switch phase {
	case "wal":
		os.Exit(17)
	case "first-prepared", "prepared":
		if err := (checkpoint{current: db.snapshotHash, pending: sha256.Sum256([]byte("next"))}).publish("."); err != nil {
			t.Fatal(err)
		}
		os.Exit(17)
	case "published", "truncated":
		db.walFile = exitAtRotation{db.walFile, phase == "truncated"}
	}
	if err := db.Snapshot(); err != nil {
		t.Fatal(err)
	}
	if phase == "committed" {
		os.Exit(17)
	}
}
