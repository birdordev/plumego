package localruntime

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func TestLiveComposeCatalogLifecycle(t *testing.T) {
	socket, engine := os.Getenv("CMP_TEST_COMPOSE_CATALOG_SOCKET"), os.Getenv("CMP_TEST_COMPOSE_CATALOG_ENGINE")
	binary, image := os.Getenv("CMP_TEST_COMPOSE_CATALOG_BINARY"), os.Getenv("CMP_TEST_COMPOSE_CATALOG_IMAGE")
	if socket == "" || engine == "" || binary == "" || image == "" {
		t.Skip("set the private socket, identity, Compose binary and pinned image of a disposable engine")
	}
	ctx := t.Context()
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	project := "catalog-" + strings.ToLower(rand.Text())
	port := retirementFixturePort(t)
	cfg := collectorConfig{OperationWorkers: 1, Docker: &dockerSource{Socket: socket, EngineID: engine, Projects: []string{project}}}
	for _, release := range []struct {
		version, title string
		actions        []string
	}{
		{"v1", "Catalog before upgrade", []string{"install", "start", "stop", "rollback"}},
		{"v2", "Catalog after upgrade", []string{"recreate"}},
	} {
		bundle, err := delivery.PrepareCompose(delivery.Application{
			Name: project, Version: release.version, Template: "static-site", Title: release.title,
			Image: image, Port: 8080, HealthPath: "/readyz",
		}, delivery.ComposeTarget{Binary: binary, Socket: socket, EngineID: engine, Port: port}, root)
		if err != nil {
			t.Fatal(err)
		}
		cfg.ComposeProfiles = append(cfg.ComposeProfiles, bundle.Profile)
		cfg.ComposeCatalog = append(cfg.ComposeCatalog, composeCatalogEntry{
			Bundle: filepath.Join(filepath.Dir(bundle.Profile), "bundle.json"), Actions: release.actions,
		})
	}
	client, closeClient, err := localDockerClient(socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeClient)
	probe := ComposeProfile{Socket: socket, EngineID: engine}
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
		targets, paths, err := composeCatalogEntries(ctx, cfg)
		if err != nil || len(targets) != 5 {
			t.Fatalf("load Compose catalog (%d targets): %v", len(targets), err)
		}
		key := composeCatalogKey(project, version, action)
		input := composeCatalogInput{ID: version + "-" + action, Profile: key, Generation: targets[key].Generation}
		plan, err := prepareComposeCatalog(ctx, cfg, input, targets[key], paths[key])
		if err != nil {
			t.Fatalf("preflight %s/%s: %v", version, action, err)
		}
		m, valid := plan.composeCatalogManifest()
		if !valid || m.Target.Version != version || len(m.Images) != 1 || m.Images[0].Reference != image {
			t.Fatalf("unexpected Compose catalog manifest: %+v", m)
		}
		return Operation{OperationInput: OperationInput{ID: input.ID, Plan: *plan}}
	}
	status := func(config collectorConfig, op Operation, execute bool, gate operationGate, want string, changed, failure bool) {
		t.Helper()
		state, sent, err := composeOperation(ctx, config, op, execute, gate)
		if state != want || sent != changed || (err != nil) != failure {
			t.Fatalf("%s execution = %q %t %v, want %q %t error=%t", op.ID, state, sent, err, want, changed, failure)
		}
	}
	contents := func(label string) {
		t.Helper()
		containers, err := composeContainers(ctx, client, project)
		if err != nil || len(containers) != 1 {
			t.Fatalf("inspect catalog project: %v", err)
		}
		body, err := exec.CommandContext(ctx, "docker", "--host", "unix://"+socket, "exec", containers[0].ID,
			"python", "-c", "from urllib.request import urlopen; print(urlopen('http://127.0.0.1:8080/').read().decode())").CombinedOutput()
		if err != nil || !strings.Contains(string(body), label) {
			t.Fatalf("read back %q: %v %s", label, err, body)
		}
	}
	approve := func(context.Context) error { return nil }
	install := prepare("v1", "install")
	status(cfg, install, true, func(context.Context) error { return errors.New("lease revoked") }, "", false, true)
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
	status(cfg, prepare("v2", "recreate"), true, approve, "running", true, false)
	contents("Catalog after upgrade")
	rollback := prepare("v1", "rollback")
	status(cfg, rollback, true, approve, "running", true, false)
	contents("Catalog before upgrade")
	status(cfg, rollback, false, nil, "running", false, false)
}
