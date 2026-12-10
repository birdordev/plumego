//go:build linux || darwin

package delivery

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPostgresPITRRejectsLinksAndActiveDataDirectories(t *testing.T) {
	for _, fixture := range []string{"symlink", "postmaster.pid", "standby.signal"} {
		t.Run(fixture, func(t *testing.T) {
			source, target := t.TempDir(), t.TempDir()
			if fixture == "symlink" {
				if err := os.Symlink(target, filepath.Join(source, "pg_wal")); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(filepath.Join(source, fixture), nil, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := copyPostgresBase(t.Context(), source, target, 1024); err == nil {
				t.Fatal("unsafe physical source was accepted")
			}
		})
	}
}

func TestPostgresPITRBaseCopyEnforcesSize(t *testing.T) {
	source, target := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "PG_VERSION"), []byte("17\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := copyPostgresBase(t.Context(), source, target, 2); err == nil {
		t.Fatal("oversized physical source was accepted")
	}
	n, err := copyPostgresBase(t.Context(), source, target, 3)
	if err != nil || n != 3 {
		t.Fatalf("bounded copy: %d %v", n, err)
	}
}
