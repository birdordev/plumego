//go:build linux || darwin

package delivery

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkspaceRangeRejectsModifiedFile(t *testing.T) {
	fixture := newBatchWorkspaceFixture(t)
	fixture.put(t, "file.bin", strings.Repeat("A", WorkspaceRangeBytes+1))
	fixture.put(t, "empty.bin", "")
	reader, err := OpenWorkspaceReader(fixture.profile)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()
	first, err := reader.ReadRange(t.Context(), "file.bin", 0, "")
	if err != nil || len(first.Body) != WorkspaceRangeBytes {
		t.Fatalf("first range: %v", err)
	}
	path := filepath.Join(fixture.root, "file.bin")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	fixture.put(t, "file.bin", strings.Repeat("B", WorkspaceRangeBytes+1))
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.ReadRange(t.Context(), "file.bin", WorkspaceRangeBytes, first.Revision); err == nil {
		t.Fatal("resume accepted modified content with preserved size and mtime")
	}
	part, err := reader.ReadRange(t.Context(), "empty.bin", 0, "")
	if err != nil || part.Body == nil || len(part.Body) != 0 || part.Size != 0 || part.Revision == "" {
		t.Fatalf("empty range: %+v %v", part, err)
	}
}
