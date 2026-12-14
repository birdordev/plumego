package localruntime

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func TestLiveComposeReclamation(t *testing.T) {
	path := os.Getenv("CMP_TEST_MANAGED_COMPOSE_PROFILE")
	project := os.Getenv("CMP_TEST_MANAGED_COMPOSE_PROJECT")
	if path == "" || project == "" {
		t.Skip("requires a disposable Docker Compose project with a local network and volume")
	}
	raw, err := privateFile(path, 4096)
	if err != nil {
		t.Fatal(err)
	}
	profile, err := decodeComposeProfile(raw, project)
	if err != nil {
		t.Fatal(err)
	}
	config := collectorConfig{ComposeProfiles: []string{path}, Docker: &dockerSource{
		Socket: profile.Socket, EngineID: profile.EngineID, Projects: []string{project},
	}}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	planFor := func(action string) OperationPlan {
		t.Helper()
		var report strings.Builder
		if err := RunCompose(ctx, []string{"plan", path, project, action}, &report); err != nil {
			t.Fatal(err)
		}
		var p ComposePlan
		if err := json.Unmarshal([]byte(report.String()), &p); err != nil {
			t.Fatal(err)
		}
		return OperationPlan{Kind: "compose", Target: project, Version: p.Version, Action: action,
			SHA256: p.PlanSHA256, ArtifactSHA256: p.ArtifactDigest()}
	}
	authorize := func(context.Context) error { return nil }
	install := Operation{OperationInput: OperationInput{ID: "reclamation-install", Plan: planFor("install")}}
	if state, wrote, _, err := composeOperation(ctx, config, install, true, authorize); state != "running" || !wrote || err != nil {
		t.Fatalf("prepare live project: %q %t %v", state, wrote, err)
	}
	stop := Operation{OperationInput: OperationInput{ID: "reclamation-stop", Plan: planFor("stop")}}
	if state, wrote := reclaimComposeRuntime(ctx, config, stop.Plan, false, nil); state != "pending" || wrote {
		t.Fatalf("read-only preview of live resources: %q %t", state, wrote)
	}
	if state, wrote := reclaimComposeRuntime(ctx, config, stop.Plan, true, authorize); state != "" || wrote {
		t.Fatalf("running workload was admitted for cleanup: %q %t", state, wrote)
	}
	if state, wrote, _, err := composeOperation(ctx, config, stop, true, authorize); state != "stopped" || !wrote || err != nil {
		t.Fatalf("site did not stop before reclamation: %q %t %v", state, wrote, err)
	}
	client, closeClient, err := localDockerClient(profile.Socket)
	if err != nil {
		t.Fatal(err)
	}
	defer closeClient()
	volume, err := volumeConfiguration(ctx, profile, "persistence")
	if err != nil {
		t.Fatal(err)
	}
	if state, wrote := reclaimComposeRuntime(ctx, config, stop.Plan, true, func(context.Context) error { return ErrConflict }); state != "" || wrote {
		t.Fatalf("denied operation touched runtime: %q %t", state, wrote)
	}
	calls := 0
	if state, wrote := reclaimComposeRuntime(ctx, config, stop.Plan, true, func(context.Context) error {
		calls++
		if calls > 1 {
			return ErrConflict
		}
		return nil
	}); state != "" || !wrote || calls < 2 {
		t.Fatalf("authorization loss did not leave a partial receipt: %q %t, calls=%d", state, wrote, calls)
	}
	if state, wrote := reclaimComposeRuntime(ctx, config, stop.Plan, false, nil); state != "pending" || wrote {
		t.Fatalf("partial removal reported as complete: %q %t", state, wrote)
	}
	if state, wrote := reclaimComposeRuntime(ctx, config, stop.Plan, true, authorize); state != "reclaimed" || !wrote {
		t.Fatalf("resume confirmed site cleanup: %q %t", state, wrote)
	}
	if state, wrote := reclaimComposeRuntime(ctx, config, stop.Plan, false, nil); state != "reclaimed" || wrote {
		t.Fatalf("completed cleanup did not reconcile: %q %t", state, wrote)
	}
	if retained, err := readComposeVolume(ctx, client, project, "persistence", volume.name); err != nil || retained == "" {
		t.Fatalf("the project's data volume was lost: %v", err)
	}
}
