package localruntime

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func TestLiveComposeVolumeCatalog(t *testing.T) {
	socket := os.Getenv("CMP_TEST_COMPOSE_CATALOG_SOCKET")
	binary := os.Getenv("CMP_TEST_COMPOSE_CATALOG_BINARY")
	if socket == "" || binary == "" {
		t.Skip("requires an isolated rootless Podman socket and Compose executable")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	client, closeClient, err := localDockerClient(socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeClient)
	engine, err := runtimeIdentity(ctx, client, "podman")
	if err != nil {
		t.Fatal(err)
	}
	project := "volume-" + strings.ToLower(rand.Text())
	profile := ComposeProfile{Socket: socket, Runtime: "podman", EngineID: engine, Project: project}
	checkLiveRootlessPodman(t, ctx, profile)

	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	image := "docker.io/library/alpine@sha256:" + strings.Repeat("a", 64)
	bundle, err := delivery.PrepareCompose(delivery.Application{
		Name: project, Version: "v1", Template: "web-postgres", Image: image, Port: 8080, HealthPath: "/readyz",
		Database: &delivery.Database{Image: image, Name: "fixture", User: "fixture", Credentials: project + "-credentials"},
	}, delivery.ComposeTarget{Runtime: "podman", Binary: binary, Socket: socket, EngineID: engine, Port: 18881}, root)
	if err != nil {
		t.Fatal(err)
	}
	cfg := collectorConfig{
		ComposeProfiles: []string{bundle.Profile},
		ComposeCatalog: []composeCatalogEntry{{
			Bundle: filepath.Join(filepath.Dir(bundle.Profile), "bundle.json"), VolumeCleanup: []string{"database", "credentials"},
		}},
		PodmanCompose:    []podmanComposeSource{{Socket: socket, EngineID: engine, Projects: []string{project}}},
		OperationWorkers: 1, OperationJournal: filepath.Join(root, "journal"),
	}
	if !cfg.validComposeCatalog() {
		t.Fatal("volume-only Compose catalog was rejected")
	}
	targets, entries, err := composeCatalogEntries(ctx, cfg)
	if err != nil || len(targets) != 2 {
		t.Fatalf("publish named volume targets: %d %v", len(targets), err)
	}
	preflight := func(logical string) (*OperationPlan, error) {
		t.Helper()
		key := (composeCatalogTarget{Project: project, Version: "v1", Action: composeVolumeRemove, Volume: logical}).key()
		target := targets[key]
		input := composeCatalogInput{ID: "00000000-0000-4000-8000-000000000001", Profile: key, Generation: target.Generation}
		plan, err := prepareComposeCatalog(ctx, cfg, input, target, entries[key])
		if err == nil && (plan == nil || !input.matchesCatalogPlan(targets, *plan)) {
			t.Fatal("prepared plan does not match the requested catalog volume")
		}
		return plan, err
	}
	if _, err := preflight("credentials"); !errors.Is(err, errComposePlan) {
		t.Fatalf("external volume accepted by catalog: %v", err)
	}

	name := project + "-database"
	writer := resourceEngine{client: client}
	labels := map[string]string{projectLabel: project, volumeLabel: "database"}
	if err := writer.sendResource(ctx, http.MethodPost, "/volumes/create",
		map[string]any{"Name": name, "Driver": "local", "Labels": labels}, false, ""); err != nil {
		t.Fatal(err)
	}
	removed := false
	t.Cleanup(func() {
		if removed {
			return
		}
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := writer.sendResource(cleanup, http.MethodDelete, "/volumes/"+name+"?force=false", nil, false, ""); err != nil {
			t.Error(err)
		}
	})
	plan, err := preflight("database")
	if err != nil {
		t.Fatal(err)
	}
	manifest, ok := plan.composeVolumeCatalogManifest()
	if !ok || manifest.Name != name {
		t.Fatal("catalog plan did not expose the resolved physical volume")
	}
	op := Operation{OperationInput: OperationInput{ID: "cleanup", Plan: *plan}}
	revoked := cfg
	revoked.ComposeCatalog = nil
	allow := func(context.Context) error { return nil }
	if state, sent, err := removeComposeVolumeOperation(ctx, revoked, op, true, allow); state != "" || sent || !errors.Is(err, ErrConflict) {
		t.Fatalf("withdrawn volume remained writable: %q %t %v", state, sent, err)
	}
	if state, sent, err := removeComposeVolumeOperation(ctx, cfg, op, true, allow); state != "absent" || !sent || err != nil {
		t.Fatalf("approved volume cleanup: %q %t %v", state, sent, err)
	}
	removed = true
	if state, sent, err := removeComposeVolumeOperation(ctx, revoked, op, false, nil); state != "absent" || sent || err != nil {
		t.Fatalf("only observe an approved removal after withdrawal: %q %t %v", state, sent, err)
	}
}
