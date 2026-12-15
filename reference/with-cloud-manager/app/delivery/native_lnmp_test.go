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

func TestNativeLNMPStructuredAccessLogIsPrivateAndSiteScoped(t *testing.T) {
	p := NativeLNMPProfile{Name: "fixture"}
	const unit = "plumego-lnmp-fixture-nginx.service"
	legacy := p.render()
	if !strings.Contains(legacy["nginx.conf"], "access_log /run/plumego-lnmp-fixture-nginx/access.log;") ||
		strings.Contains(legacy[unit], "LogsDirectory=") {
		t.Fatal("default access log contract changed")
	}
	p.StructuredAccessLog = true
	files := p.render()
	config := files["nginx.conf"]
	if !strings.Contains(config, "access_log /var/log/plumego-lnmp-fixture-nginx/access.jsonl plumego_traffic;") ||
		!strings.Contains(config, `"uri":"$uri"`) || strings.Contains(config, "$request_uri") ||
		!strings.Contains(files[unit], "LogsDirectory=plumego-lnmp-fixture-nginx\nLogsDirectoryMode=0700\n") ||
		!strings.Contains(files[unit], "UMask=0077") {
		t.Fatal("structured access log format or service isolation is incorrect")
	}
	for _, path := range []string{"/var/log", "/var/log/plumego-lnmp-fixture-nginx/export"} {
		p.Content = path
		if p.validAccessLogPaths("/srv/receipts/bundle") {
			t.Fatalf("site content may expose its own logs: %s", path)
		}
	}
	p.Content = "/srv/website"
	if !p.validAccessLogPaths("/srv/receipts/bundle") {
		t.Fatal("independent receipt directory was rejected")
	}
}
