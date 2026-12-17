package localruntime

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

func TestLiveContainerLifecycle(t *testing.T) {
	profile := os.Getenv("CMP_TEST_CONTAINER_LIFECYCLE_PROFILE")
	requireLimits := os.Getenv("CMP_TEST_ROOTLESS_PODMAN_LIMITS") == "1"
	if requireLimits && profile == "" {
		t.Fatal("rootless limits acceptance requires CMP_TEST_CONTAINER_LIFECYCLE_PROFILE")
	}
	if profile == "" {
		t.Skip("requires a disposable Docker or Podman lifecycle profile")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 75*time.Second)
	defer cancel()
	if requireLimits {
		spec, _, err := readContainerLifecycleProfile(profile)
		if err != nil {
			t.Fatal(err)
		}
		if spec.Limits.CPUMillis == 0 || spec.Limits.MemoryMiB == 0 {
			t.Fatal("rootless acceptance requires both CPU and memory limits")
		}
		checkLiveRootlessPodman(t, ctx, ComposeProfile{Runtime: spec.Runtime, Socket: spec.Socket})
	}
	cfg := collectorConfig{ContainerLifecycles: []string{profile}, ContainerLifecycleConsole: true}
	targets, paths, err := containerLifecycleCatalog(cfg)
	if err != nil || len(targets) != 1 || !targets.valid() {
		t.Fatalf("container catalog: %v", err)
	}
	var target containerLifecycleTarget
	for key, entry := range targets {
		target = entry
		if paths[key] != profile {
			t.Fatal("catalog did not retain the private profile binding")
		}
	}
	now := time.Now()
	gate := func(context.Context) error { return nil }
	deny := func(context.Context) error { return errors.New("approval denied") }
	plan, err := planContainerLifecycle(ctx, profile, "create", target.Generation)
	if err != nil || !plan.valid() {
		t.Fatalf("create plan: %v", err)
	}
	op := Operation{OperationInput: OperationInput{ID: "create-first", Plan: plan}, WriteAuthorizedAt: &now}
	disabled := cfg
	disabled.ContainerLifecycleConsole = false
	if state, wrote, evidence, err := containerLifecycleOperation(ctx, disabled, op, true, gate); wrote || state != "" || evidence != nil || !errors.Is(err, ErrConflict) {
		t.Fatal("disabling the console did not prevent dispatch of a catalog-bound plan")
	}
	if state, wrote, evidence, err := containerLifecycleOperation(ctx, cfg, op, true, deny); wrote || state != "" || evidence != nil || err == nil || operationFailurePhases(err) != "authorization" {
		t.Fatal("a denied create wrote to the engine")
	}
	state, wrote, evidence, err := containerLifecycleOperation(ctx, cfg, op, true, gate)
	if !wrote || state != "created" || evidence == nil || !validSHA(evidence.ContainerID) || err != nil {
		t.Fatalf("create got state %q, write=%t, evidence=%+v, err=%v", state, wrote, evidence, err)
	}
	if state, wrote, got, err := containerLifecycleOperation(ctx, cfg, op, false, nil); wrote || state != "created" || got == nil || *got != *evidence || err != nil {
		t.Fatal("readback could not attribute a created container to the original operation")
	}
	info, err := InspectContainerLifecycle(ctx, profile)
	if err != nil || info.ManagedContainer == nil || info.ManagedContainer.Container != evidence.ContainerID {
		t.Fatalf("management profile: %+v %v", info, err)
	}
	start := liveLifecycleControl(t, ctx, cfg, profile, target.Generation, "start", "running", *evidence)
	if requireLimits {
		checkLivePodmanLimitDrift(t, ctx, cfg, profile, start, *evidence)
	}
	if _, err := PlanContainerLifecycle(ctx, profile, "retire"); !errors.Is(err, ErrConflict) {
		t.Fatalf("running container admitted to retirement: %v", err)
	}
	liveLifecycleControl(t, ctx, cfg, profile, target.Generation, "restart", "running", *evidence)
	liveLifecycleControl(t, ctx, cfg, profile, target.Generation, "pause", "paused", *evidence)
	if requireLimits {
		status, err := InspectContainerLifecycle(ctx, profile)
		if err != nil || status.State != "paused" || status.VerifiedLimits == nil || status.HierarchyLimits == nil {
			t.Fatalf("paused limits: %v", err)
		}
	}
	liveLifecycleControl(t, ctx, cfg, profile, target.Generation, "resume", "running", *evidence)
	liveLifecycleControl(t, ctx, cfg, profile, target.Generation, "stop", "stopped", *evidence)
	if requireLimits {
		status, err := InspectContainerLifecycle(ctx, profile)
		if err != nil || status.VerifiedLimits != nil || status.HierarchyLimits != nil {
			t.Fatalf("stopped container exposed live limits: %v", err)
		}
	}
	retire, err := planContainerLifecycle(ctx, profile, "retire", target.Generation)
	if err != nil || !retire.valid() {
		t.Fatalf("retire plan: %v", err)
	}
	retirement := Operation{OperationInput: OperationInput{ID: "retire-first", Plan: retire}, WriteAuthorizedAt: &now}
	if state, wrote, evidence, err := containerLifecycleOperation(ctx, cfg, retirement, true, deny); wrote || state != "" || evidence != nil || err == nil || operationFailurePhases(err) != "authorization" {
		t.Fatal("a denied retirement wrote to the engine")
	}
	if state, wrote, got, err := containerLifecycleOperation(ctx, cfg, retirement, true, gate); !wrote || state != "retired" || got == nil || *got != *evidence || err != nil {
		t.Fatalf("retirement got %q, write=%t, evidence=%+v", state, wrote, got)
	}
	if state, wrote, got, err := containerLifecycleOperation(ctx, cfg, retirement, false, nil); wrote || state != "retired" || got == nil || *got != *evidence || err != nil {
		t.Fatal("retirement could not be reconciled by exact ID")
	}

	replacement := Operation{OperationInput: OperationInput{ID: "create-replacement", Plan: plan}, WriteAuthorizedAt: &now}
	if state, wrote, got, err := containerLifecycleOperation(ctx, cfg, replacement, true, gate); !wrote || state != "created" || got == nil || *got == *evidence || err != nil {
		t.Fatalf("replacement got %q, write=%t, evidence=%+v", state, wrote, got)
	}
	if state, wrote, evidence, err := containerLifecycleOperation(ctx, cfg, retirement, false, nil); wrote || state != "" || evidence != nil || err != nil {
		t.Fatal("same-name replacement was mistaken for an empty slot")
	}
	if state, wrote, evidence, err := containerLifecycleOperation(ctx, cfg, retirement, true, gate); wrote || state != "" || evidence != nil || err == nil {
		t.Fatal("old retirement could delete a replacement")
	}
	if state, wrote, evidence, err := containerLifecycleOperation(ctx, cfg, start, true, gate); wrote || state != "" || evidence != nil || err == nil {
		t.Fatal("old start could affect a same-name replacement")
	}
	latest, err := PlanContainerLifecycle(ctx, profile, "retire")
	if err != nil {
		t.Fatal(err)
	}
	replacementRetire := Operation{OperationInput: OperationInput{ID: "retire-replacement", Plan: latest}, WriteAuthorizedAt: &now}
	if state, wrote, evidence, err := containerLifecycleOperation(ctx, cfg, replacementRetire, true, gate); !wrote || state != "retired" || evidence == nil || err != nil {
		t.Fatalf("replacement retirement got %q, write=%t", state, wrote)
	}
	if info, err := InspectContainerLifecycle(ctx, profile); err != nil || info.State != "absent" {
		t.Fatalf("container should be absent with dependencies still present: %+v %v", info, err)
	}
}

