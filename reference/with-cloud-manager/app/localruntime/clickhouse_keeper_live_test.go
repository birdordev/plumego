package localruntime

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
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
	topology, ok := plan.keeperPlan()
	if !ok || len(topology.Shards) == 0 {
		t.Fatal("expected a valid Keeper recovery fixture")
	}
	if os.Getenv("PLUMEGO_KEEPER_REQUIRE_MULTISHARD") == "1" && (len(topology.Shards) != 2 || topology.Shards[0].Rows == topology.Shards[1].Rows) {
		t.Fatal("expected two Keeper shards with distinct data baselines")
	}
	var replicaCount int
	for _, shard := range topology.Shards {
		if len(shard.Replicas) != 2 {
			t.Fatal("each fixture shard must have two replicas")
		}
		replicaCount += len(shard.Replicas)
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
	if os.Getenv("PLUMEGO_KEEPER_RESTART_DURING_AUTHORIZATION") == "1" {
		plan = verifyKeeperAuthorizationDrift(t, profile, cfg, op)
		op.Plan = plan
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
	grantRemainder := func(context.Context) error {
		calls++
		return nil
	}
	state, sent, report, err := keeperApprovalOperation(ctx, cfg, second, true, grantRemainder)
	if err != nil || state != "restored" || !sent || report == nil || !report.ObjectivesMet || report.Healthy != replicaCount || calls != replicaCount-1 {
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

func verifyKeeperAuthorizationDrift(t *testing.T, profile string, cfg collectorConfig, op Operation) OperationPlan {
	t.Helper()
	var fixture delivery.KeeperApprovalProfile
	if err := delivery.DecodeFile(profile, &fixture); err != nil {
		t.Fatal(err)
	}
	replica := fixture.Topology.Replicas[0]
	ctx := t.Context()
	calls := 0
	restart := func(ctx context.Context) error {
		calls++
		return exec.CommandContext(ctx, replica.DockerBinary, "--host", "unix://"+replica.EngineSocket, "restart", replica.ContainerID).Run()
	}
	state, sent, report, err := keeperApprovalOperation(ctx, cfg, op, true, restart)
	if sent || state != "" || report != nil || calls != 1 || err == nil || !strings.Contains(err.Error(), "native_restore_baseline") {
		t.Fatalf("replica changed during write authorization: %q sent=%t calls=%d error=%v", state, sent, calls, err)
	}
	deadline := time.Now().Add(45 * time.Second)
	for {
		fresh, err := PlanClickHouseKeeper(ctx, profile)
		if err == nil {
			if fresh.SHA256 == op.Plan.SHA256 {
				t.Fatal("container restart did not invalidate its approved plan")
			}
			return fresh
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			t.Fatalf("replan after isolated replica restart: %v", err)
		}
		time.Sleep(250 * time.Millisecond)
	}
}
