//go:build linux || darwin

package delivery

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

type batchWorkspaceFixture struct {
	root    string
	profile string
	plan    string
}

func newBatchWorkspaceFixture(t *testing.T) batchWorkspaceFixture {
	t.Helper()
	dir := t.TempDir()
	fixture := batchWorkspaceFixture{root: filepath.Join(dir, "website"), profile: filepath.Join(dir, "workspace.json"),
		plan: filepath.Join(dir, "batch.json")}
	if err := os.Mkdir(fixture.root, 0700); err != nil {
		t.Fatal(err)
	}
	fixtureJSON(t, fixture.profile, FileWorkspace{Root: fixture.root})
	return fixture
}

func fixtureJSON(t *testing.T, path string, item any) {
	t.Helper()
	data, err := json.Marshal(item)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func (f batchWorkspaceFixture) put(t *testing.T, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.root, name), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func (f batchWorkspaceFixture) verify(t *testing.T, name, expected string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(f.root, name))
	if err != nil || string(data) != expected {
		t.Fatalf("unexpected workspace file contents: %v", err)
	}
}

func assertBatchStates(t *testing.T, report WorkspaceBatchReceipt, complete bool, expected ...string) {
	t.Helper()
	if len(report.Items) != len(expected) || report.Complete != complete {
		t.Fatalf("unexpected batch receipt: %+v", report)
	}
	for index, state := range expected {
		if report.Items[index].State != state {
			t.Fatalf("wrong item result: %+v", report.Items[index])
		}
	}
}

func TestWorkspaceBatchCopiesWithoutClobberAndReplays(t *testing.T) {
	fixture := newBatchWorkspaceFixture(t)
	fixture.put(t, "index.html", "version 1")
	fixture.put(t, "another.html", "version 2")
	fixture.put(t, "reserved.html", "existing")
	items := []WorkspaceBatchItem{
		{Source: "index.html", Target: "copy.html", SHA256: sum([]byte("version 1"))},
		{Source: "another.html", Target: "reserved.html", SHA256: sum([]byte("version 2"))},
		{Source: "another.html", Target: "changed.html", SHA256: sum([]byte("stale revision"))},
	}
	fixtureJSON(t, fixture.plan, WorkspaceBatchPlan{Action: "copy", Items: items})
	receipt, err := RunWorkspaceBatch(t.Context(), fixture.profile, fixture.plan)
	if err != nil {
		t.Fatal(err)
	}
	assertBatchStates(t, receipt, false, "published", "conflict", "conflict")
	fixture.verify(t, "index.html", "version 1")
	fixture.verify(t, "copy.html", "version 1")
	fixture.verify(t, "reserved.html", "existing")
	if _, err := os.Stat(filepath.Join(fixture.root, "changed.html")); !os.IsNotExist(err) {
		t.Fatalf("stale revision reached destination: %v", err)
	}
	if err := os.Remove(filepath.Join(fixture.root, "index.html")); err != nil {
		t.Fatal(err)
	}
	receipt, err = RunWorkspaceBatch(t.Context(), fixture.profile, fixture.plan)
	if err != nil {
		t.Fatal(err)
	}
	assertBatchStates(t, receipt, false, "already_present", "conflict", "conflict")
}

func TestWorkspaceBatchRestoresOriginalPathAndRejectsChangedDestination(t *testing.T) {
	fixture := newBatchWorkspaceFixture(t)
	fixture.put(t, "index.html", "website content")
	trashed, err := TrashWorkspaceFile(fixture.profile, "index.html")
	if err != nil {
		t.Fatal(err)
	}
	digest := sum([]byte("website content"))
	items := []WorkspaceBatchItem{{TrashID: trashed.ID, Target: "index.html", SHA256: digest},
		{TrashID: trashed.ID, Target: "different.html", SHA256: digest}}
	fixtureJSON(t, fixture.plan, WorkspaceBatchPlan{Action: "restore", Items: items})
	receipt, err := RunWorkspaceBatch(t.Context(), fixture.profile, fixture.plan)
	if err != nil {
		t.Fatal(err)
	}
	assertBatchStates(t, receipt, false, "published", "conflict")
	receipt, err = RunWorkspaceBatch(t.Context(), fixture.profile, fixture.plan)
	if err != nil {
		t.Fatal(err)
	}
	assertBatchStates(t, receipt, false, "already_present", "conflict")
	fixture.put(t, "index.html", "replacement since last restore")
	receipt, err = RunWorkspaceBatch(t.Context(), fixture.profile, fixture.plan)
	if err != nil {
		t.Fatal(err)
	}
	assertBatchStates(t, receipt, false, "conflict", "conflict")
	fixture.verify(t, "index.html", "replacement since last restore")
}

func TestWorkspaceBatchRefusesDependentPathsAndCancelledWrites(t *testing.T) {
	fixture := newBatchWorkspaceFixture(t)
	fixture.put(t, "index.html", "content")
	digest := sum([]byte("content"))
	item := WorkspaceBatchItem{Source: "index.html", Target: "copy.html", SHA256: digest}
	fixtureJSON(t, fixture.plan, WorkspaceBatchPlan{Action: "copy", Items: []WorkspaceBatchItem{
		item, {Source: "copy.html", Target: "second.html", SHA256: digest},
	}})
	if _, err := RunWorkspaceBatch(t.Context(), fixture.profile, fixture.plan); err == nil {
		t.Fatal("accepted dependent batch paths")
	}
	fixtureJSON(t, fixture.plan, WorkspaceBatchPlan{Action: "copy", Items: []WorkspaceBatchItem{item}})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	receipt, err := RunWorkspaceBatch(ctx, fixture.profile, fixture.plan)
	if err != nil {
		t.Fatal(err)
	}
	assertBatchStates(t, receipt, false, "cancelled")
	if err := os.Symlink("index.html", filepath.Join(fixture.root, "copy.html")); err != nil {
		t.Fatal(err)
	}
	receipt, err = RunWorkspaceBatch(t.Context(), fixture.profile, fixture.plan)
	if err != nil {
		t.Fatal(err)
	}
	assertBatchStates(t, receipt, false, "conflict")
}

func TestWorkspaceBatchConcurrentCopiesPublishOnce(t *testing.T) {
	fixture := newBatchWorkspaceFixture(t)
	fixture.put(t, "original.html", "concurrent content")
	fixtureJSON(t, fixture.plan, WorkspaceBatchPlan{Action: "copy", Items: []WorkspaceBatchItem{
		{Source: "original.html", Target: "copy.html", SHA256: sum([]byte("concurrent content"))},
	}})
	type outcome struct {
		receipt WorkspaceBatchReceipt
		err     error
	}
	results := make(chan outcome, 2)
	for range 2 {
		go func() {
			report, err := RunWorkspaceBatch(t.Context(), fixture.profile, fixture.plan)
			results <- outcome{receipt: report, err: err}
		}()
	}
	states := map[string]int{}
	for range 2 {
		attempt := <-results
		if attempt.err != nil || !attempt.receipt.Complete || len(attempt.receipt.Items) != 1 {
			t.Fatalf("unexpected concurrent copy: %+v", attempt)
		}
		states[attempt.receipt.Items[0].State]++
	}
	if states["published"] != 1 || states["already_present"] != 1 {
		t.Fatalf("unexpected copy outcomes: %v", states)
	}
	fixture.verify(t, "copy.html", "concurrent content")
}
