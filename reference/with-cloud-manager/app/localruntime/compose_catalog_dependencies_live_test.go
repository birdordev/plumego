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

func TestLiveComposeRejectsVolumeReplacementDuringAuthorization(t *testing.T) {
	socket := os.Getenv("CMP_TEST_COMPOSE_CATALOG_SOCKET")
	binary := os.Getenv("CMP_TEST_COMPOSE_CATALOG_BINARY")
	image := os.Getenv("CMP_TEST_COMPOSE_CATALOG_IMAGE")
	if socket == "" || binary == "" || image == "" {
		t.Skip("requires a disposable rootless Podman engine, Compose and a preloaded pinned image")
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
	project := "dependency-" + strings.ToLower(rand.Text())
	checkLiveRootlessPodman(t, ctx, ComposeProfile{Socket: socket, Runtime: "podman", EngineID: engine})
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	volume := project + "-credentials"
	bundle, err := delivery.PrepareCompose(delivery.Application{
		Name: project, Version: "v1", Template: "web-postgres", Image: image, Port: 8080, HealthPath: "/readyz",
		Database: &delivery.Database{Image: image, Name: "fixture", User: "fixture", Credentials: volume},
	}, delivery.ComposeTarget{Runtime: "podman", Binary: binary, Socket: socket, EngineID: engine, Port: 18881}, root)
	if err != nil {
		t.Fatal(err)
	}
	cfg := collectorConfig{
		ComposeProfiles: []string{bundle.Profile},
		ComposeCatalog: []composeCatalogEntry{{
			Bundle: filepath.Join(filepath.Dir(bundle.Profile), "bundle.json"), Actions: []string{"install"},
		}},
		PodmanCompose:    []podmanComposeSource{{Socket: socket, EngineID: engine, Projects: []string{project}}},
		OperationWorkers: 1, OperationJournal: filepath.Join(root, "journal"),
	}
	targets, entries, err := composeCatalogEntries(ctx, cfg)
	if err != nil || len(targets) != 1 {
		t.Fatalf("publish deployment: %d %v", len(targets), err)
	}
	key := testComposeCatalogKey(project, "v1", "install", "podman", engine, "")
	target := targets[key]
	input := composeCatalogInput{ID: "00000000-0000-4000-8000-000000000001", Profile: key, Generation: target.Generation}
	writer := resourceEngine{client: client}
	createVolume := func(call context.Context) error {
		return writer.sendResource(call, http.MethodPost, "/volumes/create",
			map[string]string{"Name": volume, "Driver": "local"}, false, "")
	}
	removeVolume := func(call context.Context) error {
		return writer.sendResource(call, http.MethodDelete, "/volumes/"+volume+"?force=false", nil, false, "")
	}
	if err := createVolume(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := removeVolume(cleanup); err != nil {
			t.Error(err)
		}
	})
	plan, err := prepareComposeCatalog(ctx, cfg, input, target, entries[key])
	if err != nil {
		t.Fatal(err)
	}
	before, err := readEngineVolume(ctx, client, "podman", volume)
	if err != nil {
		t.Fatal(err)
	}
	op := Operation{OperationInput: OperationInput{ID: "install", Plan: *plan}}
	authorize := func(call context.Context) error {
		if err := removeVolume(call); err != nil {
			return err
		}
		return createVolume(call)
	}
	state, sent, evidence, err := composeOperation(ctx, cfg, op, true, authorize)
	if state != "" || sent || evidence != nil || !errors.Is(err, ErrConflict) || operationFailurePhases(err) != "readback" {
		t.Fatalf("deployment was not stopped by the final dependency read: %q %t %v", state, sent, err)
	}
	after, err := readEngineVolume(ctx, client, "podman", volume)
	if err != nil || after.CreatedAt.Equal(before.CreatedAt) {
		t.Fatalf("external volume did not change during authorization: %v", err)
	}
	if err := verifyComposeProjectEmpty(ctx, client, project); err != nil {
		t.Fatalf("deployment mutated the project after dependency replacement: %v", err)
	}
}
