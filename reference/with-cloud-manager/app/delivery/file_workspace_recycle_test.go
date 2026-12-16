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
	denied := errors.New("approval expired")
	approval := func(context.Context) error { return denied }
	if got, dispatch, err := reader.Recycle(t.Context(), plan, 0, approval); got != "" || dispatch || !errors.Is(err, denied) {
		t.Fatalf("denied operation was dispatched: %q %t %v", got, dispatch, err)
	}
	if _, err := os.Lstat(filepath.Join(fixture.root, workspaceTrash)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("denied operation wrote to the disk")
	}
	approval = func(context.Context) error { return nil }
	if got, dispatch, err := reader.Recycle(t.Context(), plan, 0, approval); got != "trashed" || !dispatch || err != nil {
		t.Fatalf("approved operation failed: %q %t %v", got, dispatch, err)
	}
	if got, dispatch, err := reader.Recycle(t.Context(), plan, 0, nil); got != "trashed" || dispatch || err != nil {
		t.Fatalf("lost reply could not be reconciled: %q %t %v", got, dispatch, err)
	}
	plan.Action = "restore"
	fixture.put(t, file, "new file")
	if got, dispatch, err := reader.Recycle(t.Context(), plan, 0, approval); got != "" || dispatch || !errors.Is(err, errWorkspaceCopyConflict) {
		t.Fatalf("restore overwrote a different version: %q %t %v", got, dispatch, err)
	}
	if err := os.Remove(filepath.Join(fixture.root, file)); err != nil {
		t.Fatal(err)
	}
	if got, dispatch, err := reader.Recycle(t.Context(), plan, 0, approval); got != "restored" || !dispatch || err != nil {
		t.Fatalf("restore failed: %q %t %v", got, dispatch, err)
	}
	if got, dispatch, err := reader.Recycle(t.Context(), plan, 0, nil); got != "restored" || dispatch || err != nil {
		t.Fatalf("restore replay failed: %q %t %v", got, dispatch, err)
	}
}

func TestWorkspaceRecycleLargeFileAndRevokedRestore(t *testing.T) {
	fixture := newBatchWorkspaceFixture(t)
	const file = "large.bin"
	fixture.put(t, file, "recycle")
	source := filepath.Join(fixture.root, file)
	if err := os.Truncate(source, WorkspaceDownloadLimit+1); err != nil {
		t.Fatal(err)
	}
	reader, err := OpenWorkspaceReader(fixture.profile)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := reader.Close(); err != nil {
			t.Error(err)
		}
	})
	digest, size, err := reader.TransferDigest(t.Context(), file)
	if err != nil {
		t.Fatal(err)
	}
	item := WorkspaceBatchItem{Target: file, TrashID: strings.Repeat("b", 32), SHA256: digest}
	plan := WorkspaceBatchPlan{Action: "trash", Items: []WorkspaceBatchItem{item}}
	approve := func(context.Context) error { return nil }
	for _, declared := range []int64{0, size + 1, WorkspaceTransferLimit + 1} {
		if state, dispatched, err := reader.Recycle(t.Context(), plan, declared, approve); state != "" || dispatched || err == nil {
			t.Fatalf("invalid trash size %d: %q %t %v", declared, state, dispatched, err)
		}
	}
	if state, dispatched, err := reader.Recycle(t.Context(), plan, size, approve); state != "trashed" || !dispatched || err != nil {
		t.Fatalf("large trash: %q %t %v", state, dispatched, err)
	}
	if state, dispatched, err := reader.Recycle(t.Context(), plan, size, nil); state != "trashed" || dispatched || err != nil {
		t.Fatalf("large trash readback: %q %t %v", state, dispatched, err)
	}
	plan.Action = "restore"
	denied := errors.New("restore lease lost")
	if state, dispatched, err := reader.Recycle(t.Context(), plan, size, func(context.Context) error {
		if _, err := os.Stat(source); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("restore became visible before authorization: %v", err)
		}
		return denied
	}); state != "" || dispatched || !errors.Is(err, denied) {
		t.Fatalf("revoked restore: %q %t %v", state, dispatched, err)
	}
	if entries, err := os.ReadDir(fixture.root); err != nil || len(entries) != 1 || entries[0].Name() != workspaceTrash {
		t.Fatalf("revoked restore left staged output: %v %v", entries, err)
	}
	if state, dispatched, err := reader.Recycle(t.Context(), plan, size, approve); state != "restored" || !dispatched || err != nil {
		t.Fatalf("large restore: %q %t %v", state, dispatched, err)
	}
	if state, dispatched, err := reader.Recycle(t.Context(), plan, size, nil); state != "restored" || dispatched || err != nil {
		t.Fatalf("large restore readback: %q %t %v", state, dispatched, err)
	}
}
