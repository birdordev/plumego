//go:build linux || darwin

package delivery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkspaceRecycleApprovalAndReplay(t *testing.T) {
	fixture := newBatchWorkspaceFixture(t)
	const file = "site.bin"
	fixture.put(t, file, "approved")
	reader, err := OpenWorkspaceReader(fixture.profile)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()
	digest, err := reader.FileDigest(t.Context(), file)
	if err != nil || digest != sum([]byte("approved")) {
		t.Fatalf("observe revision: %q %v", digest, err)
	}
	item := WorkspaceBatchItem{Target: file, TrashID: strings.Repeat("a", 32), SHA256: digest}
	plan := WorkspaceBatchPlan{Action: "trash", Items: []WorkspaceBatchItem{item}}
	approval := func(context.Context) error { return errors.New("approval expired") }
	if got, dispatch := reader.Recycle(t.Context(), plan, approval); got != "" || dispatch {
		t.Fatalf("denied operation was dispatched: %q %t", got, dispatch)
	}
	if _, err := os.Lstat(filepath.Join(fixture.root, workspaceTrash)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("denied operation wrote to the disk")
	}
	approval = func(context.Context) error { return nil }
	if got, dispatch := reader.Recycle(t.Context(), plan, approval); got != "trashed" || !dispatch {
		t.Fatalf("approved operation failed: %q %t", got, dispatch)
	}
	if got, dispatch := reader.Recycle(t.Context(), plan, nil); got != "trashed" || dispatch {
		t.Fatalf("lost reply could not be reconciled: %q %t", got, dispatch)
	}
	plan.Action = "restore"
	fixture.put(t, file, "new file")
	if got, dispatch := reader.Recycle(t.Context(), plan, approval); got != "" || dispatch {
		t.Fatalf("restore overwrote a different version: %q %t", got, dispatch)
	}
	if err := os.Remove(filepath.Join(fixture.root, file)); err != nil {
		t.Fatal(err)
	}
	if got, dispatch := reader.Recycle(t.Context(), plan, approval); got != "restored" || !dispatch {
		t.Fatalf("restore failed: %q %t", got, dispatch)
	}
	if got, dispatch := reader.Recycle(t.Context(), plan, nil); got != "restored" || dispatch {
		t.Fatalf("restore replay failed: %q %t", got, dispatch)
	}
}
