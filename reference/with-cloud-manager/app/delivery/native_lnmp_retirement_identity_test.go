//go:build linux || darwin

package delivery

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNativeRetirementMySQLIdentity(t *testing.T) {
	const uuid = "00000000-0000-0000-0000-000000000001"
	for name, body := range map[string]string{
		"current":    "[auto]\nserver-uuid=" + uuid + "\n",
		"documented": "[auto]\nserver_uuid=" + uuid + "\n",
		"duplicates": "[auto]\nserver_uuid=" + uuid + "\nserver-uuid=" + uuid + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			base := t.TempDir()
			path := filepath.Join(base, "auto.cnf")
			if err := os.WriteFile(path, []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
			got, err := nativeRetirementMySQLUUID(base)
			if name == "duplicates" {
				if err == nil {
					t.Fatal("ambiguous MySQL UUID was accepted")
				}
			} else if err != nil || got != uuid {
				t.Fatalf("unexpected UUID %q: %v", got, err)
			}
			if err := os.Rename(path, filepath.Join(base, "other.cnf")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("other.cnf", path); err != nil {
				t.Fatal(err)
			}
			if _, err := nativeRetirementMySQLUUID(base); err == nil {
				t.Fatal("MySQL identity followed a symlink")
			}
		})
	}
}
