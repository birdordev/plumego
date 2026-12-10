package delivery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestWorkspaceReaderRejectsNestedMounts(t *testing.T) {
	fixture := newBatchWorkspaceFixture(t)
	fixture.put(t, "local.txt", "local")
	fixture.put(t, "mounted.txt", "")
	mounted := filepath.Join(fixture.root, "isolated")
	if err := os.Mkdir(mounted, 0700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Chmod(outside, 0700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(outside, "remote.txt")
	if err := os.WriteFile(source, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	bindWorkspaceFixture(t, outside, mounted)
	bindWorkspaceFixture(t, source, filepath.Join(fixture.root, "mounted.txt"))

	reader, err := OpenWorkspaceReader(fixture.profile)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()
	page, err := reader.List(t.Context(), ".", "")
	if err != nil || len(page.Items) != 1 || page.Items[0].Name != "local.txt" {
		t.Fatalf("mount information reached the browser listing: %+v %v", page, err)
	}
	if _, err := reader.List(t.Context(), "isolated", ""); !errors.Is(err, errWorkspaceMountBoundary) {
		t.Fatalf("listing an isolated directory returned %v", err)
	}
	for _, path := range []string{"isolated/remote.txt", "mounted.txt"} {
		if _, err := reader.ReadText(path); !errors.Is(err, errWorkspaceMountBoundary) {
			t.Fatalf("reading a mounted file returned %v", err)
		}
		if _, err := reader.ReadRange(t.Context(), path, 0, ""); !errors.Is(err, errWorkspaceMountBoundary) {
			t.Fatalf("downloading a mounted file returned %v", err)
		}
		authorized := false
		_, dispatched, err := reader.EditText(t.Context(), path, sum([]byte("outside")), []byte("changed"), func(context.Context) error {
			authorized = true
			return nil
		})
		if !errors.Is(err, errWorkspaceMountBoundary) || dispatched || authorized {
			t.Fatalf("editing a mounted file crossed the boundary: dispatched=%t authorized=%t err=%v", dispatched, authorized, err)
		}
	}
	body, err := os.ReadFile(source)
	if err != nil || string(body) != "outside" {
		t.Fatalf("source behind mount was changed: %v", err)
	}
	if local, err := reader.ReadText("local.txt"); err != nil || local.Text != "local" {
		t.Fatalf("same-mount file became unavailable: %+v %v", local, err)
	}
	legacy, err := ListWorkspace(t.Context(), fixture.profile, ".", "")
	if err != nil || len(legacy.Items) != 3 {
		t.Fatalf("site-local listing changed: %+v %v", legacy, err)
	}

	profile := filepath.Join(t.TempDir(), "mounted-workspace.json")
	fixtureJSON(t, profile, FileWorkspace{Root: mounted})
	mountedReader, err := OpenWorkspaceReader(profile)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = mountedReader.Close() }()
	if local, err := mountedReader.ReadText("remote.txt"); err != nil || local.Text != "outside" {
		t.Fatalf("explicitly registered mount could not be used: %+v %v", local, err)
	}
}

func bindWorkspaceFixture(t *testing.T, source, target string) {
	t.Helper()
	if err := syscall.Mount(source, target, "", syscall.MS_BIND, ""); err != nil {
		if (errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.ENOSYS)) && os.Getenv("PLUMEGO_WORKSPACE_MOUNT_TEST") == "" {
			t.Skipf("bind mount fixture unavailable: %v", err)
		}
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := syscall.Unmount(target, 0); err != nil {
			t.Errorf("unmount fixture: %v", err)
		}
	})
}
