package localruntime

import (
	"encoding/json"
	"testing"
)

func TestWorkspaceWritePathPolicy(t *testing.T) {
	for _, raw := range []string{
		`null`,
		`{"copy":{"targets":["published"]}}`,
		`{"upload":{"sources":["incoming"],"targets":["published"]}}`,
		`{"move":{"sources":["incoming","incoming"],"targets":["published"]}}`,
		`{"move":{"sources":["incoming"],"targets":["published/../private"]}}`,
		`{"move":{"sources":["/incoming"],"targets":["published"]}}`,
		`{"move":{"sources":["incoming"],"targets":["published"],"unexpected":true}}`,
	} {
		var policy workspaceWritePaths
		if json.Unmarshal([]byte(raw), &policy) == nil {
			t.Errorf("accepted invalid path policy %s", raw)
		}
	}
	var policy workspaceWritePaths
	raw := `{"copy":{"sources":["incoming"],"targets":["published"]},"upload":{"targets":["published/upload.bin"]}}`
	if err := json.Unmarshal([]byte(raw), &policy); err != nil {
		t.Fatal(err)
	}
	if !policy.matches(workspaceWriteActions{"upload", "copy"}) || policy.matches(workspaceWriteActions{"copy"}) || policy.matches(nil) {
		t.Fatal("path policies must cover the explicit action list")
	}
	for _, test := range []struct {
		action, source, target string
		allowed                bool
	}{
		{"copy", "incoming/data.txt", "published/data.txt", true},
		{"copy", "incoming/../private/data.txt", "published/data.txt", false},
		{"copy", "incoming-other/data.txt", "published/data.txt", false},
		{"copy", "incoming/data.txt", "published-other/data.txt", false},
		{"copy", "incoming/data.txt", "Published/data.txt", false},
		{"upload", "", "published/upload.bin", true},
		{"upload", "", "published/upload.bin.backup", false},
		{"trash", "", "published/upload.bin", false},
	} {
		plan := OperationPlan{Action: test.action, Source: test.source, Resource: test.target}
		if got := policy.allowsPlan(plan); got != test.allowed {
			t.Errorf("allows %s from %q to %q = %t, want %t", test.action, test.source, test.target, got, test.allowed)
		}
	}
}
