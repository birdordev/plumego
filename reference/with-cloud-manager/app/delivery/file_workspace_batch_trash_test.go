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

func TestWorkspaceBatchTrashChecksVersionAndPreservesReplacement(t *testing.T) {
	fixture := newBatchWorkspaceFixture(t)
	fixture.put(t, "site.html", "original")
	fixture.put(t, "updated.html", "newer content")
	items := []WorkspaceBatchItem{
		{Target: "site.html", TrashID: strings.Repeat("a", 32), SHA256: sum([]byte("original"))},
		{Target: "updated.html", TrashID: strings.Repeat("b", 32), SHA256: sum([]byte("old content"))},
	}
	fixtureJSON(t, fixture.plan, WorkspaceBatchPlan{Action: "trash", Items: items})
	report, err := RunWorkspaceBatch(t.Context(), fixture.profile, fixture.plan)
	if err != nil {
		t.Fatal(err)
	}
	assertBatchStates(t, report, false, "trashed", "conflict")
	if report.Items[0].TrashID != items[0].TrashID || report.Items[0].Bytes != 8 || report.Items[1].TrashID != "" {
		t.Fatalf("receipt does not identify the recoverable item: %+v", report)
	}
	if _, err := os.Lstat(filepath.Join(fixture.root, "site.html")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("original is still in the live directory: %v", err)
	}
	fixture.verify(t, "updated.html", "newer content")
	if _, err := os.Lstat(filepath.Join(fixture.root, workspaceTrash, items[1].TrashID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("version conflict left a partial recycle entry: %v", err)
	}

	fixture.put(t, "site.html", "replacement")
	report, err = RunWorkspaceBatch(t.Context(), fixture.profile, fixture.plan)
	if err != nil {
		t.Fatal(err)
	}
	assertBatchStates(t, report, false, "already_present", "conflict")
	fixture.verify(t, "site.html", "replacement")
	if _, err := RestoreWorkspaceTrash(fixture.profile, items[0].TrashID); !errors.Is(err, errWorkspaceCopyConflict) {
		t.Fatalf("restore replaced a live file or returned an unexpected error: %v", err)
	}
	fixture.verify(t, "site.html", "replacement")
	if err := os.Remove(filepath.Join(fixture.root, "site.html")); err != nil {
		t.Fatal(err)
	}
	restored, err := RestoreWorkspaceTrash(fixture.profile, items[0].TrashID)
	if err != nil || restored.SHA256 != items[0].SHA256 {
		t.Fatalf("restore lost the digest: %+v %v", restored, err)
	}
	fixture.verify(t, "site.html", "original")

	if err := os.Remove(filepath.Join(fixture.root, "site.html")); err != nil {
		t.Fatal(err)
	}
	fixture.put(t, filepath.Join(workspaceTrash, items[0].TrashID, "payload"), "tampered")
	if _, err := RestoreWorkspaceTrash(fixture.profile, items[0].TrashID); !errors.Is(err, errWorkspaceCopyConflict) {
		t.Fatalf("same-size corruption was not rejected: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(fixture.root, "site.html")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("corruption left a target file: %v", err)
	}
}

func TestWorkspaceBatchTrashResumesIntentAndSerializesRetries(t *testing.T) {
	fixture := newBatchWorkspaceFixture(t)
	fixture.put(t, "site.html", "original")
	item := WorkspaceBatchItem{Target: "site.html", TrashID: strings.Repeat("d", 32), SHA256: sum([]byte("original"))}
	entry := filepath.Join(fixture.root, workspaceTrash, item.TrashID)
	if err := os.MkdirAll(entry, 0700); err != nil {
		t.Fatal(err)
	}
	fixtureJSON(t, filepath.Join(entry, "receipt.json"), WorkspaceTrashReceipt{
		ID: item.TrashID, Path: item.Target, Bytes: 8, SHA256: item.SHA256,
	})
	fixtureJSON(t, fixture.plan, WorkspaceBatchPlan{Action: "trash", Items: []WorkspaceBatchItem{item}})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	report, err := RunWorkspaceBatch(ctx, fixture.profile, fixture.plan)
	if err != nil {
		t.Fatal(err)
	}
	assertBatchStates(t, report, false, "cancelled")
	fixture.verify(t, "site.html", "original")

	type result struct {
		report WorkspaceBatchReceipt
		err    error
	}
	out := make(chan result, 2)
	for range 2 {
		go func() {
			report, err := RunWorkspaceBatch(t.Context(), fixture.profile, fixture.plan)
			out <- result{report, err}
		}()
	}
	states := make(map[string]int)
	for range 2 {
		got := <-out
		if got.err != nil || !got.report.Complete || len(got.report.Items) != 1 {
			t.Fatalf("concurrent retry did not reconcile: %+v", got)
		}
		states[got.report.Items[0].State]++
	}
	if states["trashed"] != 1 || states["already_present"] != 1 {
		t.Fatalf("operation was not applied exactly once: %+v", states)
	}
	fixture.verify(t, filepath.Join(workspaceTrash, item.TrashID, "payload"), "original")
}

func TestWorkspaceBatchTrashRejectsDuplicateSlotsAndSymlinks(t *testing.T) {
	fixture := newBatchWorkspaceFixture(t)
	fixture.put(t, "original", "content")
	if err := os.Symlink("original", filepath.Join(fixture.root, "linked")); err != nil {
		t.Fatal(err)
	}
	item := WorkspaceBatchItem{Target: "linked", TrashID: strings.Repeat("e", 32), SHA256: sum([]byte("content"))}
	other := item
	other.Target = "original"
	fixtureJSON(t, fixture.plan, WorkspaceBatchPlan{Action: "trash", Items: []WorkspaceBatchItem{item, other}})
	if _, err := RunWorkspaceBatch(t.Context(), fixture.profile, fixture.plan); err == nil {
		t.Fatal("duplicate recycle identifiers were accepted")
	}
	fixtureJSON(t, fixture.plan, WorkspaceBatchPlan{Action: "trash", Items: []WorkspaceBatchItem{item}})
	report, err := RunWorkspaceBatch(t.Context(), fixture.profile, fixture.plan)
	if err != nil {
		t.Fatal(err)
	}
	assertBatchStates(t, report, false, "conflict")
	fixture.verify(t, "original", "content")
	if info, err := os.Lstat(filepath.Join(fixture.root, "linked")); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("symbolic link was altered: %v", err)
	}
}
