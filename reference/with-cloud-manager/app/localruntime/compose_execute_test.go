package localruntime

import (
	"context"
	"encoding/json"
	"os"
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
	defer cleanup()
	if err := labelCompose(profile.File, "release", "op"); err != nil {
		t.Fatal(err)
	}
	raw, err := privateFile(profile.File, 4096)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"DOLLAR":"$$VALUE"`) || !strings.Contains(string(raw), composeOperationLabel) {
		t.Fatalf("staged model lost an escaped value or operation identity: %s", raw)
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
	if cfg.allowsCompose(profile, OperationPlan{Kind: composeVolumeKind, Target: "test"}) ||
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
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	steps := []struct{ action, profile string }{{"start", path}, {"recreate", path}, {"rollback", path}, {"stop", path}}
	if upgrade := os.Getenv("CMP_TEST_MANAGED_COMPOSE_UPGRADE"); upgrade != "" {
		config.ComposeProfiles = append(config.ComposeProfiles, upgrade)
		steps[1].profile = upgrade
	}
	if os.Getenv("CMP_TEST_MANAGED_COMPOSE_INSTALL") == "1" {
		steps[0].action = "install"
	}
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
		op := Operation{OperationInput: OperationInput{ID: action, Plan: OperationPlan{
			Kind: "compose", Target: target, Version: preview.Version, Action: action, SHA256: preview.PlanSHA256, ArtifactSHA256: preview.ArtifactDigest(),
		}}}
		if action == "recreate" || action == "rollback" {
			state, dispatched := composeOperation(ctx, config, op, false, nil)
			if dispatched || op.Plan.matchesState(state) {
				t.Fatalf("%s incorrectly reconciled using previous invocation", action)
			}
		}
		if action == "install" {
			state, dispatched := composeOperation(ctx, config, op, false, nil)
			if dispatched || op.Plan.matchesState(state) {
				t.Fatal("empty runtime was reported as installed")
			}
		}
		if profile.Runtime == "podman" {
			if state, dispatched := composeOperation(ctx, config, op, true, nil); dispatched || state != "" {
				t.Fatal("Podman accepted execution without write authorization")
			}
		}
		state, dispatched := composeOperation(ctx, config, op, true, authorize)
		if !dispatched || !op.Plan.matchesState(state) {
			t.Fatalf("%s returned dispatched=%t state=%s", action, dispatched, state)
		}
		if action == "install" {
			_, dispatched := composeOperation(ctx, config, op, true, authorize)
			if dispatched {
				t.Fatal("second install ran on occupied project")
			}
		}
		state, dispatched = composeOperation(ctx, config, op, false, nil)
		if dispatched || !op.Plan.matchesState(state) {
			t.Fatalf("%s receipt did not reconcile through observation: %t %s", action, dispatched, state)
		}
	}
}
