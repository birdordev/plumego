package localruntime

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestWorkspaceWriteActionsConfig(t *testing.T) {
	for _, test := range []struct {
		name, config string
		valid        bool
		action       string
		allowed      bool
	}{
		{"legacy archive and extract", `{"allow_archive":true}`, true, "extract", true},
		{"explicit archive", `{"write_actions":["archive"]}`, true, "archive", true},
		{"explicit archive excludes extract", `{"write_actions":["archive"]}`, true, "extract", false},
		{"explicit restore excludes trash", `{"write_actions":["restore"]}`, true, "trash", false},
		{"explicit restore", `{"write_actions":["restore"]}`, true, "restore", true},
		{"read only", `{"write_actions":[]}`, true, "edit", false},
		{"upload only", `{"write_actions":["upload"],"edit_key_file":"fixture-key"}`, true, "edit", false},
		{"upload needs a key", `{"write_actions":["upload"]}`, false, "", false},
		{"unknown action", `{"write_actions":["delete"]}`, false, "", false},
		{"duplicate action", `{"write_actions":["copy","copy"]}`, false, "", false},
		{"mixed policy", `{"write_actions":["restore"],"allow_recycle":true}`, false, "", false},
		{"null policy", `{"write_actions":null}`, false, "", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			mount := workspaceMount{Name: "site", Profile: filepath.Join(root, "site.json")}
			err := json.Unmarshal([]byte(test.config), &mount)
			if mount.EditKeyFile == "fixture-key" {
				mount.EditKeyFile = filepath.Join(root, "key.pem")
			}
			valid := err == nil && validWorkspaceMounts([]workspaceMount{mount})
			if valid != test.valid {
				t.Fatalf("valid policy = %t, want %t (decode %v)", valid, test.valid, err)
			}
			if valid && mount.allowsAction(test.action) != test.allowed {
				t.Fatalf("unexpected permission for %q", test.action)
			}
		})
	}
}
