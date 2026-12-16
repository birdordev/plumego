package delivery

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDatabaseLogReplayUsesExistingFile(t *testing.T) {
	t.Parallel()
	paths := t.TempDir()
	const name = "000000010000000000000001"
	data := []byte("complete log")
	src := filepath.Join(paths, "source")
	if err := os.WriteFile(src, data, 0600); err != nil {
		t.Fatal(err)
	}
	source, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := source.Close(); err != nil {
			t.Error(err)
		}
	})
	info, err := source.Stat()
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := root.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := root.WriteFile(name, data, 0600); err != nil {
		t.Fatal(err)
	}
	// 归档重试应直接确认已有日志，避免创建或校验一份临时副本。
	receipt, err := archiveDatabaseLogFile(t.Context(), root, name, source, info, func(*os.File) error {
		return errors.New("unexpected staging verification")
	})
	if err != nil || receipt.Created || receipt.Bytes != int64(len(data)) || receipt.SHA256 != sum(data) {
		t.Fatalf("invalid replay result: %+v %v", receipt, err)
	}
}

func TestFreezePostgresWALIgnoresOnlyPrivateStagingFiles(t *testing.T) {
	t.Parallel()
	archive := t.TempDir()
	const segment = "000000010000000000000001"
	if err := os.WriteFile(filepath.Join(archive, segment), []byte("stable archive"), 0600); err != nil {
		t.Fatal(err)
	}
	profile := PostgresPITRApprovalProfile{Restore: PostgresPITRProfile{WALArchive: archive, MaxBytes: 1024}}
	expected, err := profile.freezeWAL(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{databaseLogPending, ".db-log-" + strings.Repeat("A", 26)} {
		if err := os.WriteFile(filepath.Join(archive, name), []byte("partial"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	target := filepath.Join(t.TempDir(), "wal")
	actual, err := profile.freezeWAL(t.Context(), target)
	if err != nil || actual != expected {
		t.Fatalf("staging changed the approved WAL digest: %q %v", actual, err)
	}
	copied, err := os.ReadDir(target)
	if err != nil || len(copied) != 1 || copied[0].Name() != segment {
		t.Fatalf("staging was copied into the recovery target: %v %v", copied, err)
	}
	pending := filepath.Join(archive, databaseLogPending)
	if err := os.Remove(pending); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(segment, pending); err != nil {
		t.Fatal(err)
	}
	if _, err := profile.freezeWAL(t.Context(), ""); !errors.Is(err, errPostgresPITR) {
		t.Fatalf("staging symlink was accepted: %v", err)
	}
}
