package localruntime

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestLiveDockerResources(t *testing.T) {
	profile := os.Getenv("CMP_TEST_DOCKER_RESOURCE_PROFILE")
	if profile == "" {
		t.Skip("requires a dedicated Docker resource profile and an isolated pinned image")
	}
	cfg := collectorConfig{DockerResources: []string{profile}}
	engine, err := cfg.openResourceEngine(profile, "docker")
	if err != nil {
		t.Fatal(err)
	}
	defer engine.close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	now := time.Now()
	allow := func(context.Context) error { return nil }
	deny := func(context.Context) error { return errors.New("denied by test approval") }
	apply := func(action, resource, expected string) {
		t.Helper()
		plan, err := engine.preflight(ctx, action, resource)
		if err != nil || !plan.valid() {
			t.Fatalf("preflight %s/%s: %+v %v", action, resource, plan, err)
		}
		op := Operation{OperationInput: OperationInput{ID: action, Plan: plan}, WriteAuthorizedAt: &now}
		if state, sent, err := cfg.runEngineResourceOperation(ctx, cfg.DockerResources, "docker", op, true, deny); state != "" || sent || err == nil {
			t.Fatalf("denied %s was dispatched: %q %t %v", action, state, sent, err)
		}
		state, sent, err := cfg.runEngineResourceOperation(ctx, cfg.DockerResources, "docker", op, true, allow)
		if err != nil || !sent || state != expected {
			t.Fatalf("execute %s: %q %t %v", action, state, sent, err)
		}
		state, sent, err = cfg.runEngineResourceOperation(ctx, cfg.DockerResources, "docker", op, false, nil)
		if err != nil || sent || state != expected {
			t.Fatalf("reconcile %s: %q %t %v", action, state, sent, err)
		}
		op.WriteAuthorizedAt = nil
		if state, sent, err := cfg.runEngineResourceOperation(ctx, cfg.DockerResources, "docker", op, false, nil); state != "" || sent || err != nil {
			t.Fatalf("reconciled an operation without a dispatch authorization: %q %t %v", state, sent, err)
		}
	}

	apply("pull-image", "application", "present")
	apply("create-network", "private", "present")
	apply("create-volume", "data", "present")
	assertDockerResourceAttachments(t, ctx, engine)
	apply("remove-image", "application", "absent")
	apply("remove-network", "private", "absent")
	apply("remove-volume", "data", "absent")
}

func assertDockerResourceAttachments(t *testing.T, ctx context.Context, engine resourceEngine) {
	t.Helper()
	container := engine.Volumes["data"] + "-reference"
	docker := func(ctx context.Context, args ...string) ([]byte, error) {
		return exec.CommandContext(ctx, "docker", append([]string{"--host", "unix://" + engine.Socket}, args...)...).CombinedOutput()
	}
	if output, err := docker(ctx, "create", "--name", container, "--network", engine.Networks["private"].Name,
		"--mount", "type=volume,source="+engine.Volumes["data"]+",target=/state",
		engine.Images["application"], "/not-run"); err != nil {
		t.Fatalf("create a stopped reference holder: %v: %s", err, output)
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if output, err := docker(cleanup, "rm", container); err != nil {
			t.Errorf("remove reference holder: %v: %s", err, output)
		}
	}()
	for _, target := range []struct{ action, resource string }{
		{"remove-image", "application"}, {"remove-network", "private"}, {"remove-volume", "data"},
	} {
		if _, err := engine.preflight(ctx, target.action, target.resource); !errors.Is(err, ErrConflict) {
			t.Errorf("allowed removal of an attached resource %s: %v", target.action, err)
		}
	}
}
