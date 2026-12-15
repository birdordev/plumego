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

func TestLiveComposeConfigurationRevision(t *testing.T) {
	socket := os.Getenv("CMP_TEST_COMPOSE_CATALOG_SOCKET")
	binary := os.Getenv("CMP_TEST_COMPOSE_CATALOG_BINARY")
	image := os.Getenv("CMP_TEST_COMPOSE_CATALOG_IMAGE")
	runtime := os.Getenv("CMP_TEST_COMPOSE_CATALOG_RUNTIME")
	if socket == "" || binary == "" || image == "" {
		t.Skip("set the disposable engine socket, Compose binary and digest-pinned Python image")
	}
	ctx := t.Context()
	engine, err := NativeEngineIdentity(ctx, normalizedComposeRuntime(runtime), socket)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	revisions := privateComposeRevisionTestRoot(t, root)
	project := "edit-" + strings.ToLower(rand.Text())
	app := delivery.Application{Name: project, Version: "v1", Template: "static-site", Title: "Original site title",
		Image: image, Port: 8080, HealthPath: "/readyz"}
	target := delivery.ComposeTarget{Runtime: runtime, EngineID: engine, Binary: binary, Socket: socket, Port: retirementFixturePort(t)}
	bundle, err := delivery.PrepareCompose(app, target, root)
	if err != nil {
		t.Fatal(err)
	}
	entry := composeCatalogEntry{Bundle: filepath.Join(filepath.Dir(bundle.Profile), "bundle.json"),
		Actions: []string{"install", "start", "stop", "recreate", "rollback"}, ConfigurationRoot: revisions}
	cfg := collectorConfig{ComposeCatalog: []composeCatalogEntry{entry}, ComposeProfiles: []string{bundle.Profile}}
	if runtime == "podman" {
		cfg.PodmanCompose = []podmanComposeSource{{Socket: socket, EngineID: engine, Projects: []string{project}}}
	} else {
		cfg.Docker = &dockerSource{Socket: socket, EngineID: engine, Projects: []string{project}}
	}
	base, err := findComposeProfile(cfg, OperationPlan{Kind: "compose", Target: project, Version: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if _, err := base.run(ctx, "down", "--timeout", "2"); err != nil {
			t.Error(err)
		}
	})
	prepare := func(action, version string, draft *delivery.ComposeDraft) Operation {
		t.Helper()
		targets, entries, err := composeCatalogEntries(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		key := testComposeCatalogKey(project, version, action, runtime, engine, "")
		id := strings.ToLower(rand.Text())
		work := composeCatalogInput{ID: id, Profile: key, Generation: targets[key].Generation, Draft: draft}
		plan, err := prepareComposeCatalog(ctx, cfg, work, targets[key], entries[key])
		if err != nil {
			t.Fatalf("prepare %s: %v", action, err)
		}
		if !work.matchesCatalogPlan(targets, *plan) {
			t.Fatal("preview does not bind to its published catalog")
		}
		return Operation{OperationInput: OperationInput{ID: id, Plan: *plan}}
	}
	run := func(config collectorConfig, op Operation, execute bool, gate operationGate, want string, failure bool) bool {
		t.Helper()
		state, changed, evidence, err := composeOperation(ctx, config, op, execute, gate)
		if state != want || failure != (err != nil) {
			t.Fatalf("execute %s/%s: state=%s changed=%v evidence=%+v err=%v", op.Plan.Action, op.Plan.Version, state, changed, evidence, err)
		}
		if !failure && evidence == nil {
			t.Fatal("successful edit operation has no runtime readback")
		}
		return changed
	}
	approve := func(context.Context) error { return nil }
	run(cfg, prepare("install", "v1", nil), true, approve, "running", false)
	draft := delivery.ComposeDraft{Title: "First approved edit", Tuning: delivery.ComposeTuning{
		Web: delivery.ComposeServiceTuning{CPUMillis: 500, MemoryMiB: 128, Restart: "on-failure"},
	}}
	edit := prepare("recreate", "v1", &draft)
	m, valid := edit.Plan.composeCatalogManifest()
	if !valid || m.Edit == nil || m.Diff.CurrentVersion != "v1" || !delivery.IsComposeRevision(edit.Plan.Version) {
		t.Fatalf("wrong revision plan %+v", m)
	}
	if changed := run(cfg, edit, true, func(context.Context) error { return ErrConflict }, "", true); changed {
		t.Fatal("denied edit reported a write")
	}
	versions, err := delivery.ComposeRevisionVersions(revisions, project)
	if err != nil || len(versions) != 0 {
		t.Fatalf("preview or denied execution wrote a revision: %+v %v", versions, err)
	}
	revoked := cfg
	revoked.ComposeCatalog = append([]composeCatalogEntry(nil), cfg.ComposeCatalog...)
	revoked.ComposeCatalog[0].Actions = []string{"start", "stop", "rollback"}
	if run(revoked, edit, true, approve, "", true) {
		t.Fatal("revoked policy dispatched")
	}
	if file := os.Getenv("CMP_TEST_COMPOSE_EDIT_PLAN"); file != "" {
		data, err := json.Marshal(edit.Plan)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	run(cfg, edit, true, approve, "running", false)
	run(cfg, edit, false, nil, "running", false)
	assertLiveComposeSettings(t, socket, project, draft)
	second := draft
	second.Title = "Second approved edit"
	second.Tuning.Web.MemoryMiB = 192
	update := prepare("recreate", "v1", &second)
	next, ok := update.Plan.composeCatalogManifest()
	if !ok || next.Diff.CurrentVersion != edit.Plan.Version {
		t.Fatal("the second edit did not use the live generated revision as baseline")
	}
	run(cfg, prepare("stop", edit.Plan.Version, nil), true, approve, "stopped", false)
	if run(cfg, update, true, approve, "", true) {
		t.Fatal("a change to the live baseline did not block a stale edit")
	}
	run(cfg, prepare("start", edit.Plan.Version, nil), true, approve, "running", false)
	run(cfg, prepare("recreate", "v1", &second), true, approve, "running", false)
	assertLiveComposeSettings(t, socket, project, second)
	run(cfg, prepare("rollback", edit.Plan.Version, nil), true, approve, "running", false)
	assertLiveComposeSettings(t, socket, project, draft)
}

func privateComposeRevisionTestRoot(t *testing.T, root string) string {
	t.Helper()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	revisions := filepath.Join(root, "revisions")
	if err := os.Mkdir(revisions, 0700); err != nil {
		t.Fatal(err)
	}
	return revisions
}

func assertLiveComposeSettings(t *testing.T, socket, project string, draft delivery.ComposeDraft) {
	t.Helper()
	ctx := t.Context()
	client, closeClient, err := localDockerClient(socket)
	if err != nil {
		t.Fatal(err)
	}
	defer closeClient()
	containers, err := composeContainers(ctx, client, project)
	if err != nil || len(containers) != 1 {
		t.Fatalf("read edited site: %v", err)
	}
	var inspect struct {
		HostConfig struct {
			NanoCpus      int64
			CpuQuota      int64
			CpuPeriod     int64
			Memory        int64
			RestartPolicy struct{ Name string }
		}
	}
	if err := dockerGet(ctx, client, "http://docker", "/containers/"+containers[0].ID+"/json", "", &inspect); err != nil {
		t.Fatal(err)
	}
	tuning := draft.Tuning.Web
	cpu := inspect.HostConfig.NanoCpus
	if cpu == 0 && inspect.HostConfig.CpuPeriod > 0 {
		cpu = inspect.HostConfig.CpuQuota * 1_000_000_000 / inspect.HostConfig.CpuPeriod
	}
	if cpu != int64(tuning.CPUMillis)*1_000_000 || inspect.HostConfig.Memory != int64(tuning.MemoryMiB)<<20 ||
		inspect.HostConfig.RestartPolicy.Name != tuning.Restart {
		t.Fatalf("unexpected service settings %+v", inspect.HostConfig)
	}
	out, err := exec.CommandContext(ctx, "docker", "--host", "unix://"+socket, "exec", containers[0].ID, "python", "-c",
		"from urllib.request import urlopen; print(urlopen('http://127.0.0.1:8080/').read().decode())").Output()
	if err != nil || !strings.Contains(string(out), draft.Title) {
		t.Fatal(errors.Join(errors.New("approved title was not served"), err))
	}
}
