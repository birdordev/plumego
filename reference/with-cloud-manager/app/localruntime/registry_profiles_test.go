package localruntime

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"with-cloud-manager/app/delivery"
)

func TestSharedRegistryBindingAndRotation(t *testing.T) {
	const authority = "registry.test:5000"
	dir := t.TempDir()
	path := filepath.Join(dir, "fixture-credential.json")
	cfg := collectorConfig{RegistryProfiles: registryProfiles{"app-read": {authority, path}}}
	if !cfg.RegistryProfiles.valid() {
		t.Fatal("valid site registry profile was rejected")
	}
	ref := authority + "/team/app@sha256:" + strings.Repeat("b", 64)
	engineProfile := filepath.Join(dir, "engine.json")
	createEngine := func(runtime, id string) resourceEngine {
		t.Helper()
		record := PodmanResourceProfile{Name: "site", Socket: filepath.Join(dir, "engine.sock"), EngineID: id,
			Images: map[string]string{"app": ref}, RegistryRefs: []string{"app-read"}}
		raw, err := json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(engineProfile, raw, 0600); err != nil {
			t.Fatal(err)
		}
		p, err := cfg.readResourceProfile(engineProfile, runtime)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := (collectorConfig{}).readResourceProfile(engineProfile, runtime); !errors.Is(err, errRegistryCredential) {
			t.Fatal("profile fell back to anonymous pulls without the site registry")
		}
		return resourceEngine{PodmanResourceProfile: p, runtime: runtime}
	}
	entry, err := cfg.bindComposeRegistries(composeCatalogEntry{RegistryRefs: []string{"app-read"}}, delivery.Application{Image: ref})
	if err != nil {
		t.Fatal(err)
	}
	images := []composeCatalogImage{{Service: "web", Reference: ref}}
	for _, spec := range []struct{ runtime, id string }{{"docker", "engine"}, {"podman", strings.Repeat("a", 64)}} {
		engine := createEngine(spec.runtime, spec.id)
		target := engine.target("image", "app")
		previous, err := engine.plan("pull-image", target, "")
		if err != nil || !previous.valid() {
			t.Fatal("could not create a valid plan for the shared registry")
		}
		for _, token := range []string{"fixture-old-token", "fixture-new-token"} {
			credential := registryCredential{authority, "reader", token}
			writeEngineRegistryCredential(t, path, credential)
			got, err := engine.readRegistryCredential(target)
			if err != nil || got != credential {
				t.Fatal("independent image pull did not use the current site credential")
			}
			pulls, err := entry.prepareImagePulls(images, []string{"web"})
			if err != nil || len(pulls) != 1 || pulls[0].credential != credential {
				t.Fatal("Compose did not reuse the named registry binding")
			}
			plan, err := engine.plan("pull-image", target, "")
			if err != nil || plan != previous {
				t.Fatal("rotating the credential bytes changed the approved plan")
			}
		}
	}
	if _, err := cfg.RegistryProfiles.resolve([]string{"app-read", "app-read"}, nil); !errors.Is(err, ErrConflict) {
		t.Fatal("duplicate authority binding was accepted")
	}
	if _, err := cfg.RegistryProfiles.resolve([]string{"app-read"}, map[string]string{authority: path}); !errors.Is(err, ErrConflict) {
		t.Fatal("direct and named bindings could silently override each other")
	}
	aliases := registryProfiles{"docker": {"docker.io", path}, "index": {"index.docker.io", path}}
	if _, err := aliases.resolve([]string{"docker", "index"}, nil); !errors.Is(err, ErrConflict) {
		t.Fatal("Docker Hub aliases created multiple named bindings for a single authority")
	}
}

func TestRegistryProfileObservationContainsOnlySafeFields(t *testing.T) {
	const authority = "registry.test:5000"
	file := filepath.Join(t.TempDir(), "protected-token.json")
	profiles := registryProfiles{"site": {authority, file}}
	consumers := map[string][]RegistryConsumer{"site": {
		{"podman", "compose", "shop", "v1"}, {"docker", "engine", "prod", ""}, {"docker", "engine", "prod", ""},
	}}
	items := profiles.observation(consumers)
	if len(items) != 1 || items[0].State != "degraded" || !validRegistryObservation(items[0]) || len(items[0].Registry.Consumers) != 2 {
		t.Fatal("missing credentials did not produce a valid degraded observation with unique references")
	}
	writeEngineRegistryCredential(t, file, registryCredential{authority, "site-user", "fixture-private-token"})
	items = profiles.observation(consumers)
	report := Report{Sequence: 1, Resources: &items}
	raw, err := json.Marshal(report)
	if err != nil || !report.valid() || items[0].State != "running" || strings.Contains(string(raw), "fixture-private-token") ||
		strings.Contains(string(raw), "site-user") || strings.Contains(string(raw), file) {
		t.Fatal("ready observation included credential contents or paths, or failed its contract")
	}
	items[0].Registry.Authority = "https://" + authority
	if report.valid() {
		t.Fatal("resource report accepted an untrusted authority URL")
	}
}

func TestRegistryCatalogFailureDoesNotDiscardOtherObservations(t *testing.T) {
	dir := t.TempDir()
	cfg := collectorConfig{
		RegistryProfiles: registryProfiles{"site": {"registry.test", filepath.Join(dir, "credentials.json")}},
		ComposeCatalog: []composeCatalogEntry{{Bundle: filepath.Join(dir, "missing", "bundle.json"),
			RegistryRefs: []string{"site"}}},
	}
	items, err := collectRuntime(t.Context(), cfg)
	if err == nil || len(items) != 1 || items[0].Kind != registryProfileKind || items[0].State != "degraded" ||
		!(Report{Sequence: 1, Resources: &items}).valid() {
		t.Fatal("registry usage failure must be reported alongside the remaining valid observation")
	}
}
