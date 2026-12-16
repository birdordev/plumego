package localruntime

import (
	"context"
	"net/url"
	"os"
	"testing"
	"time"
)

func TestLiveContainerRestartPolicy(t *testing.T) {
	profile := os.Getenv("CMP_TEST_CONTAINER_RESTART_PROFILE")
	if profile == "" {
		t.Skip("requires an isolated Docker or rootless Podman profile that exits unsuccessfully once")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 75*time.Second)
	defer cancel()
	cfg := collectorConfig{ContainerLifecycles: []string{profile}}
	gate := func(context.Context) error { return nil }
	policy, generation, err := readContainerLifecycleProfile(profile)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := PlanContainerLifecycle(ctx, profile, "create")
	if err != nil {
		t.Fatal(err)
	}
	summary, valid := plan.containerLifecycleSummary()
	if !valid || summary.RestartPolicy != policy.RestartPolicy || summary.Limits != policy.Limits || plan.ArtifactSHA256 != generation {
		t.Fatalf("create plan did not bind the restart policy and limits: %+v", summary)
	}
	now := time.Now()
	create := Operation{OperationInput: OperationInput{ID: "restart-policy-create", Plan: plan}, WriteAuthorizedAt: &now}
	state, wrote, evidence, err := containerLifecycleOperation(ctx, cfg, create, true, gate)
	if state != "created" || !wrote || evidence == nil || err != nil {
		t.Fatalf("create got %q, write=%t, evidence=%+v, err=%v", state, wrote, evidence, err)
	}
	state, wrote, observed, err := containerLifecycleOperation(ctx, cfg, create, false, nil)
	if state != "created" || wrote || observed == nil || *observed != *evidence || err != nil {
		t.Fatalf("create readback got %q, write=%t, evidence=%+v, err=%v", state, wrote, observed, err)
	}
	cfg.ContainerLifecycleConsole = true
	liveLifecycleControl(t, ctx, cfg, profile, generation, "start", "running", *evidence)
	waitForLiveLifecycleAutoRestart(t, ctx, profile, evidence.ContainerID)
	liveLifecycleControl(t, ctx, cfg, profile, generation, "stop", "stopped", *evidence)
	retire, err := PlanContainerLifecycle(ctx, profile, "retire")
	if err != nil {
		t.Fatal(err)
	}
	op := Operation{OperationInput: OperationInput{ID: "restart-policy-retire", Plan: retire}, WriteAuthorizedAt: &now}
	if state, wrote, proof, err := containerLifecycleOperation(ctx, cfg, op, true, gate); state != "retired" || !wrote || proof == nil || *proof != *evidence || err != nil {
		t.Fatalf("retirement got %q, write=%t, evidence=%+v, err=%v", state, wrote, proof, err)
	}
}

func waitForLiveLifecycleAutoRestart(t *testing.T, ctx context.Context, profile, id string) {
	t.Helper()
	p, err := openContainerLifecycle(profile)
	if err != nil {
		t.Fatal(err)
	}
	defer p.close()
	if p.RestartPolicy.Name != "on-failure" || p.RestartPolicy.MaxRetries < 1 {
		t.Fatal("the automatic-restart fixture requires an explicit bounded policy")
	}
	wait, stop := context.WithTimeout(ctx, 35*time.Second)
	defer stop()
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		var info struct {
			RestartCount int
			State        struct {
				Status              string
				Running, Restarting bool
			}
			HostConfig struct{ RestartPolicy engineRestartPolicy }
		}
		if err := dockerGet(wait, p.client, "http://docker", "/containers/"+url.PathEscape(id)+"/json", "", &info); err != nil {
			t.Fatal(err)
		}
		if !p.RestartPolicy.matchesEngine(info.HostConfig.RestartPolicy) {
			t.Fatalf("the engine did not retain the approved policy: %+v", info.HostConfig.RestartPolicy)
		}
		if info.RestartCount > 0 && info.State.Running && info.State.Status == "running" && !info.State.Restarting {
			return
		}
		select {
		case <-wait.Done():
			t.Fatalf("container never restarted automatically: %v", wait.Err())
		case <-tick.C:
		}
	}
}
