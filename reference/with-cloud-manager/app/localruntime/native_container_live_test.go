package localruntime

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestLiveNativeContainerActions(t *testing.T) {
	profile := os.Getenv("CMP_TEST_NATIVE_CONTAINER")
	if profile == "" {
		t.Skip("requires a disposable container with its site runtime profile")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	for _, step := range []struct{ action, receipt string }{
		{"start", "running"}, {"pause", "paused"}, {"resume", "running"}, {"restart", "running"}, {"stop", "stopped"},
	} {
		plan, err := PlanNativeContainer(ctx, profile, step.action)
		if err != nil || !plan.valid() {
			t.Fatalf("plan %s: %v", step.action, err)
		}
		if state, wrote, err := nativeContainerOperation(ctx, profile, plan, true, nil); state != "" || wrote || err == nil {
			t.Fatalf("dispatch without authorization: %s", step.action)
		}
		gate := func(context.Context) error { return nil }
		if state, wrote, err := nativeContainerOperation(ctx, profile, plan, true, gate); state != step.receipt || !wrote || err != nil {
			t.Fatalf("action %s: got %q; dispatch %t", step.action, state, wrote)
		}
		if state, wrote, err := nativeContainerOperation(ctx, profile, plan, false, nil); state != step.receipt || wrote || err != nil {
			t.Fatalf("reconcile %s: got %q; dispatch %t", step.action, state, wrote)
		}
		if state, wrote, err := nativeContainerOperation(ctx, profile, plan, true, gate); state != "" || wrote || err == nil {
			t.Fatalf("replayed stale plan: %s", step.action)
		}
	}
}
