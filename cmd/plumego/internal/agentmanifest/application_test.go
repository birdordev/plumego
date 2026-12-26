package agentmanifest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestApplicationIdentityAndMarkerConflicts(t *testing.T) {
	const valid = "version: 1\nlayout: standard-service\n"
	for _, tc := range []struct {
		name, module, marker, wantErr string
		app                           bool
	}{
		{"framework", "module github.com/birdordev/plumego", "", "", false},
		{"conflict", "module github.com/birdordev/plumego", valid, "conflicting", false},
		{"unknown", "module example.com/app", "", "unknown project", false},
		{"missing dependency", "module example.com/app", valid, "missing Plumego", false},
		{"marked", "module example.com/app\nrequire (\n github.com/birdordev/plumego v1.0.0\n)", valid, "", true},
		{"direct", "module example.com/app\nrequire github.com/birdordev/plumego v1.0.0 // indirect", valid, "", true},
		{"excluded", "module example.com/app\nexclude (\n github.com/birdordev/plumego v1.0.0\n)", valid, "missing Plumego", false},
		{"replaced", "module example.com/app\nreplace (\n github.com/birdordev/plumego v1.0.0 => ../local\n)", valid, "missing Plumego", false},
		{"extra document", "module example.com/app", valid + "---\nother: value", "invalid", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for n, v := range map[string]string{"go.mod": tc.module, ApplicationFile: tc.marker} {
				if v != "" {
					if err := os.WriteFile(filepath.Join(root, n), []byte(v), 0600); err != nil {
						t.Fatal(err)
					}
				}
			}
			app, err := ApplicationAt(root)
			if (app != nil) != tc.app || (err != nil) != (tc.wantErr != "") || (err != nil && !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("app=%v err=%v", app, err)
			}
		})
	}
}
