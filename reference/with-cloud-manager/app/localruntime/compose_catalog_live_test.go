package localruntime

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func TestLiveComposeCatalogLifecycle(t *testing.T) {
	socket, engine := os.Getenv("CMP_TEST_COMPOSE_CATALOG_SOCKET"), os.Getenv("CMP_TEST_COMPOSE_CATALOG_ENGINE")
	binary, image := os.Getenv("CMP_TEST_COMPOSE_CATALOG_BINARY"), os.Getenv("CMP_TEST_COMPOSE_CATALOG_IMAGE")
	runtime := os.Getenv("CMP_TEST_COMPOSE_CATALOG_RUNTIME")
	requireRootless := os.Getenv("CMP_TEST_COMPOSE_CATALOG_REQUIRE_ROOTLESS") == "1"
	if !delivery.ValidComposeRuntime(runtime) {
		t.Fatal("unknown Compose fixture runtime")
	}
	if requireRootless && (runtime != "podman" || socket == "" || engine == "" || binary == "" || image == "" ||
		os.Getenv("CMP_TEST_COMPOSE_CATALOG_NEXT_IMAGE") == "" || os.Getenv("CMP_TEST_COMPOSE_CATALOG_REGISTRY") == "") {
		t.Fatal("rootless private registry acceptance requires the Podman socket, engine, Compose binary, two pinned images and credentials")
	}
	if socket == "" || engine == "" || binary == "" || image == "" {
		t.Skip("set the private socket, identity, Compose binary and pinned image of a disposable engine")
	}
	ctx := t.Context()
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	client, closeClient, err := localDockerClient(socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeClient)
	if engine == "auto" {
		engine, err = runtimeIdentity(ctx, client, normalizedComposeRuntime(runtime))
		if err != nil {
			t.Fatal(err)
		}
	}
	project := "catalog-" + strings.ToLower(rand.Text())
	port := retirementFixturePort(t)
	cfg := collectorConfig{OperationWorkers: 1}
	if runtime == "podman" {
		cfg.PodmanCompose = []podmanComposeSource{{Socket: socket, EngineID: engine, Projects: []string{project}}}
	} else {
		cfg.Docker = &dockerSource{Socket: socket, EngineID: engine, Projects: []string{project}}
	}
	currentImage, credentials := liveComposeCatalogRegistry(t, root, image)
	releases := []struct {
		version, title, image string
		actions               []string
	}{
		{"v1", "Catalog before upgrade", image, []string{"install", "start", "stop", "rollback"}},
		{"v2", "Catalog after upgrade", currentImage, []string{"recreate"}},
	}
	badImage := os.Getenv("CMP_TEST_COMPOSE_CATALOG_FAILED_IMAGE")
	if badImage != "" {
		releases = append(releases, struct {
			version, title, image string
			actions               []string
		}{"v3", "Broken catalog release", badImage, []string{"recreate"}})
	}
	for _, release := range releases {
		bundle, err := delivery.PrepareCompose(delivery.Application{
			Name: project, Version: release.version, Template: "static-site", Title: release.title,
			Image: release.image, Port: 8080, HealthPath: "/readyz",
		}, delivery.ComposeTarget{Runtime: runtime, Binary: binary, Socket: socket, EngineID: engine, Port: port}, root)
		if err != nil {
			t.Fatal(err)
		}
		cfg.ComposeProfiles = append(cfg.ComposeProfiles, bundle.Profile)
		cfg.ComposeCatalog = append(cfg.ComposeCatalog, composeCatalogEntry{
			Bundle: filepath.Join(filepath.Dir(bundle.Profile), "bundle.json"), Actions: release.actions, RegistryCredentials: credentials,
		})
	}
	probe := ComposeProfile{Runtime: runtime, Socket: socket, EngineID: engine}
	if requireRootless {
		checkLiveRootlessPodman(t, ctx, probe)
	}
	if err := probe.verifyEngine(ctx, client); err != nil {
		t.Fatal(err)
	}
	cleanupProfile, err := findComposeProfile(cfg, OperationPlan{Kind: "compose", Target: project, Version: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if _, err := cleanupProfile.run(cleanup, "down", "--timeout", "2"); err != nil {
			t.Error(err)
		}
	})
	prepare := func(version, action string) Operation {
		t.Helper()
		targets, entries, err := composeCatalogEntries(ctx, cfg)
		if err != nil || len(targets) != 3+len(releases) {
			t.Fatalf("load Compose catalog (%d targets): %v", len(targets), err)
		}
		key := testComposeCatalogKey(project, version, action, runtime, engine, "")
		input := composeCatalogInput{ID: version + "-" + action, Profile: key, Generation: targets[key].Generation,
			ProjectScope: &composeProjectScope{Project: project, Runtime: normalizedComposeRuntime(runtime), EngineSHA256: digest([]byte(engine))}}
		plan, err := prepareComposeCatalog(ctx, cfg, input, targets[key], entries[key])
		if err != nil {
			t.Fatalf("preflight %s/%s: %v", version, action, err)
		}
		m, valid := plan.composeCatalogManifest()
		expectedImage := image
		switch version {
		case "v2":
			expectedImage = currentImage
		case "v3":
			expectedImage = badImage
		}
		if !valid || m.Diff == nil || m.Target.Version != version || len(m.Images) != 1 || m.Images[0].Reference != expectedImage {
			t.Fatalf("unexpected Compose catalog manifest: %+v", m)
		}
		switch action {
		case "install":
			if m.Diff.Baseline != "initial" || len(m.Diff.Changes) == 0 {
				t.Fatal("initial deployment did not show the configuration that will be added")
			}
		case "recreate", "rollback":
			before, after := "Catalog before upgrade", "Catalog after upgrade"
			prior := "v1"
			if version == "v3" {
				before, after, prior = after, "Broken catalog release", "v2"
			}
			if action == "rollback" {
				before, after, prior = after, before, "v2"
				if badImage != "" {
					before, prior = "Broken catalog release", "v3"
				}
			}
			changed := composeConfigChange{Path: "/services/web/environment/SITE_TITLE", Change: "changed", Before: before, After: after}
			if m.Diff.Baseline != "verified" || m.Diff.CurrentVersion != prior || !slices.Contains(m.Diff.Changes, changed) {
				t.Fatalf("wrong verified configuration diff for %s: %+v", action, m.Diff)
			}
		}
		return Operation{OperationInput: OperationInput{ID: input.ID, Plan: *plan}}
	}
	status := func(config collectorConfig, op Operation, execute bool, gate operationGate, want string, changed, failure bool) {
		t.Helper()
		state, sent, evidence, err := composeOperation(ctx, config, op, execute, gate)
		if state != want || sent != changed || (err != nil) != failure {
			t.Fatalf("%s execution = %q %t %v, want %q %t error=%t", op.ID, state, sent, err, want, changed, failure)
		}
		if want == "running" || want == "stopped" || want == composeDeploymentFailed {
			approved, valid := op.Plan.composeCatalogManifest()
			if !valid || !evidence.valid(approved, want) {
				t.Fatalf("terminal %s operation did not include verified runtime evidence", op.ID)
			}
		} else if evidence != nil {
			t.Fatalf("unverified Compose operation emitted terminal evidence: %s", op.ID)
		}
	}
	contents := func(label string) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:"+strconv.Itoa(port)+"/", nil)
		if err != nil {
			t.Fatal(err)
		}
		response, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("read back published version %q: %v", label, err)
		}
		body, err := io.ReadAll(io.LimitReader(response.Body, 4096))
		if err := errors.Join(err, response.Body.Close()); err != nil || response.StatusCode != http.StatusOK || !strings.Contains(string(body), label) {
			t.Fatalf("read back published version %q: HTTP %d %q %v", label, response.StatusCode, body, err)
		}
	}
	approve := func(context.Context) error { return nil }
	install := prepare("v1", "install")
	if len(credentials) != 0 {
		assertLiveComposeMissingImage(t, client, install.Plan, image)
	}
	status(cfg, install, true, func(context.Context) error { return errors.New("lease revoked") }, "", false, true)
	if len(credentials) != 0 {
		assertLiveComposeMissingImage(t, client, install.Plan, image)
	}
	if err := verifyComposeProjectEmpty(ctx, client, project); err != nil {
		t.Fatalf("preflight or denied operation dispatched: %v", err)
	}
	if out := os.Getenv("CMP_TEST_COMPOSE_CATALOG_PLAN_FILE"); out != "" {
		body, err := json.Marshal(install.Plan)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(out, body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	status(cfg, install, true, approve, "running", true, false)
	contents("Catalog before upgrade")
	revoke := cfg
	revoke.ComposeCatalog = nil
	status(revoke, install, false, nil, "running", false, false)

	stale := prepare("v2", "recreate")
	status(revoke, stale, true, approve, "", false, true)
	stop := prepare("v1", "stop")
	status(cfg, stop, true, approve, "stopped", true, false)
	status(cfg, stale, true, approve, "", false, true)
	status(cfg, prepare("v1", "start"), true, approve, "running", true, false)
	upgrade := prepare("v2", "recreate")
	authorizeUpgrade := approve
	if len(credentials) != 0 {
		assertLiveComposeMissingImage(t, client, upgrade.Plan, currentImage)
		path := credentials[registryAuthority(currentImage)]
		var accepted registryCredential
		if err := delivery.DecodeFile(path, &accepted); err != nil {
			t.Fatal(err)
		}
		rejected := accepted
		rejected.Password = rand.Text()
		writeEngineRegistryCredential(t, path, rejected)
		status(cfg, upgrade, true, approve, composeImagePreparationFailed, true, true)
		contents("Catalog before upgrade")
		assertLiveComposeMissingImage(t, client, upgrade.Plan, currentImage)
		rotate := path + ".next"
		writeEngineRegistryCredential(t, rotate, accepted)
		rotated := false
		authorizeUpgrade = func(context.Context) error {
			if rotated {
				return nil
			}
			if err := os.Rename(rotate, path); err != nil {
				return err
			}
			rotated = true
			return nil
		}
		upgrade.ID = "recreate-after-rotation"
	}
	status(cfg, upgrade, true, authorizeUpgrade, "running", true, false)
	contents("Catalog after upgrade")
	if badImage != "" {
		status(cfg, prepare("v3", "recreate"), true, approve, composeDeploymentFailed, true, true)
	}
	if len(credentials) != 0 {
		writer := resourceEngine{client: client}
		if err := writer.mutate(ctx, engineResourceTarget{kind: "image", name: image}, engineResourceState{}, "", false, ""); err != nil {
			t.Fatalf("evict isolated image before rollback: %v", err)
		}
	}
	rollback := prepare("v1", "rollback")
	if len(credentials) != 0 {
		assertLiveComposeMissingImage(t, client, rollback.Plan, image)
	}
	status(cfg, rollback, true, approve, "running", true, false)
	contents("Catalog before upgrade")
	status(cfg, rollback, false, nil, "running", false, false)
}

func liveComposeCatalogRegistry(t *testing.T, root, image string) (string, map[string]string) {
	t.Helper()
	next, credentialFile := os.Getenv("CMP_TEST_COMPOSE_CATALOG_NEXT_IMAGE"), os.Getenv("CMP_TEST_COMPOSE_CATALOG_REGISTRY")
	if next == "" && credentialFile == "" {
		return image, nil
	}
	authority := registryAuthority(image)
	if next == image || authority == "" || authority != registryAuthority(next) {
		t.Fatal("private registry verification requires two different pinned images at the same registry")
	}
	var credential registryCredential
	if err := delivery.DecodeFile(credentialFile, &credential); err != nil || credential.Registry != authority {
		t.Fatal("missing or misbound dedicated registry credential")
	}
	path := filepath.Join(root, "registry.json")
	writeEngineRegistryCredential(t, path, credential)
	return next, map[string]string{authority: path}
}

func assertLiveComposeMissingImage(t *testing.T, client *http.Client, plan OperationPlan, reference string) {
	t.Helper()
	m, valid := plan.composeCatalogManifest()
	if !valid || len(m.PullImages) != 1 || m.PullImages[0] != "web" {
		t.Fatal("private image is missing from the approval preview")
	}
	if _, err := readComposeCatalogImage(t.Context(), client, reference); !errors.Is(err, errDockerAbsent) {
		t.Fatalf("unapproved image reached the engine: %v", err)
	}
}
