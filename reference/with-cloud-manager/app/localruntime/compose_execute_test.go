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
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	for _, action := range []string{"start", "recreate", "rollback", "stop"} {
		var report strings.Builder
		if err := RunCompose(ctx, []string{"plan", path, target, action}, &report); err != nil {
			t.Fatalf("plan %s: %v", action, err)
		}
		var preview ComposePlan
		if err := json.Unmarshal([]byte(report.String()), &preview); err != nil {
			t.Fatal(err)
		}
		op := Operation{OperationInput: OperationInput{ID: action, Plan: OperationPlan{
			Kind: "compose", Target: target, Version: profile.Version, Action: action, SHA256: preview.PlanSHA256, ArtifactSHA256: preview.ConfigSHA256,
		}}}
		if action == "recreate" || action == "rollback" {
			state, dispatched := composeOperation(ctx, config, op, false, nil)
			if dispatched || op.Plan.matchesState(state) {
				t.Fatalf("%s incorrectly reconciled using previous invocation", action)
			}
		}
		state, dispatched := composeOperation(ctx, config, op, true, nil)
		if !dispatched || !op.Plan.matchesState(state) {
			t.Fatalf("%s returned dispatched=%t state=%s", action, dispatched, state)
		}
		state, dispatched = composeOperation(ctx, config, op, false, nil)
		if dispatched || !op.Plan.matchesState(state) {
			t.Fatalf("%s receipt did not reconcile through observation: %t %s", action, dispatched, state)
		}
	}
}
