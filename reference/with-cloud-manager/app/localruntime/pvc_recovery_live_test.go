package localruntime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func TestLivePVCRecovery(t *testing.T) {
	profile, mount := os.Getenv("PLUMEGO_PVC_RECOVERY_PROFILE"), os.Getenv("PLUMEGO_PVC_RECOVERY_MOUNT")
	if profile == "" || mount == "" {
		t.Skip("set PLUMEGO_PVC_RECOVERY_PROFILE and PLUMEGO_PVC_RECOVERY_MOUNT inside the transfer pod")
	}
	ctx := t.Context()
	plan, err := PlanPVCRecovery(ctx, profile)
	if err != nil || !plan.valid() || !plan.renewable() {
		t.Fatalf("plan: %+v %v", plan, err)
	}
	cfg := collectorConfig{PVCRecoveries: []string{profile}}
	now := time.Now().UTC()
	op := Operation{OperationInput: OperationInput{ID: "pvc-drill", Plan: plan}, WriteAuthorizedAt: &now}
	destination := filepath.Join(mount, plan.Resource)
	deny := func(context.Context) error { return errors.New("approval revoked") }
	if state, dispatched, report := pvcRecoveryOperation(ctx, cfg, op, true, deny); state != "" || dispatched || report != nil {
		t.Fatal("denied request was dispatched")
	}
	if _, err := os.Stat(destination); !os.IsNotExist(err) {
		t.Fatalf("target changed before approval: %v", err)
	}
	var calls int
	revoke := func(context.Context) error {
		calls++
		if calls == 1 {
			return nil
		}
		return deny(ctx)
	}
	if state, dispatched, report := pvcRecoveryOperation(ctx, cfg, op, true, revoke); state != "" || !dispatched || report != nil || calls != 2 {
		t.Fatalf("revoked final publication: %q %v %d", state, dispatched, calls)
	}
	if _, err := os.Stat(destination); !os.IsNotExist(err) {
		t.Fatalf("target changed after revocation: %v", err)
	}
	authorize := func(context.Context) error { return nil }
	state, dispatched, report := pvcRecoveryOperation(ctx, cfg, op, true, authorize)
	if state != "restored" || !dispatched || report == nil || !report.ObjectivesMet {
		t.Fatalf("recovery: %q %v %+v", state, dispatched, report)
	}
	state, dispatched, observed := pvcRecoveryOperation(ctx, cfg, op, false, deny)
	if state != "restored" || dispatched || observed == nil || *observed != *report {
		t.Fatalf("read-only reconciliation: %q %v %+v", state, dispatched, observed)
	}
	if state, dispatched, report := pvcRecoveryOperation(ctx, cfg, op, true, authorize); state != "" || dispatched || report != nil {
		t.Fatal("same request overwrote the destination")
	}
	summary, _ := plan.pvcRecoveryPlan()
	if _, _, err := delivery.ExecutePVCRecovery(ctx, profile, "another-operation", plan.SHA256, summary, false, nil); err == nil {
		t.Fatal("another operation reused the receipt")
	}
	if err := os.WriteFile(filepath.Join(destination, "data", summary.Sample), []byte("mutated"), 0600); err != nil {
		t.Fatal(err)
	}
	if state, dispatched, report := pvcRecoveryOperation(ctx, cfg, op, false, deny); state != "" || dispatched || report != nil {
		t.Fatal("reconciliation accepted a mutated sample")
	}
}