func liveLifecycleControl(t *testing.T, ctx context.Context, cfg collectorConfig, profile, generation, action, want string, expected ContainerLifecycleEvidence) Operation {
	t.Helper()
	plan, err := planContainerLifecycle(ctx, profile, action, generation)
	if err != nil || !plan.valid() {
		t.Fatalf("plan %s: %v", action, err)
	}
	now := time.Now()
	op := Operation{OperationInput: OperationInput{ID: "control-" + action, Plan: plan}, WriteAuthorizedAt: &now}
	if state, wrote, proof, err := containerLifecycleOperation(ctx, cfg, op, false, nil); wrote || state != "" || proof != nil || err != nil {
		t.Fatalf("reconciling %s before dispatch got %q, write=%t, proof=%+v, err=%v", action, state, wrote, proof, err)
	}
	deny := func(context.Context) error { return ErrConflict }
	if state, wrote, proof, err := containerLifecycleOperation(ctx, cfg, op, true, deny); wrote || state != "" || proof != nil || operationFailurePhases(err) != "authorization" {
		t.Fatalf("denied %s got %q, write=%t, proof=%+v, err=%v", action, state, wrote, proof, err)
	}
	gate := func(context.Context) error { return nil }
	if state, wrote, proof, err := containerLifecycleOperation(ctx, cfg, op, true, gate); !wrote || state != want || proof == nil || *proof != expected || err != nil {
		t.Fatalf("control %s got %q, write=%t, proof=%+v, err=%v", action, state, wrote, proof, err)
	}
	if state, wrote, proof, err := containerLifecycleOperation(ctx, cfg, op, false, nil); wrote || state != want || proof == nil || *proof != expected || err != nil {
		t.Fatalf("reconciling %s after dispatch got %q, write=%t, proof=%+v, err=%v", action, state, wrote, proof, err)
	}
	if state, wrote, proof, err := containerLifecycleOperation(ctx, cfg, op, true, gate); wrote || state != "" || proof != nil || err == nil {
		t.Fatalf("replaying %s got %q, write=%t, proof=%+v, err=%v", action, state, wrote, proof, err)
	}
	return op
}
