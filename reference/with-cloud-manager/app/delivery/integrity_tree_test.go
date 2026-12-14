//go:build linux || darwin

package delivery

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestSiteIntegrityDirectoryDrift(t *testing.T) {
	root, profile := integrityTreeFixture(t, IntegrityProfile{Directories: []string{"public"}, Paths: []string{"config"}})
	baseline, err := CaptureSiteIntegrity(t.Context(), profile)
	if err != nil || len(baseline.Trees) != 1 || len(baseline.Trees[0].Entries) != 5 {
		t.Fatalf("capture: %+v, %v", baseline, err)
	}
	if differences, err := CheckSiteIntegrity(t.Context(), profile); err != nil || len(differences) != 0 {
		t.Fatalf("clean directory: %+v, %v", differences, err)
	}

	change := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	change("public/.htaccess", "new")
	change("public/content/same-size", "swap")
	change("public/new", "added")
	change("unrelated", "ignored")
	if err := os.Chmod(filepath.Join(root, "public", "content"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "public", "gone")); err != nil {
		t.Fatal(err)
	}
	differences, err := CheckSiteIntegrity(t.Context(), profile)
	want := []IntegrityDifference{{"public/.htaccess", "changed"}, {"public/content", "changed"},
		{"public/content/same-size", "changed"}, {"public/gone", "missing"}, {"public/new", "added"}}
	if err == nil || !slices.Equal(differences, want) {
		t.Fatalf("directory drift: %+v, %v", differences, err)
	}

	if err := os.RemoveAll(filepath.Join(root, "public")); err != nil {
		t.Fatal(err)
	}
	differences, err = CheckSiteIntegrity(t.Context(), profile)
	if err == nil || !slices.Equal(differences, []IntegrityDifference{{"public", "missing"}}) {
		t.Fatalf("missing directory: %+v, %v", differences, err)
	}
}

func TestSiteIntegrityRejectsSymlinksAndOverlap(t *testing.T) {
	root, profile := integrityTreeFixture(t, IntegrityProfile{Directories: []string{"public"}})
	if _, err := CaptureSiteIntegrity(t.Context(), profile); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "config"), filepath.Join(root, "public", "link")); err != nil {
		t.Fatal(err)
	}
	differences, err := CheckSiteIntegrity(t.Context(), profile)
	if err == nil || !slices.Equal(differences, []IntegrityDifference{{"public", "unverified"}}) {
		t.Fatalf("symbolic link: %+v, %v", differences, err)
	}

	_, overlapping := integrityTreeFixture(t, IntegrityProfile{Directories: []string{"public", "public/content"}})
	if _, err := CaptureSiteIntegrity(t.Context(), overlapping); err == nil {
		t.Fatal("overlapping scopes were accepted")
	}
}

func TestSiteIntegrityLegacyExplicitPath(t *testing.T) {
	root, profile := integrityTreeFixture(t, IntegrityProfile{Paths: []string{"config"}})
	value, err := CaptureSiteIntegrity(t.Context(), profile)
	if err != nil || len(value.Files) != 1 || len(value.Trees) != 0 {
		t.Fatalf("legacy capture: %+v, %v", value, err)
	}
	if err := os.WriteFile(filepath.Join(root, "public", "new"), []byte("outside scope"), 0600); err != nil {
		t.Fatal(err)
	}
	if differences, err := CheckSiteIntegrity(t.Context(), profile); err != nil || len(differences) != 0 {
		t.Fatalf("legacy check changed scope: %+v, %v", differences, err)
	}
}

func integrityTreeFixture(t *testing.T, policy IntegrityProfile) (string, string) {
	t.Helper()
	dir := t.TempDir()
	root, state := filepath.Join(dir, "site"), filepath.Join(dir, "state")
	for _, path := range []string{root, state, filepath.Join(root, "public"), filepath.Join(root, "public", "content")} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"config", "public/.htaccess", "public/gone", "public/content/same-size"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("base"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	policy.Root, policy.Baseline = root, filepath.Join(state, "baseline.json")
	profile := filepath.Join(state, "profile.json")
	writeRepositoryFixtureJSON(t, profile, policy)
	return root, profile
}
