//go:build linux || darwin

package delivery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkspaceUploadVerifiesBeforePublishing(t *testing.T) {
	fixture := newBatchWorkspaceFixture(t)
	reader, err := OpenWorkspaceReader(fixture.profile)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()
	var calls int
	gate := func(context.Context) error { calls++; return nil }
	fetch := func(context.Context, int64) ([]byte, error) { return []byte("signed"), nil }
	if dispatched, err := reader.PublishUpload(t.Context(), "new.bin", sum([]byte("forged")), 6, fetch, gate); dispatched || err == nil || calls != 0 {
		t.Fatalf("incorrect digest crossed approval: %t %v %d", dispatched, err, calls)
	}
	file := filepath.Join(fixture.root, "new.bin")
	if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("incorrect digest created a live file")
	}
	if dispatched, err := reader.PublishUpload(t.Context(), "new.bin", sum([]byte("signed")), 6, fetch, gate); !dispatched || err != nil || calls != 1 {
		t.Fatalf("verified upload failed: %t %v %d", dispatched, err, calls)
	}
	if dispatched, err := reader.PublishUpload(t.Context(), "new.bin", sum([]byte("signed")), 6, fetch, gate); dispatched || err == nil || calls != 1 {
		t.Fatalf("upload overwrote a published file: %t %v %d", dispatched, err, calls)
	}
	if body, err := os.ReadFile(file); err != nil || string(body) != "signed" {
		t.Fatalf("invalid live contents: %q %v", body, err)
	}
}
