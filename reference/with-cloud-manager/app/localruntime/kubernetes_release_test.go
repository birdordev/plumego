package localruntime

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func TestLiveKubernetesReleaseAndRollback(t *testing.T) {
	path := os.Getenv("CMP_TEST_KUBERNETES_RELEASE_PROFILE")
	if path == "" {
		t.Skip("requires a dedicated Kubernetes release fixture")
	}
	cfg, err := readCollectorConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	var initial Operation
	for _, step := range []struct{ key, version, action string }{
		{"release-v1", "v1", "deploy"}, {"release-v2", "v2", "deploy"}, {"rollback-v1", "v1", "rollback"},
	} {
		var out strings.Builder
		if err := RunKubernetesRelease(ctx, []string{"plan", path, "app", step.version, step.action}, &out); err != nil {
			t.Fatal(err)
		}
		var plan OperationPlan
		if json.Unmarshal([]byte(out.String()), &plan) != nil || !plan.valid() {
			t.Fatalf("invalid plan: %s", out.String())
		}
		op := Operation{OperationInput: OperationInput{ID: step.key, Plan: plan}}
		if step.key == "release-v1" {
			initial = op
		}
		if step.action == "rollback" && plan.ArtifactSHA256 != initial.Plan.ArtifactSHA256 {
			t.Fatal("rollback selected a different artifact from the approved v1")
		}
		if state, wrote := kubernetesReleaseOperation(ctx, cfg, op, false, nil); state != "" || wrote {
			t.Fatalf("unissued operation unexpectedly reconciled: %q %t", state, wrote)
		}
		if state, wrote := kubernetesReleaseOperation(ctx, cfg, op, true, nil); state != "running" || !wrote {
			t.Fatalf("rollout %s: %q, dispatch=%t", step.key, state, wrote)
		}
		if state, wrote := kubernetesReleaseOperation(ctx, cfg, op, false, nil); state != "running" || wrote {
			t.Fatalf("read-only reconciliation for %s: %q, dispatch=%t", step.key, state, wrote)
		}
		if step.key == "release-v2" {
			if state, wrote := kubernetesReleaseOperation(ctx, cfg, initial, true, nil); state != "" || wrote {
				t.Fatal("an old plan could overwrite a newer deployment")
			}
		}
	}
}
