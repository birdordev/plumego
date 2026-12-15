package localruntime

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func TestLiveComposeCatalogUninstall(t *testing.T) {
	socket, binary := os.Getenv("CMP_UNINSTALL_SOCKET"), os.Getenv("CMP_UNINSTALL_COMPOSE")
	web, pg := os.Getenv("CMP_UNINSTALL_WEB"), os.Getenv("CMP_UNINSTALL_POSTGRES")
	runtime := os.Getenv("CMP_UNINSTALL_RUNTIME")
	if socket == "" || binary == "" || web == "" || pg == "" {
		t.Skip("requires a disposable engine, Compose and pinned nginx and PostgreSQL images")
	}
	ctx := t.Context()
	engine, err := NativeEngineIdentity(ctx, normalizedComposeRuntime(runtime), socket)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	project := "uninstall-" + strings.ToLower(rand.Text())
	secret, data, peer := project+"-credentials", project+"-database", project+"-foreign"
	holder := project + "-volume-holder"
	memoryVolume := os.Getenv("CMP_UNINSTALL_TMPFS") == "1"
	stoppedFixture := os.Getenv("CMP_UNINSTALL_STAGED") == "1"
	if memoryVolume && stoppedFixture {
		t.Fatal("select one disposable volume fixture")
	}
	docker := func(ctx context.Context, args ...string) ([]byte, error) {
		return exec.CommandContext(ctx, "docker", append([]string{"--host", "unix://" + socket}, args...)...).CombinedOutput()
	}
	run := func(args ...string) string {
		t.Helper()
		output, err := docker(ctx, args...)
		if err != nil {
			t.Fatalf("fixture engine command %s: %v %s", args[0], err, output)
		}
		return strings.TrimSpace(string(output))
	}
	run("volume", "create", secret)
	app := delivery.Application{Name: project, Version: "v1", Template: "web-postgres", Image: web, Port: 8080, HealthPath: "/index.html",
		Database: &delivery.Database{Image: pg, Name: "fixture", User: "fixture", Credentials: secret}}
	bundle, err := delivery.PrepareCompose(app, delivery.ComposeTarget{Runtime: runtime, EngineID: engine,
		Binary: binary, Socket: socket, Port: retirementFixturePort(t)}, root)
	if err != nil {
		t.Fatal(err)
	}
	cfg := collectorConfig{ComposeProfiles: []string{bundle.Profile},
		ComposeCatalog: []composeCatalogEntry{{Bundle: filepath.Join(filepath.Dir(bundle.Profile), "bundle.json"),
			Actions: []string{"install", "stop", "uninstall"}}},
	}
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
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		for _, name := range []string{peer, project + "-readback", holder} {
			if _, err := docker(ctx, "inspect", name); err == nil {
				if output, err := docker(ctx, "rm", "-f", name); err != nil {
					t.Errorf("remove test container: %v %s", err, output)
				}
			}
		}
		if _, err := base.run(ctx, "down", "--timeout", "2"); err != nil {
			t.Error(err)
		}
		for _, name := range []string{data, secret} {
			if _, err := docker(ctx, "volume", "inspect", name); err == nil {
				if output, err := docker(ctx, "volume", "rm", name); err != nil {
					t.Errorf("remove test volume: %v %s", err, output)
				}
			}
		}
	})
	run("run", "--rm", "--network", "none", "-v", secret+":/credentials", "--entrypoint", "sh", pg,
		"-c", "printf %s fixture-only >/credentials/password; chmod 444 /credentials/password")
	prepare := func(action string) (Operation, error) {
		t.Helper()
		targets, entries, err := composeCatalogEntries(ctx, cfg)
		if err != nil {
			return Operation{}, err
		}
		key := testComposeCatalogKey(project, app.Version, action, runtime, engine, "")
		input := composeCatalogInput{ID: strings.ToLower(rand.Text()), Profile: key, Generation: targets[key].Generation}
		plan, err := prepareComposeCatalog(ctx, cfg, input, targets[key], entries[key])
		if err != nil {
			return Operation{}, err
		}
		return Operation{OperationInput: OperationInput{ID: input.ID, Plan: *plan}}, nil
	}
	required := func(action string) Operation {
		t.Helper()
		op, err := prepare(action)
		if err != nil {
			t.Fatalf("prepare %s: %v", action, err)
		}
		return op
	}
	allow := func(context.Context) error { return nil }
	check := func(op Operation, execute bool, gate operationGate, want string, dispatched, rejected bool) *ComposeDeploymentEvidence {
		t.Helper()
		state, sent, evidence, err := composeOperation(ctx, cfg, op, execute, gate)
		if state != want || sent != dispatched || (err != nil) != rejected {
			t.Fatalf("%s execute=%v: %s %v %v", op.Plan.Action, execute, state, sent, err)
		}
		return evidence
	}
	if memoryVolume {
		// 老化的隔离 Docker 测试盘可使用由专用容器保持挂载的内存卷。
		run("volume", "create", "--label", projectLabel+"="+project, "--label", volumeLabel+"=database",
			"--opt", "type=tmpfs", "--opt", "device=tmpfs", "--opt", "o=size=256m,mode=0755", data)
		run("run", "-d", "--name", holder, "--network", "none", "-v", data+":/fixture-data", "--entrypoint", "sleep", pg, "360")
		check(retirementComposePlan(t, ctx, bundle.Profile, project, "install"), true, allow, "running", true, false)
	} else if stoppedFixture {
		// 用真实 Compose 创建尚未启动的对象，以便在没有健康检查调度器的环境验证卸载。
		createStoppedComposeUninstallFixture(t, ctx, base)
		run("run", "--rm", "--network", "none", "--user", "0", "-v", data+":/fixture-data", "--entrypoint", "sh", web,
			"-c", "printf %s fixture-only >/fixture-data/uninstall-sample")
	} else {
		check(required("install"), true, allow, "running", true, false)
	}
	if !stoppedFixture {
		if _, err := prepare("uninstall"); !errors.Is(err, ErrConflict) {
			t.Fatalf("uninstall accepted a running site: %v", err)
		}
		run("exec", project+"-database-1", "psql", "-U", "fixture", "-d", "fixture", "-v", "ON_ERROR_STOP=1", "-c",
			"CREATE TABLE uninstall_sample (value int primary key); INSERT INTO uninstall_sample VALUES (42)")
		stop := func() Operation {
			if memoryVolume {
				return retirementComposePlan(t, ctx, bundle.Profile, project, "stop")
			}
			return required("stop")
		}
		check(stop(), true, allow, "stopped", true, false)
	}
	original := required("uninstall")
	view, valid := original.Plan.composeCatalogManifest()
	if !valid || view.Uninstall == nil || len(view.Uninstall.Containers) != 2 || len(view.Uninstall.Networks) != 1 ||
		len(view.Uninstall.RetainedVolumes) < 2 {
		t.Fatalf("incomplete uninstall preview: %+v", view)
	}
	if path := os.Getenv("CMP_UNINSTALL_PLAN"); path != "" {
		payload, err := json.Marshal(original.Plan)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, payload, 0600); err != nil {
			t.Fatal(err)
		}
	}
	run("create", "--name", peer, "--network", project+"_default", web)
	if _, err := prepare("uninstall"); !errors.Is(err, ErrConflict) {
		t.Fatalf("an attached stopped container did not block the preview: %v", err)
	}
	check(original, true, allow, "", false, true)
	run("rm", peer)
	var authorizations int
	check(original, true, func(context.Context) error {
		authorizations++
		if authorizations > 1 {
			return ErrConflict
		}
		return nil
	}, "", true, true)
	check(original, false, nil, "", false, true)
	remaining := required("uninstall")
	diff, ok := remaining.Plan.composeCatalogManifest()
	if !ok || len(diff.Uninstall.Containers) != 1 || !slices.Equal(diff.Uninstall.RetainedVolumes, view.Uninstall.RetainedVolumes) {
		t.Fatalf("partial run did not preserve data and expose remaining resources: %+v", diff.Uninstall)
	}
	evidence := check(remaining, true, allow, composeUninstalled, true, false)
	if evidence == nil || !remaining.Plan.acceptsReceipt(OperationReceipt{SHA256: remaining.Plan.SHA256,
		Status: operationSucceeded, State: composeUninstalled, Compose: evidence}) {
		t.Fatal("uninstall did not return the approved absence and volume readback")
	}
	check(original, false, nil, composeUninstalled, false, false)
	if _, err := prepare("uninstall"); !errors.Is(err, ErrConflict) {
		t.Fatalf("an already-absent project accepted another uninstall: %v", err)
	}
	if stoppedFixture {
		if got := run("run", "--rm", "--network", "none", "--user", "0", "-v", data+":/fixture-data:ro", "--entrypoint", "cat", web,
			"/fixture-data/uninstall-sample"); got != "fixture-only" {
			t.Fatalf("preserved volume returned %q", got)
		}
		return
	}
	run("run", "-d", "--name", project+"-readback", "--network", "none", "-v", data+":/var/lib/postgresql/data", pg)
	retry := time.NewTicker(300 * time.Millisecond)
	defer retry.Stop()
	deadline, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	for {
		out, err := docker(deadline, "exec", project+"-readback", "psql", "-U", "fixture", "-d", "fixture", "-At", "-c", "SELECT value FROM uninstall_sample")
		if err == nil {
			if strings.TrimSpace(string(out)) != "42" {
				t.Fatalf("preserved database returned %q", out)
			}
			break
		}
		select {
		case <-retry.C:
		case <-deadline.Done():
			t.Fatalf("could not read the original data volume: %v %s", err, out)
		}
	}
}

func createStoppedComposeUninstallFixture(t *testing.T, ctx context.Context, base ComposeProfile) {
	t.Helper()
	raw, err := base.run(ctx, "config", "--format", "json")
	if err != nil {
		t.Fatal(err)
	}
	frozen, cleanup, err := freezeCompose(base, raw)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := cleanup(); err != nil {
			t.Error(err)
		}
	})
	if err := labelCompose(frozen.File, digest(raw), strings.ToLower(rand.Text())); err != nil {
		t.Fatal(err)
	}
	if _, err := frozen.run(ctx, "create", "--pull", "never"); err != nil {
		t.Fatal(err)
	}
}
