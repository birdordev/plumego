package delivery

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPVCProfilePermitsConfinedProjection(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	projected := filepath.Join(dir, "..data")
	if err := os.Mkdir(projected, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{filepath.Join(projected, "profile.json"), filepath.Join(outside, "profile.json")} {
		if err := os.WriteFile(name, []byte(`{"name":"fixture"}`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	insidePath := filepath.Join(dir, "profile.json")
	if err := os.Symlink(filepath.Join("..data", "profile.json"), insidePath); err != nil {
		t.Skipf("symbolic link unsupported: %v", err)
	}
	var profile PVCFileProfile
	if err := readPVCFileProfile(insidePath, &profile); err != nil || profile.Name != "fixture" {
		t.Fatalf("projected profile: %s %v", profile.Name, err)
	}
	outsidePath := filepath.Join(dir, "outside.json")
	if err := os.Symlink(filepath.Join(outside, "profile.json"), outsidePath); err != nil {
		t.Fatal(err)
	}
	if err := readPVCFileProfile(outsidePath, &profile); err == nil {
		t.Fatal("profile followed a link outside its directory")
	}
}
