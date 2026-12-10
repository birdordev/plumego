package delivery

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testApp() Application {
	return Application{Name: "site-lab", Version: "v1", Template: "static-site",
		Image: "example.test/python@sha256:" + strings.Repeat("a", 64), Port: 8080, HealthPath: "/readyz", Title: "Site lab"}
}

func testTarget() ComposeTarget {
	return ComposeTarget{Binary: "/opt/bin/docker-compose", Socket: "/run/docker.sock", EngineID: "engine-1", Port: 19881}
}

func TestComposeBundlesAreImmutableAndLoopbackOnly(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	app, target := testApp(), testTarget()
	first, err := PrepareCompose(app, target, root)
	if err != nil {
		t.Fatal(err)
	}
	again, err := PrepareCompose(app, target, root)
	if err != nil || first.SHA256 != again.SHA256 {
		t.Fatalf("bundle replay: %+v %v", again, err)
	}
	path := filepath.Join(filepath.Dir(first.Profile), "bundle.json")
	if _, err := ReadComposeBundle(path); err != nil {
		t.Fatal(err)
	}
	config, err := os.ReadFile(filepath.Join(filepath.Dir(path), "compose.json"))
	if err != nil || !strings.Contains(string(config), `"host_ip": "127.0.0.1"`) || strings.Contains(string(config), "/var/run/docker.sock") {
		t.Fatalf("unsafe generated Compose file: %v", err)
	}
	app.Title = "changed"
	if _, err := PrepareCompose(app, target, root); err == nil {
		t.Fatal("published version overwritten")
	}
	if err := os.WriteFile(first.Profile, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadComposeBundle(path); err == nil {
		t.Fatal("modified runtime profile accepted")
	}
}

func TestPostgresCatalogKeepsSecretMaterialOutsideBundle(t *testing.T) {
	app := testApp()
	app.Template, app.Title = "web-postgres", ""
	app.Database = &Database{Image: "postgres@sha256:" + strings.Repeat("c", 64), Name: "webapp", User: "webapp", Credentials: "reserved-credentials"}
	if err := app.Validate(); err != nil {
		t.Fatal(err)
	}
	doc, err := composeSpec(app, testTarget())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(doc), "POSTGRES_PASSWORD_FILE") || !strings.Contains(string(doc), `"read_only": true`) {
		t.Fatal("database credential mount is missing")
	}
	app.Database.Credentials = app.Name + "-database"
	if err := app.Validate(); err == nil {
		t.Fatal("secret and data volume were allowed to alias")
	}
}
