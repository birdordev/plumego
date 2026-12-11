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
