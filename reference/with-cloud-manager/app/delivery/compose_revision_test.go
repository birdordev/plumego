package delivery

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestComposeRevisionKeepsPinnedImagesAndData(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	db := &Database{Image: "site.example/db@sha256:" + strings.Repeat("a", 64), Name: "site", User: "site", Credentials: "db-pass"}
	app := Application{
		Name: "site", Version: "v1", Template: "lnmp", Image: "site.example/nginx@sha256:" + strings.Repeat("b", 64),
		Port: 8080, HealthPath: "/readyz", Database: db, LNMP: &LNMP{PHPImage: "site.example/php@sha256:" + strings.Repeat("c", 64),
			ContentVolume: "site-content", RootCredentials: "root-pass"},
	}
	target := ComposeTarget{Binary: "/bin/compose", Socket: "/run/docker.sock", EngineID: "engine", Port: 18080}
	base, err := PrepareCompose(app, target, root)
	if err != nil {
		t.Fatal(err)
	}
	revisions := filepath.Join(root, "revisions")
	if err := os.Mkdir(revisions, 0700); err != nil {
		t.Fatal(err)
	}
	draft := ComposeDraft{Tuning: ComposeTuning{
		Web: ComposeServiceTuning{CPUMillis: 250}, Database: ComposeServiceTuning{MemoryMiB: 512}, PHP: ComposeServiceTuning{Restart: "on-failure"},
	}}
	bundle, err := PublishComposeRevision(t.Context(), base, draft, revisions)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ReadComposeRevision(base, revisions, bundle.Application.Version)
	if err != nil || !reflect.DeepEqual(got, bundle) {
		t.Fatalf("published version did not verify: %v", err)
	}
	before, after := composeRevisionSpec(t, base), composeRevisionSpec(t, bundle)
	if !reflect.DeepEqual(before.Volumes, after.Volumes) || !reflect.DeepEqual(before.Networks, after.Networks) {
		t.Fatal("derivative changed storage or network bindings")
	}
	for service, spec := range before.Services {
		for _, key := range []string{"image", "volumes", "environment", "entrypoint", "security_opt", "ports"} {
			if !reflect.DeepEqual(spec[key], after.Services[service][key]) {
				t.Fatalf("derivative changed %s/%s", service, key)
			}
		}
	}
	if after.Services["web"]["cpus"] != "0.25" || after.Services["database"]["mem_limit"] != "512m" ||
		after.Services["php"]["restart"] != "on-failure" {
		t.Fatal("per-service settings did not render")
	}
	foreign := base
	foreign.Application.Image = app.Image[:len(app.Image)-64] + strings.Repeat("d", 64)
	if _, err := ReadComposeRevision(foreign, revisions, bundle.Application.Version); err == nil {
		t.Fatal("a revision was accepted through a different base recipe")
	}
	if _, err := DeriveComposeApplication(base, ComposeDraft{Title: "invalid for LNMP"}); err == nil {
		t.Fatal("the editor accepted an unsupported template setting")
	}
}

func TestComposeRevisionCapacityAndReplay(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	app := Application{Name: "site", Version: "v1", Template: "static-site", Title: "Base",
		Image: "site.example/python@sha256:" + strings.Repeat("a", 64), Port: 8080, HealthPath: "/readyz"}
	base, err := PrepareCompose(app, ComposeTarget{Binary: "/bin/compose", Socket: "/run/docker.sock", EngineID: "engine", Port: 18080}, root)
	if err != nil {
		t.Fatal(err)
	}
	for i := range MaxComposeRevisions {
		if _, err := PublishComposeRevision(t.Context(), base, ComposeDraft{Title: fmt.Sprintf("version %d", i)}, root); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := PublishComposeRevision(t.Context(), base, ComposeDraft{Title: "extra revision"}, root); !errors.Is(err, ErrComposeRevisionLimit) {
		t.Fatalf("expected to reach the revision limit, got %v", err)
	}
	if _, err := PublishComposeRevision(t.Context(), base, ComposeDraft{Title: "version 0"}, root); err != nil {
		t.Fatalf("a repeat used another version slot: %v", err)
	}
}

type composeRevisionModel struct {
	Services map[string]map[string]any
	Volumes  map[string]any
	Networks map[string]any
}

func composeRevisionSpec(t *testing.T, bundle ComposeBundle) composeRevisionModel {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(bundle.Profile), "compose.json"))
	if err != nil {
		t.Fatal(err)
	}
	var result composeRevisionModel
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	return result
}
