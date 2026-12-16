package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestFrozenComposeModel(t *testing.T) {
	config := func(extra string) []byte {
		return []byte(`{"name":"test","services":{"web":{"image":"example/web@sha256:` + strings.Repeat("a", 64) +
			`","environment":{"DOLLAR":"$VALUE"}` + extra + `}}}`)
	}
	for _, extra := range []string{`,"build":{"context":"."}`, `,"volumes":[{"type":"bind","source":"/tmp"}]`, `,"env_file":[".env"]`} {
		if _, _, err := freezeCompose(ComposeProfile{}, config(extra)); err == nil {
			t.Fatalf("accepted mutable configuration: %s", extra)
		}
	}
	profile, cleanup, err := freezeCompose(ComposeProfile{}, config(""))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := cleanup(); err != nil {
			t.Error(err)
		}
	}()
	if err := labelCompose(profile.File, "release", "op"); err != nil {
		t.Fatal(err)
	}
	raw, err := privateFile(profile.File, 4096)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"DOLLAR":"$VALUE"`) || !strings.Contains(string(raw), composeOperationLabel) {
		t.Fatalf("staged model lost an escaped value or operation identity: %s", raw)
	}
}

func TestFrozenComposeRequiresMatchingRoundTrip(t *testing.T) {
	config := []byte(`{"services":{"web":{"image":"example/web@sha256:` + strings.Repeat("a", 64) +
		`","environment":{"DOLLAR":"$VALUE"}}}}`)
	frozen, cleanup, err := freezeCompose(ComposeProfile{}, config)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := cleanup(); err != nil {
			t.Error(err)
		}
	}()
	var runs int
	if err := verifyFrozenCompose(t.Context(), frozen.File, config, digest(config), func(_ context.Context, _ ...string) ([]byte, error) {
		runs++
		reloaded, err := os.ReadFile(frozen.File)
		if err != nil {
			return nil, err
		}
		if strings.Contains(string(reloaded), `"DOLLAR":"$$VALUE"`) {
			return config, nil
		}
		return []byte(`{"interpolated":true}`), nil
	}); err != nil || runs != 2 {
		t.Fatalf("older Compose interpolation was not reconciled: runs=%d err=%v", runs, err)
	}
}

