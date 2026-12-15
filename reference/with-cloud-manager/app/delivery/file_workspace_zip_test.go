//go:build linux || darwin

package delivery

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkspaceArchiveRoundTripAndReconcile(t *testing.T) {
	for _, target := range []string{"site.zip", "site.tar.gz", "site.tgz"} {
		t.Run(target, func(t *testing.T) { testWorkspaceArchiveRoundTrip(t, target) })
	}
}

func testWorkspaceArchiveRoundTrip(t *testing.T, target string) {
	t.Helper()
	root, reader := workspaceArchiveFixture(t)
	first := workspaceArchiveFile(t, root, "html/index.html", []byte("first"))
	second := workspaceArchiveFile(t, root, "readme.txt", []byte("second"))
	plan := WorkspaceArchive{ID: "archive", Action: "archive", Target: target, Files: []WorkspaceArchiveFile{first, second}}
	deny := func(context.Context) error { return os.ErrPermission }
	allow := func(context.Context) error { return nil }
	if changed, err := reader.PublishArchive(t.Context(), plan, deny); changed || !errors.Is(err, os.ErrPermission) {
		t.Fatalf("denied publication: %t %v", changed, err)
	}
	if _, err := os.Lstat(filepath.Join(root, plan.Target)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("denied archive left a visible destination")
	}
	if changed, err := reader.PublishArchive(t.Context(), plan, allow); !changed || err != nil {
		t.Fatalf("archive publication: %t %v", changed, err)
	}
	if changed, err := reader.PublishArchive(t.Context(), plan, allow); changed || !errors.Is(err, errWorkspaceCopyConflict) {
		t.Fatalf("existing archive was not protected: %t %v", changed, err)
	}
	archiveDigest, err := reader.FileDigest(t.Context(), plan.Target)
	if err != nil {
		t.Fatal(err)
	}
	unzip := WorkspaceArchive{ID: "unzip", Action: "extract", Target: "restored", Files: []WorkspaceArchiveFile{{Path: plan.Target, SHA256: archiveDigest}}}
	if changed, err := reader.PublishArchive(t.Context(), unzip, allow); !changed || err != nil {
		t.Fatalf("extract publication: %t %v", changed, err)
	}
	for name, expected := range map[string]string{first.Path: "first", second.Path: "second"} {
		got, err := os.ReadFile(filepath.Join(root, unzip.Target, name))
		if err != nil || string(got) != expected {
			t.Fatalf("extract %s: %q %v", name, got, err)
		}
	}
	if ok, err := reader.ObserveArchive(t.Context(), unzip); !ok || err != nil {
		t.Fatalf("reconcile complete tree: %v %v", ok, err)
	}
	if err := os.WriteFile(filepath.Join(root, unzip.Target, second.Path), []byte("edited"), 0600); err != nil {
		t.Fatal(err)
	}
	if ok, err := reader.ObserveArchive(t.Context(), unzip); ok || !errors.Is(err, errWorkspaceCopyConflict) {
		t.Fatalf("changed tree reconciled: %v %v", ok, err)
	}
}

func TestWorkspaceArchiveRejectsUnsafeEntriesBeforeAuthorization(t *testing.T) {
	for _, item := range []struct {
		name    string
		entries []*zip.FileHeader
	}{
		{"parent path", []*zip.FileHeader{{Name: "../outside"}}},
		{"reserved path", []*zip.FileHeader{{Name: ".plumego-workspace-archives/receipt.json"}}},
		{"duplicates", []*zip.FileHeader{{Name: "same"}, {Name: "same"}}},
		{"file-directory conflict", []*zip.FileHeader{{Name: "name"}, {Name: "name/child"}}},
		{"symlink", []*zip.FileHeader{{Name: "symlink"}}},
	} {
		t.Run(item.name, func(t *testing.T) {
			root, reader := workspaceArchiveFixture(t)
			if item.name == "symlink" {
				item.entries[0].SetMode(os.ModeSymlink | 0600)
			}
			var body bytes.Buffer
			writer := zip.NewWriter(&body)
			for _, header := range item.entries {
				entry, err := writer.CreateHeader(header)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := entry.Write([]byte("test")); err != nil {
					t.Fatal(err)
				}
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			payload := workspaceArchiveFile(t, root, "input.zip", body.Bytes())
			plan := WorkspaceArchive{ID: "unzip", Action: "extract", Target: "result", Files: []WorkspaceArchiveFile{payload}}
			if changed, err := reader.PublishArchive(t.Context(), plan, func(context.Context) error {
				t.Error("invalid ZIP reached the authorization gate")
				return nil
			}); changed || err == nil {
				t.Fatalf("unsafe archive accepted: %t %v", changed, err)
			}
			if _, err := os.Lstat(filepath.Join(root, "result")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("invalid archive left a destination")
			}
		})
	}
}

func workspaceArchiveFixture(t *testing.T) (string, *WorkspaceReader) {
	t.Helper()
	dir := t.TempDir()
	root := filepath.Join(dir, "workspace")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(dir, "profile.json")
	fixtureJSON(t, profile, FileWorkspace{Root: root})
	reader, err := OpenWorkspaceReader(profile)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reader.Close() })
	return root, reader
}

func workspaceArchiveFile(t *testing.T, root, name string, body []byte) WorkspaceArchiveFile {
	t.Helper()
	filename := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(filename), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filename, body, 0600); err != nil {
		t.Fatal(err)
	}
	return WorkspaceArchiveFile{Path: name, SHA256: sum(body)}
}
