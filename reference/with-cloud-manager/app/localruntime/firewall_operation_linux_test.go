package localruntime

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func TestLiveManagedFirewallApproval(t *testing.T) {
	path := os.Getenv("CMP_TEST_FIREWALL_APPROVAL_PROFILE")
	if path == "" {
		t.Skip("requires a dedicated firewall approval profile in a disposable namespace")
	}
	var profile delivery.FirewallApprovalProfile
	if err := delivery.DecodeFile(path, &profile); err != nil {
		t.Fatal(err)
	}
	var guard delivery.FirewallGuard
	if err := delivery.DecodeFile(profile.Guard, &guard); err != nil || guard.Namespace == "" {
		t.Fatalf("named network namespace required: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Duration(guard.RollbackSeconds+30)*time.Second)
	defer cancel()
	plan, err := PlanManagedFirewall(ctx, path)
	if err != nil || !plan.valid() {
		t.Fatalf("bad approval plan: %+v %v", plan, err)
	}
	config := collectorConfig{FirewallChanges: []string{path}, OperationWorkers: 1}
	op := Operation{OperationInput: OperationInput{ID: "firewall-approved-fixture", Plan: plan}}
	deny := func(context.Context) error { return errors.New("operation is not authorized") }
	if state, dispatched, err := managedFirewallOperation(ctx, config, op, true, deny); state != "" || dispatched || err == nil {
		t.Fatalf("unauthorized firewall operation: %q %t %v", state, dispatched, err)
	}
	if _, err := delivery.FirewallChangeStatus(ctx, guard.StateDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unauthorized operation created a rollback ticket: %v", err)
	}
	gates := 0
	allow := func(context.Context) error { gates++; return nil }
	if state, dispatched, err := managedFirewallOperation(ctx, config, op, true, allow); err != nil || state != "guarded" || !dispatched || gates != 2 {
		t.Fatalf("approved firewall operation got state=%q dispatched=%t gates=%d err=%v", state, dispatched, gates, err)
	}
	ticket, err := delivery.FirewallChangeStatus(ctx, guard.StateDir)
	if err != nil || ticket.OperationID != op.ID || ticket.State != "pending" || ticket.AppliedSHA256 == "" {
		t.Fatalf("missing guarded firewall ticket: %+v %v", ticket, err)
	}
	wrong := op
	wrong.ID = "another-firewall-operation"
	if state, dispatched, err := managedFirewallOperation(ctx, config, wrong, false, nil); err != nil || state != "" || dispatched {
		t.Fatal("read-only reconciliation accepted a different approval ID")
	}
	if state, dispatched, err := managedFirewallOperation(ctx, config, op, false, nil); err != nil || state != "guarded" || dispatched {
		t.Fatalf("guarded application did not reconcile: %q %t %v", state, dispatched, err)
	}
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		state, dispatched, err := managedFirewallOperation(ctx, config, op, false, nil)
		if err != nil {
			t.Fatal(err)
		}
		if dispatched {
			t.Fatal("reconciliation dispatched a second firewall write")
		}
		if state == "firewall_reverted" {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("systemd did not independently roll back the approved rules: %s", state)
		case <-tick.C:
		}
	}
}
