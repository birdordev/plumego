package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInventoryWarningsRequireDecisionMetadata(t *testing.T) {
	entries := []inventoryEntry{{
		ID:     "missing-metadata",
		Status: "keep",
		Paths:  []string{"example.go"},
	}}

	warnings := inventoryWarnings(entries, []marker{{Path: "example.go", Line: 1, Text: "// compatibility alias"}})
	joined := strings.Join(warnings, "\n")

	for _, want := range []string{
		"missing category",
		"missing owner",
		"missing decision",
		"missing replacement",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("warnings missing %q: %v", want, warnings)
		}
	}
}

func TestInventoryWarningsAcceptCompleteRetainedEntry(t *testing.T) {
	entries := []inventoryEntry{{
		ID:          "complete-entry",
		Category:    "public_alias",
		Status:      "keep",
		Owner:       "transport",
		Decision:    "Keep for v1 as an explicit compatibility alias.",
		Replacement: "canonical.Symbol",
		Paths:       []string{"example.go"},
	}}

	warnings := inventoryWarnings(entries, []marker{{Path: "example.go", Line: 1, Text: "type Old = canonical.Symbol"}})
	if len(warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", warnings)
	}
}

func TestFindMarkersSkipsOnlyRootLocalArtifacts(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{".local", "pkg/.local", "pkg"} {
		path := filepath.Join(root, dir)
		if err := os.MkdirAll(path, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "example.go"), []byte("// Deprecated: example"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	markers, err := findMarkers(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(markers) != 2 || markers[0].Path != "pkg/.local/example.go" || markers[1].Path != "pkg/example.go" {
		t.Fatalf("markers = %+v", markers)
	}
}
