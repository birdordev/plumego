package localruntime

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

func TestLiveKeeperApproval(t *testing.T) {
	profile := os.Getenv("PLUMEGO_KEEPER_APPROVAL")
	if profile == "" {
		t.Skip("set a disposable ClickHouse Keeper recovery approval profile")
	}
	ctx := t.Context()
	plan, err := PlanClickHouseKeeper(ctx, profile)
	if err != nil || !plan.valid() || !plan.renewable() {
		t.Fatalf("plan: %+v %v", plan, err)
	}
	topology, _ := plan.keeperPlan()
	if len(topology.Shards) != 1 || len(topology.Shards[0].Replicas) != 2 {
		t.Fatal("expected a two-replica Keeper recovery fixture")
	}
	cfg := collectorConfig{KeeperApprovals: []string{profile}}
	now := time.Now().UTC()
	op := Operation{OperationInput: OperationInput{ID: "keeper-first", Plan: plan}}
	revoked := errors.New("approval revoked")
	deny := func(context.Context) error { return revoked }
	if state, sent, report, err := keeperApprovalOperation(ctx, cfg, op, true, deny); state != "" || sent || report != nil || err == nil {
		t.Fatal("unapproved recovery sent a command")
	}
	if state, sent, report, err := keeperApprovalOperation(ctx, cfg, op, false, deny); state != keeperNotDispatched || sent || report != nil || err != nil {
		t.Fatal("unapproved recovery was not closed with a precise result")
	}
	op.WriteAuthorizedAt = &now
	var calls int
	stopAfterFirst := func(call context.Context) error {
		calls++
		if calls == 1 {
			return nil
		}
		return deny(call)
	}
	if state, sent, report, err := keeperApprovalOperation(ctx, cfg, op, true, stopAfterFirst); state != "" || !sent || report != nil || calls != 2 || !errors.Is(err, revoked) {
		t.Fatalf("partial recovery: %q %v %d", state, sent, calls)
	}
	if state, sent, report, err := keeperApprovalOperation(ctx, cfg, op, false, deny); state != "" || sent || report != nil || err == nil {
		t.Fatal("observation closed or modified a partial recovery")
	}
	reissue, err := PlanClickHouseKeeper(ctx, profile)
	if err != nil || reissue != plan {
		t.Fatalf("partial plan changed the approved data baseline: %+v %v", reissue, err)
	}
	now = time.Now().UTC()
	second := Operation{OperationInput: OperationInput{ID: "keeper-second", Plan: reissue}, WriteAuthorizedAt: &now}
	calls = 0
	state, sent, report, err := keeperApprovalOperation(ctx, cfg, second, true, stopAfterFirst)
	if err != nil || state != "restored" || !sent || report == nil || !report.ObjectivesMet || report.Healthy != 2 || calls != 1 {
		t.Fatalf("approved remainder: %q %v %d %+v", state, sent, calls, report)
	}
	state, sent, observed, err := keeperApprovalOperation(ctx, cfg, second, false, deny)
	if err != nil || state != "restored" || sent || observed == nil || *observed != *report {
		t.Fatalf("receipt readback: %q %v %+v", state, sent, observed)
	}
	if state, sent, report, err := keeperApprovalOperation(ctx, cfg, second, true, deny); state != "" || sent || report != nil || err == nil {
		t.Fatal("a healthy replica was sent a recovery command again")
	}
}
