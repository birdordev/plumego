//go:build linux || darwin

package delivery

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPostgresPITRFullSealDetectsContentChanges(t *testing.T) {
	t.Parallel()
	path := t.TempDir()
	for _, dir := range []string{"data/global", "data/base", "wal"} {
		if err := os.MkdirAll(filepath.Join(path, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	const relation, segment = "data/base/123", "wal/000000010000000000000001"
	for _, name := range []string{"data/global/pg_control", "data/backup_manifest", "data/postgresql.conf",
		"data/postgresql.auto.conf", "data/recovery.signal", "data/pg_hba.conf", relation, segment} {
		if err := os.WriteFile(filepath.Join(path, name), []byte("before"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := root.Close(); err != nil {
			t.Error(err)
		}
	})
	seal := func() string {
		t.Helper()
		sum, err := postgresPITRFullSeal(t.Context(), root, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		return sum
	}
	baseline := seal()
	for _, name := range []string{relation, segment} {
		fullPath := filepath.Join(path, name)
		info, err := root.Lstat(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, content := range []string{"alter!", "before"} {
			if err := root.WriteFile(name, []byte(content), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(fullPath, info.ModTime(), info.ModTime()); err != nil {
				t.Fatal(err)
			}
			if identical := seal() == baseline; identical != (content == "before") {
				t.Fatalf("unexpected seal for %s with content %q", name, content)
			}
		}
	}
	if err := root.Symlink("123", "data/base/456"); err != nil {
		t.Fatal(err)
	}
	if _, err := postgresPITRFullSeal(t.Context(), root, 1<<20); err == nil {
		t.Fatal("the digest accepted a symbolic link in the restored data")
	}
}
