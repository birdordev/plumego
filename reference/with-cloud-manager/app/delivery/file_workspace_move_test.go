//go:build linux || darwin

package delivery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkspaceMovePreservesBothEntriesOnLeaseLoss(t *testing.T) {
	root := filepath.Join(t.TempDir(), "workspace")
	if err := os.MkdirAll(filepath.Join(root, "destination"), 0700); err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(filepath.Dir(root), "workspace.json")
	fixtureJSON(t, profile, FileWorkspace{Root: root})
	const contents = "file remains recoverable"
	item := WorkspaceMove{ID: "move-observation", Source: "original.txt", Target: "destination/new.txt", SHA256: sum([]byte(contents))}
	source, target := filepath.Join(root, item.Source), filepath.Join(root, item.Target)
	if err := os.WriteFile(source, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	reader, err := OpenWorkspaceReader(profile)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()
	gateCalls := 0
	denied := errors.New("operation lease lost")
	changed, err := reader.PublishMove(t.Context(), item, func(context.Context) error {
		gateCalls++
		if gateCalls == 2 {
			return denied
		}
		return nil
	})
	if !changed || !errors.Is(err, denied) || gateCalls != 2 {
		t.Fatalf("partial move did not preserve its precondition error: %t %v", changed, err)
	}
	left, leftErr := os.Lstat(source)
	right, rightErr := os.Lstat(target)
	if leftErr != nil || rightErr != nil || !os.SameFile(left, right) {
		t.Fatalf("lease loss removed one copy: %v %v", leftErr, rightErr)
	}
	if moved, err := reader.ObserveMove(t.Context(), item); moved || err != nil {
		t.Fatalf("unfinished move verified as final: %t %v", moved, err)
	}
	if err := os.Remove(source); err != nil {
		t.Fatal(err)
	}
	if moved, err := reader.ObserveMove(t.Context(), item); !moved || err != nil {
		t.Fatalf("completed move did not reconcile: %t %v", moved, err)
	}
	replacement := filepath.Join(root, "replacement.txt")
	if err := os.WriteFile(replacement, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, target); err != nil {
		t.Fatal(err)
	}
	if moved, err := reader.ObserveMove(t.Context(), item); moved || !errors.Is(err, errWorkspaceCopyConflict) {
		t.Fatalf("substituted file verified as the original move: %t %v", moved, err)
	}
}

func TestWorkspaceTransferBindsLargeFileSize(t *testing.T) {
	root := filepath.Join(t.TempDir(), "workspace")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(filepath.Dir(root), "workspace.json")
	fixtureJSON(t, profile, FileWorkspace{Root: root})
	path := filepath.Join(root, "original.bin")
	if err := os.WriteFile(path, []byte("transfer"), 0600); err != nil {
		t.Fatal(err)
	}
	const size = WorkspaceDownloadLimit + 1
	if err := os.Truncate(path, size); err != nil {
		t.Fatal(err)
	}
	reader, err := OpenWorkspaceReader(profile)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := reader.Close(); err != nil {
			t.Error(err)
		}
	})
	digest, actual, err := reader.TransferDigest(t.Context(), "original.bin")
	if err != nil || actual != size {
		t.Fatalf("large transfer preflight: %d %v", actual, err)
	}
	if _, err := reader.FileDigest(t.Context(), "original.bin"); err == nil {
		t.Fatal("small-file digest unexpectedly accepted a large source")
	}
	approve := func(context.Context) error { return nil }
	disallow := func(context.Context) error {
		t.Error("write authorization requested for an invalid size")
		return errors.New("unexpected authorization")
	}
	for _, declared := range []int64{0, size + 1} {
		if published, err := reader.PublishCopy(t.Context(), "original.bin", "copy.bin", digest, declared, disallow); published || err == nil {
			t.Fatalf("copy accepted invalid size %d: %t %v", declared, published, err)
		}
	}
	if published, err := reader.PublishCopy(t.Context(), "original.bin", "copy.bin", digest, size, approve); !published || err != nil {
		t.Fatalf("large copy: %t %v", published, err)
	}
	if err := reader.VerifyUpload(t.Context(), "copy.bin", digest, size); err != nil {
		t.Fatal(err)
	}
	move := WorkspaceMove{ID: "large-move", Source: "original.bin", Target: "moved.bin", SHA256: digest, Size: size + 1}
	if changed, err := reader.PublishMove(t.Context(), move, disallow); changed || err == nil {
		t.Fatalf("move accepted invalid size: %t %v", changed, err)
	}
	move.Size = size
	if changed, err := reader.PublishMove(t.Context(), move, approve); !changed || err != nil {
		t.Fatalf("large move: %t %v", changed, err)
	}
	if observed, err := reader.ObserveMove(t.Context(), move); !observed || err != nil {
		t.Fatalf("large move readback: %t %v", observed, err)
	}
	if err := os.Truncate(filepath.Join(root, move.Target), WorkspaceTransferLimit); err != nil {
		t.Fatal(err)
	}
	if _, size, err := reader.TransferDigest(t.Context(), move.Target); size != WorkspaceTransferLimit || err != nil {
		t.Fatalf("transfer preflight at the size limit: %d %v", size, err)
	}
	if err := os.Truncate(filepath.Join(root, move.Target), WorkspaceTransferLimit+1); err != nil {
		t.Fatal(err)
	}
	if _, _, err := reader.TransferDigest(t.Context(), move.Target); err == nil {
		t.Fatal("transfer preflight accepted a source above the limit")
	}
}
