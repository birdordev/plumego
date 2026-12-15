package delivery

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestProjectDataSeedRejectsChangedPayload(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("seeding requires a root-owned restore bundle")
	}
	parent := t.TempDir()
	for _, name := range []string{"bundle", "bundle/data", "target"} {
		if err := os.Mkdir(filepath.Join(parent, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	datum := filepath.Join(parent, "bundle", "data", "record")
	if err := os.WriteFile(datum, []byte("first"), 0600); err != nil {
		t.Fatal(err)
	}
	open := func(dir string) *os.Root {
		t.Helper()
		root, err := os.OpenRoot(filepath.Join(parent, dir))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := root.Close(); err != nil {
				t.Error(err)
			}
		})
		return root
	}
	bundle, target := open("bundle"), open("target")
	tree, err := projectRestoreTree(t.Context(), bundle, false)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(datum)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(datum, []byte("later"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(datum, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := copyProjectSeed(t.Context(), bundle, target, tree); !errors.Is(err, ErrProjectReleaseIneligible) {
		t.Fatalf("a same-size change after preflight passed the copy verification: %v", err)
	}
}
