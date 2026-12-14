package localruntime

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestWorkspaceReadPathsCodec(t *testing.T) {
	var official WorkspaceSource
	for _, raw := range []string{
		`{"read_paths":null}`,
		`{"read_paths":["../private"]}`,
		`{"read_paths":["a","a"]}`,
	} {
		if json.Unmarshal([]byte(raw), &official) == nil {
			t.Errorf("accepted malformed read scope %s", raw)
		}
	}
	if err := json.Unmarshal([]byte(`{"read_paths":["visible/one","allowed"]}`), &official); err != nil ||
		!slices.Equal(official.ReadPaths, []string{"allowed", "visible/one"}) {
		t.Fatalf("policy did not canonicalize the prefixes: %+v %v", official.ReadPaths, err)
	}
	for _, source := range []WorkspaceSource{{}, {ReadPaths: workspaceReadPaths{}}} {
		raw, err := json.Marshal(source)
		if err != nil {
			t.Fatal(err)
		}
		var restored WorkspaceSource
		if err := json.Unmarshal(raw, &restored); err != nil {
			t.Fatal(err)
		}
		if (source.ReadPaths == nil) != (restored.ReadPaths == nil) {
			t.Fatalf("encoded read scope confused omitted and empty values: %s", raw)
		}
	}
}

func TestWorkspaceReadPathsVisibility(t *testing.T) {
	paths := workspaceReadPaths{"allowed/subtree", "visible/one"}
	for _, test := range []struct {
		action, path string
		allowed      bool
	}{
		{"list", ".", true},
		{"list", "allowed", true},
		{"list", "allowed/subtree", true},
		{"list", "allowed/subtree/child", true},
		{"list", "allowed-other", false},
		{"list", "somewhere", false},
		{"list", "allowed/../secret", false},
		{"read", "visible", false},
		{"read", "visible/one", true},
		{"range", "visible/other", false},
		{"digest", "allowed/subtree/report.txt", true},
	} {
		if got := paths.allowsRequest(WorkspaceReadInput{Action: test.action, Path: test.path}); got != test.allowed {
			t.Errorf("%s %q = %t, want %t", test.action, test.path, got, test.allowed)
		}
	}
	if (workspaceReadPaths{}).allowsDirectory(".") {
		t.Fatal("empty read scope granted root browsing")
	}
	if paths.allowsOperation(OperationPlan{Action: "move", Source: "allowed/private.txt", Resource: "allowed/subtree/copy.txt"}) {
		t.Fatal("a write exposed an unreadable source")
	}
	if !paths.allowsOperation(OperationPlan{Action: "upload", Resource: "incoming/file.txt"}) {
		t.Fatal("read scope rejected a write-only destination")
	}
}
