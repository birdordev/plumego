package localruntime

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestLiveKubernetesApplicationInstall(t *testing.T) {
	path := os.Getenv("CMP_TEST_DELIVERY_KUBE")
	if path == "" {
		t.Skip("requires an isolated k3s application fixture")
	}
	cfg, err := readCollectorConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 140*time.Second)
	defer cancel()
	plan, err := PlanKubernetesInstall(ctx, path, "delivery-site", "v1")
	if err != nil || !plan.valid() {
		t.Fatalf("invalid native install plan: %v", err)
	}
	op := Operation{OperationInput: OperationInput{ID: "kube-site-first", Plan: plan}}
	if state, wrote, err := kubernetesInstallOperation(ctx, cfg, op, false, nil); state != "" || wrote || err != nil {
		t.Fatal("read-only mode created a site")
	}
	if state, wrote, err := kubernetesInstallOperation(ctx, cfg, op, true, nil); state != "" || wrote || err == nil {
		t.Fatal("missing authorization installed a site")
	}
	calls := 0
	stop := func(context.Context) error {
		calls++
		if calls > 1 {
			return errKubernetesInstall
		}
		return nil
	}
	if state, wrote, err := kubernetesInstallOperation(ctx, cfg, op, true, stop); state != "" || !wrote || calls != 2 || err == nil {
		t.Fatalf("failed to simulate a partial install: state=%q, writes=%t, calls=%d", state, wrote, calls)
	}
	if state, wrote, err := kubernetesInstallOperation(ctx, cfg, op, false, nil); state != "" || wrote || err != nil {
		t.Fatal("partial install was reported as ready")
	}
	resume, err := PlanKubernetesInstall(ctx, path, "delivery-site", "v1")
	if err != nil || resume != plan {
		t.Fatalf("partial install could not be reviewed again: %v", err)
	}
	op.ID = "kube-site-resume"
	if _, wrote, err := kubernetesInstallOperation(ctx, cfg, op, true, func(context.Context) error { return nil }); !wrote || err != nil {
		t.Fatalf("approved recovery made no progress: %v", err)
	}
	for {
		state, wrote, err := kubernetesInstallOperation(ctx, cfg, op, false, nil)
		if wrote || err != nil {
			t.Fatalf("observation failed or performed writes: %v", err)
		}
		if state == "running" {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal("k3s app did not become ready")
		case <-time.After(time.Second):
		}
	}
}
