package localruntime

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func TestLiveComposeCatalogStopsPullingAfterAuthorizationLoss(t *testing.T) {
	profilePath := os.Getenv("CMP_TEST_PODMAN_PRIVATE_RESOURCE_PROFILE")
	binary := os.Getenv("CMP_TEST_COMPOSE_CATALOG_BINARY")
	nextImage := os.Getenv("CMP_TEST_COMPOSE_CATALOG_NEXT_IMAGE")
	if profilePath == "" || binary == "" || nextImage == "" {
		t.Skip("requires rootless Podman, Compose and two uncached pinned images in a private test registry")
	}
	cfg := collectorConfig{OperationWorkers: 1}
	engine, err := cfg.openResourceEngine(profilePath, "podman")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(engine.close)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	checkLiveRootlessPodman(t, ctx, ComposeProfile{Socket: engine.Socket, Runtime: "podman"})
	image := engine.Images["application"]
	if image == nextImage || !validPinnedResourceImage(nextImage) || engine.RegistryCredentials[registryAuthority(nextImage)] == "" {
		t.Fatal("the second image needs a distinct pinned reference and a matching registry binding")
	}
	project := "pull-lease-" + strings.ToLower(rand.Text())
	volume := project + "-credentials"
	workspace := t.TempDir()
	if err := os.Chmod(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	bundle, err := delivery.PrepareCompose(delivery.Application{
		Name: project, Version: "v1", Template: "web-postgres", Image: image, Port: 8080, HealthPath: "/readyz",
		Database: &delivery.Database{Image: nextImage, Name: "fixture", User: "fixture", Credentials: volume},
	}, delivery.ComposeTarget{Runtime: "podman", Binary: binary, Socket: engine.Socket, EngineID: engine.EngineID, Port: retirementFixturePort(t)}, workspace)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ComposeProfiles = []string{bundle.Profile}
	cfg.ComposeCatalog = []composeCatalogEntry{{
		Bundle: filepath.Join(filepath.Dir(bundle.Profile), "bundle.json"), Actions: []string{"install"},
		RegistryCredentials: engine.RegistryCredentials,
	}}
	cfg.PodmanCompose = []podmanComposeSource{{Socket: engine.Socket, EngineID: engine.EngineID, Projects: []string{project}}}
	if err := engine.sendResource(ctx, "POST", "/volumes/create", map[string]string{"Name": volume, "Driver": "local"}, false, ""); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if err := engine.sendResource(cleanup, "DELETE", "/volumes/"+volume+"?force=false", nil, false, ""); err != nil {
			t.Error(err)
		}
	})
	targets, entries, err := composeCatalogEntries(ctx, cfg)
	if err != nil || len(targets) != 1 {
		t.Fatalf("publish catalog: %d targets, %v", len(targets), err)
	}
	key := testComposeCatalogKey(project, "v1", "install", "podman", engine.EngineID, "")
	input := composeCatalogInput{ID: "00000000-0000-4000-8000-000000000001", Profile: key, Generation: targets[key].Generation}
	plan, err := prepareComposeCatalog(ctx, cfg, input, targets[key], entries[key])
	if err != nil {
		t.Fatal(err)
	}
	manifest, valid := plan.composeCatalogManifest()
	if !valid || len(manifest.PullImages) != 2 {
		t.Fatal("preflight did not bind two missing images")
	}
	op := Operation{OperationInput: OperationInput{ID: "pull-lease", Plan: *plan}}
	withdrawn := errors.New("fixture approval withdrawn")
	state, sent, evidence, err := composeOperation(ctx, cfg, op, true, func(context.Context) error { return withdrawn })
	if state != "" || sent || evidence != nil || !errors.Is(err, withdrawn) {
		t.Fatalf("first pull denial: state=%q sent=%t err=%v", state, sent, err)
	}
	for _, pending := range manifest.Images {
		if _, err := readComposeCatalogImage(ctx, engine.client, pending.Reference); !errors.Is(err, errDockerAbsent) {
			t.Fatalf("first pull denial prepared an image: %v", err)
		}
	}
	calls := 0
	allowOne := func(context.Context) error {
		calls++
		if calls > 1 {
			return withdrawn
		}
		return nil
	}
	state, sent, evidence, err = composeOperation(ctx, cfg, op, true, allowOne)
	if state != composeImagePreparationFailed || !sent || evidence != nil || !errors.Is(err, withdrawn) || calls != 2 {
		t.Fatalf("partial preparation: state=%q sent=%t calls=%d err=%v", state, sent, calls, err)
	}
	if _, err := readComposeCatalogImage(ctx, engine.client, manifest.Images[0].Reference); err != nil {
		t.Fatalf("first authorized pull was not visible: %v", err)
	}
	if _, err := readComposeCatalogImage(ctx, engine.client, manifest.Images[1].Reference); !errors.Is(err, errDockerAbsent) {
		t.Fatalf("second image was pulled after approval withdrawal: %v", err)
	}
	if err := verifyComposeProjectEmpty(ctx, engine.client, project); err != nil {
		t.Fatalf("approval withdrawal allowed deployment: %v", err)
	}
	plan, err = prepareComposeCatalog(ctx, cfg, input, targets[key], entries[key])
	if err != nil {
		t.Fatal(err)
	}
	resumed, valid := plan.composeCatalogManifest()
	if !valid || len(resumed.PullImages) != 1 {
		t.Fatal("the new plan did not reuse the cached image")
	}
	op = Operation{OperationInput: OperationInput{ID: "pull-final", Plan: *plan}}
	calls = 0
	state, sent, evidence, err = composeOperation(ctx, cfg, op, true, allowOne)
	if state != composeImagePreparationFailed || !sent || evidence != nil || !errors.Is(err, withdrawn) || calls != 2 {
		t.Fatalf("approval withdrawal before deployment: state=%q sent=%t calls=%d err=%v", state, sent, calls, err)
	}
	if _, err := readComposeCatalogImage(ctx, engine.client, manifest.Images[1].Reference); err != nil {
		t.Fatalf("second image was not visible after the newly authorized pull: %v", err)
	}
	if err := verifyComposeProjectEmpty(ctx, engine.client, project); err != nil {
		t.Fatalf("deployment started after final approval withdrawal: %v", err)
	}
}
