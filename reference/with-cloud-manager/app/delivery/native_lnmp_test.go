package delivery

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeLNMPKeepsSiteCredentialsOutsideTheWebRoot(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	private := filepath.Join(root, "receipts")
	content := filepath.Join(root, "content")
	config := filepath.Join(root, "config")
	data := filepath.Join(root, "database")
	for _, dir := range []string{private, content, config, data} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	password := filepath.Join(root, "password")
	if err := os.WriteFile(password, []byte("fixture-secret"), 0600); err != nil {
		t.Fatal(err)
	}
	p := NativeLNMPProfile{Name: "site", Version: "v1", SiteUser: "site-user", MySQLUser: "mysql", Config: config,
		Content: content, MySQLData: data, Password: password, Database: "site", DBUser: "site_user", WebPort: 18011, MySQLPort: 13316}
	destination := filepath.Join(private, "bundle")
	if !p.valid(destination) {
		t.Fatal("valid separated path layout was rejected")
	}
	for _, config := range p.render() {
		if strings.Contains(config, "fixture-secret") {
			t.Fatal("password content was exposed in the prepared site configuration")
		}
	}
	p.Password = filepath.Join(content, "password")
	if err := os.WriteFile(p.Password, []byte("fixture-secret"), 0600); err != nil {
		t.Fatal(err)
	}
	if p.valid(destination) {
		t.Fatal("a credential within the public document root was accepted")
	}
}