func TestComposeReadbackUsesStructuredHealth(t *testing.T) {
	id := strings.Repeat("a", 64)
	const labels = `{"com.docker.compose.project":"site","com.docker.compose.service":"web",` +
		`"dev.plumego.cloud-manager.compose-version":"pinned","dev.plumego.cloud-manager.compose-operation":"release"}`
	for _, health := range []string{"unhealthy", "starting", "healthy"} {
		t.Run(health, func(t *testing.T) {
			client := &http.Client{Transport: leaseTestTransport(func(req *http.Request) (*http.Response, error) {
				var body string
				switch req.URL.Path {
				case "/containers/json":
					filter := req.URL.Query().Get("filters")
					if !strings.Contains(filter, "com.docker.compose.project=site") {
						t.Errorf("incorrect project filter: %q", filter)
					}
					body = `[{"Id":"` + id + `","State":"running","Status":"Up 2 minutes","Labels":` + labels + `}]`
				case "/containers/" + id + "/json":
					body = `{"Id":"` + id + `","State":{"Running":true,"Health":{"Status":"` + health +
						`"}},"Config":{"Labels":` + labels + `,"Healthcheck":{"Test":["CMD","true"]}}}`
				default:
					t.Errorf("unexpected engine request: %s", req.URL.Path)
					return nil, errObservation
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			plan := ComposePlan{Project: "site", ConfigSHA256: "pinned", Services: []string{"web"}}
			state, err := observeCompose(t.Context(), client, plan, "release", nil)
			if err != nil || (state == "running") != (health == "healthy") {
				t.Fatalf("health=%s state=%q err=%v", health, state, err)
			}
		})
	}
}

func TestPodmanComposeBindsExecutionAndVersionToEngine(t *testing.T) {
	engine := strings.Repeat("f", 64)
	source := podmanComposeSource{EngineID: engine, Socket: "/run/user/1000/podman/podman.sock", Projects: []string{"test"}}
	cfg := collectorConfig{PodmanCompose: []podmanComposeSource{source}}
	profile := ComposeProfile{Runtime: "podman", EngineID: source.EngineID, Socket: source.Socket}
	want := OperationPlan{Kind: "compose", Target: "test"}
	if !cfg.validPodmanCompose() || !cfg.allowsCompose(profile, want) {
		t.Fatal("configured Podman engine and project were rejected")
	}
	if !cfg.allowsCompose(profile, OperationPlan{Kind: composeVolumeKind, Target: "test"}) ||
		cfg.allowsCompose(profile, OperationPlan{Kind: composeVolumeKind, Target: "foreign"}) ||
		cfg.allowsCompose(profile, OperationPlan{Kind: "unknown", Target: "test"}) ||
		cfg.allowsCompose(profile, OperationPlan{Kind: "compose", Target: "foreign"}) {
		t.Fatal("Podman scope allowed another operation or project")
	}
	profile.EngineID = strings.Repeat("a", 64)
	if cfg.allowsCompose(profile, want) {
		t.Fatal("Podman scope accepted a different engine")
	}
	compiled := ComposePlan{EngineSHA256: digest([]byte(engine)), ConfigSHA256: strings.Repeat("b", 64)}
	if compiled.ArtifactDigest() != compiled.ConfigSHA256 {
		t.Fatal("Docker artifact identity changed")
	}
	compiled.Runtime = "podman"
	if compiled.ArtifactDigest() == compiled.ConfigSHA256 {
		t.Fatal("Podman and Docker approvals share a version fingerprint")
	}
}

func TestLiveManagedCompose(t *testing.T) {
	path := os.Getenv("CMP_TEST_MANAGED_COMPOSE_PROFILE")
	target := os.Getenv("CMP_TEST_MANAGED_COMPOSE_PROJECT")
	requireRootless := os.Getenv("CMP_TEST_MANAGED_COMPOSE_REQUIRE_ROOTLESS") == "1"
	if requireRootless && (path == "" || target == "" ||
		os.Getenv("CMP_TEST_MANAGED_COMPOSE_UPGRADE") == "" ||
		os.Getenv("CMP_TEST_MANAGED_COMPOSE_BAD_UPGRADE") == "" ||
		os.Getenv("CMP_TEST_MANAGED_COMPOSE_INSTALL") != "1") {
		t.Fatal("rootless acceptance requires the install, upgrade and unhealthy upgrade fixtures")
	}
	if path == "" || target == "" {
		t.Skip("requires an isolated Compose project and profile")
	}
	raw, err := privateFile(path, 4096)
	if err != nil {
		t.Fatal(err)
	}
	profile, err := decodeComposeProfile(raw, target)
	if err != nil {
		t.Fatal(err)
	}
	config := collectorConfig{ComposeProfiles: []string{path}, Docker: &dockerSource{
		Socket: profile.Socket, EngineID: profile.EngineID, Projects: []string{target},
	}}
	if profile.Runtime == "podman" {
		config.Docker = nil
		config.PodmanCompose = []podmanComposeSource{{Socket: profile.Socket, EngineID: profile.EngineID, Projects: []string{target}}}
	}
	authorize := func(context.Context) error { return nil }
	ctx, cancel := context.WithTimeout(t.Context(), 165*time.Second)
	defer cancel()
	if requireRootless {
		checkLiveRootlessPodman(t, ctx, profile)
	}
	type step struct {
		action, profile         string
		unhealthy, wrongVersion bool
	}
	steps := []step{{action: "start", profile: path}, {action: "recreate", profile: path}}
	if upgrade := os.Getenv("CMP_TEST_MANAGED_COMPOSE_UPGRADE"); upgrade != "" {
		config.ComposeProfiles = append(config.ComposeProfiles, upgrade)
		steps[1].profile = upgrade
	}
	if os.Getenv("CMP_TEST_MANAGED_COMPOSE_INSTALL") == "1" {
		steps[0].action = "install"
	}
	if wrong := os.Getenv("CMP_TEST_MANAGED_COMPOSE_WRONG_VERSION"); wrong != "" {
		config.ComposeProfiles = append(config.ComposeProfiles, wrong)
		steps = append(steps, step{action: "recreate", profile: wrong, wrongVersion: true})
	}
	if unhealthy := os.Getenv("CMP_TEST_MANAGED_COMPOSE_BAD_UPGRADE"); unhealthy != "" {
		config.ComposeProfiles = append(config.ComposeProfiles, unhealthy)
		steps = append(steps, step{action: "recreate", profile: unhealthy, unhealthy: true})
	}
	steps = append(steps, step{action: "rollback", profile: path}, step{action: "stop", profile: path})
	endpoint := os.Getenv("CMP_TEST_MANAGED_COMPOSE_URL")
	var original, updated ComposePlan
	for _, step := range steps {
		action := step.action
		var report strings.Builder
		if err := RunCompose(ctx, []string{"plan", step.profile, target, action}, &report); err != nil {
			t.Fatalf("plan %s: %v", action, err)
		}
		var preview ComposePlan
		if err := json.Unmarshal([]byte(report.String()), &preview); err != nil {
			t.Fatal(err)
		}
		switch action {
		case "start", "install":
			original = preview
		case "recreate":
			updated = preview
			if steps[1].profile != path && (updated.ConfigSHA256 == original.ConfigSHA256 || updated.Version == original.Version) {
				t.Fatal("upgrade fixture did not select a new Compose version")
			}
		case "rollback":
			if preview.ConfigSHA256 != original.ConfigSHA256 || preview.Version != original.Version {
				t.Fatal("rollback did not restore the original Compose version")
			}
		}
		id := action
		if step.wrongVersion {
			id += "-wrong-version"
		}
		if step.unhealthy {
			id += "-unhealthy"
		}
		op := Operation{OperationInput: OperationInput{ID: id, Plan: OperationPlan{
			Kind: "compose", Target: target, Version: preview.Version, Action: action, SHA256: preview.PlanSHA256, ArtifactSHA256: preview.ArtifactDigest(),
		}}}
		if action == "recreate" || action == "rollback" {
			state, dispatched, _, err := composeOperation(ctx, config, op, false, nil)
			if err != nil || dispatched || op.Plan.matchesState(state) {
				t.Fatalf("%s incorrectly reconciled using previous invocation: %q %t %v", action, state, dispatched, err)
			}
		}
		if action == "install" {
			state, dispatched, _, err := composeOperation(ctx, config, op, false, nil)
			if err != nil || dispatched || op.Plan.matchesState(state) {
				t.Fatalf("empty runtime observation: %q %t %v", state, dispatched, err)
			}
		}
		if profile.Runtime == "podman" {
			if state, dispatched, _, err := composeOperation(ctx, config, op, true, nil); dispatched || state != "" || err == nil || operationFailurePhases(err) != "authorization" {
				t.Fatalf("Podman operation without write authorization: %q %t %v", state, dispatched, err)
			}
		}
		state, dispatched, _, err := composeOperation(ctx, config, op, true, authorize)
		if step.wrongVersion {
			if !dispatched || state != "" || !errors.Is(err, ErrConflict) || operationFailurePhases(err) != "readback" {
				t.Fatalf("version mismatch: %q %t %v", state, dispatched, err)
			}
			state, wrote, evidence, err := composeOperation(ctx, config, op, false, nil)
			if state != "" || wrote || evidence != nil || !errors.Is(err, ErrConflict) || operationFailurePhases(err) != "readback" {
				t.Fatalf("version mismatch after receipt loss: %q %t %v", state, wrote, err)
			}
			t.Log("rejected unexpected HTTP version on dispatch and reconciliation")
			continue
		}
		if step.unhealthy {
			if !dispatched || op.Plan.matchesState(state) || err == nil || !strings.Contains(operationFailurePhases(err), "engine_write") {
				t.Fatalf("unhealthy release: state=%q dispatched=%t error=%v", state, dispatched, err)
			}
			continue
		}
		if err != nil || !dispatched || !op.Plan.matchesState(state) {
			t.Fatalf("%s returned dispatched=%t state=%s err=%v", action, dispatched, state, err)
		}
		if action == "install" {
			_, dispatched, _, err := composeOperation(ctx, config, op, true, authorize)
			if dispatched || err == nil {
				t.Fatal("second install ran on occupied project")
			}
		}
		state, dispatched, _, err = composeOperation(ctx, config, op, false, nil)
		if err != nil || dispatched || !op.Plan.matchesState(state) {
			t.Fatalf("%s receipt did not reconcile through observation: %t %s %v", action, dispatched, state, err)
		}
		if endpoint != "" && action != "stop" {
			checkLiveComposeVersion(t, ctx, endpoint, preview.Version)
		}
	}
}

func checkLiveRootlessPodman(t *testing.T, ctx context.Context, profile ComposeProfile) {
	t.Helper()
	if runtime.GOOS != "linux" || os.Geteuid() <= 0 || profile.Runtime != "podman" {
		t.Fatal("rootless acceptance requires a non-root Linux process and a Podman profile")
	}
	client, closeClient, err := localDockerClient(profile.Socket)
	if err != nil {
		t.Fatal(err)
	}
	defer closeClient()
	var info struct {
		Host struct {
			Security struct {
				Rootless bool
			}
		}
		Version struct {
			Version string
		}
	}
	if err := dockerGet(ctx, client, "http://docker", "/v4.0.0/libpod/info", "", &info); err != nil {
		t.Fatalf("read native Podman engine info: %v", err)
	}
	if !info.Host.Security.Rootless || info.Version.Version == "" {
		t.Fatal("the selected Podman API did not confirm a rootless engine and version")
	}
	t.Logf("verified rootless Podman %s with connector UID %d", info.Version.Version, os.Geteuid())
}

func checkLiveComposeVersion(t *testing.T, ctx context.Context, endpoint, expected string) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := response.Body.Close(); err != nil {
			t.Error(err)
		}
	}()
	body, err := io.ReadAll(io.LimitReader(response.Body, 4096))
	if err != nil || response.StatusCode != http.StatusOK || strings.TrimSpace(string(body)) != expected {
		t.Fatalf("Compose health response for %s: %d %q %v", expected, response.StatusCode, body, err)
	}
}
