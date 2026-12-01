package cloudtest

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/birdordev/plumego/x/messaging/mq"
	mqstore "github.com/birdordev/plumego/x/messaging/mq/store"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/internal/delivery"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

const workerLossLoadSeconds = 15

func TestAcceptancePriorityCloudWorkerLossUnderLoad(t *testing.T) {
	binary := os.Getenv("CLOUD_MANAGER_TEST_WORKER_LOSS_BINARY")
	if binary == "" {
		t.Skip("provide the Linux cloud-manager binary for the Worker loss drill")
	}
	if runtime.GOOS != "linux" {
		t.Fatal("Worker loss drill requires Linux certificate-file trust")
	}
	for _, target := range priorityRolloutTargets() {
		t.Run(target.provider, func(t *testing.T) {
			t.Parallel()
			exerciseWorkerLossUnderLoad(t, binary, target)
		})
	}
}

func exerciseWorkerLossUnderLoad(t *testing.T, binary string, target rolloutPowerTarget) {
	t.Helper()
	primary, _, _ := newPITRClusters(t)
	db := primary.start(t)
	rolloutMigrate(t, binary, primary.dsn())
	gate, handler := newWorkerLossProvider(t, target)
	seedPowerDrillData(t, db, gate.primary, target.parked)
	sink, err := delivery.NewDestination(delivery.Config{ID: "worker-loss-fixture", Tenant: "tenant", Project: "project",
		Endpoint: "https://receiver.invalid/events", Secret: "fixture-worker-loss-outbox-key-over-32-bytes"})
	if err != nil {
		t.Fatal(err)
	}
	if err := delivery.NewStore(db).Register(t.Context(), sink); err != nil {
		t.Fatal(err)
	}
	pitrExec(t, db, `UPDATE cmp_inventory_scopes SET completed_at=clock_timestamp(),completed_credential_revision=credential_revision;
		INSERT INTO cmp_inventory_schedules(tenant_id,account_id,region,kind,interval_seconds,next_at)
		SELECT tenant_id,account_id,region,kind,300,clock_timestamp()+interval '5 minutes' FROM cmp_inventory_scopes`)
	api := startRolloutAPI(t, binary, primary.dsn(), rolloutAddress(t))
	api.waitProbe(t, "/readyz", http.StatusOK)
	workers := rolloutWorkerProcessStarter(t, primary.dsn(), pitrWorkerProfile(t, gate.primary), "short", target.hosts, handler)
	defer gate.releaseMissingResponse()
	defer gate.releaseRecoveryRead()
	const lost, alive = "cmp-mixed-loss-original", "cmp-mixed-loss-survivor"
	terminate := workers(binary, "dispatch", lost)
	waitCapacityWorker(t, db, lost, true)
	from := time.Now().UTC().Add(2 * time.Second).Truncate(time.Microsecond)
	until := from.Add(workerLossLoadSeconds * time.Second)
	assetResult := startWorkerLossAssetLoad(t, api, target, from)
	timer := time.NewTimer(time.Until(from))
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}
	critical := submitWorkerLossPower(t, api, target, target.instance, "capacity-lost-worker")
	waitLossStage(t, gate.firstEffect, "initial provider effect", 8*time.Second)
	oldOwner, leaseUntil := readWorkerLossLease(t, db, critical.ID)
	assertPITREvidence(t, db, critical.ID, "applying", "leased", false)
	keep := workers(binary, "dispatch", alive)
	defer keep(false)
	waitCapacityWorker(t, db, alive, true)
	beforeKill := capacityDatabaseTime(t, db)
	terminate(true)
	gate.killed.Store(true)
	gate.releaseMissingResponse()
	waitCapacityWorker(t, db, lost, false)
	afterKill := capacityDatabaseTime(t, db)
	if beforeKill.Before(from) || !afterKill.Before(until) || !afterKill.Before(leaseUntil) {
		t.Fatalf("Worker loss escaped the load or live lease window: start=%s after=%s load end=%s lease=%s", beforeKill, afterKill, until, leaseUntil)
	}
	api.waitProbe(t, "/readyz", http.StatusOK)
	other := submitWorkerLossPower(t, api, target, target.parked, "capacity-surviving-worker")
	waitLossStage(t, gate.otherEffect, "surviving Worker provider effect", 8*time.Second)
	otherEffectAt := capacityDatabaseTime(t, db)
	if !otherEffectAt.Before(until) || other.CreatedAt.Before(afterKill) || other.ID == critical.ID {
		t.Fatalf("surviving Worker did not process a new operation during load: accepted=%s dispatched=%s", other.CreatedAt, otherEffectAt)
	}
	if got := submitWorkerLossPower(t, api, target, target.instance, "capacity-lost-worker"); got.ID != critical.ID {
		t.Fatal("idempotent replay changed the acknowledged receipt after loss")
	}
	pitrWait(t, "surviving Worker settling the independent operation", func(ctx context.Context) (bool, error) {
		var done bool
		err := db.QueryRowContext(ctx, "SELECT status='done' FROM cmp_operation_tasks WHERE id=$1", other.ID).Scan(&done)
		return done, err
	})
	if gotOwner, gotUntil := readWorkerLossLease(t, db, critical.ID); gotOwner != oldOwner || !gotUntil.Equal(leaseUntil) {
		t.Fatal("old task was reclaimed or its persisted lease was altered before expiry")
	}
	t.Logf("Worker exit within load, surviving dispatch after %s, original lease expires in %s",
		otherEffectAt.Sub(afterKill).Round(time.Millisecond), leaseUntil.Sub(capacityDatabaseTime(t, db)).Round(time.Second))
	waitLossStage(t, gate.recoveryRead, "observable takeover after original lease expiry", time.Until(leaseUntil)+15*time.Second)
	newOwner, _ := readWorkerLossLease(t, db, critical.ID)
	recoveredAt := capacityDatabaseTime(t, db)
	if newOwner == oldOwner || recoveredAt.Before(leaseUntil) {
		t.Fatal("read-only recovery used the old lease or began before it expired")
	}
	queueCfg := mqstore.DefaultSQLConfig()
	queueCfg.Table = "cmp_operation_tasks"
	if err := mqstore.NewSQL(db, queueCfg).Ack(t.Context(), critical.ID, oldOwner, recoveredAt); !errors.Is(err, mq.ErrLeaseLost) {
		t.Fatalf("stale Worker acknowledged the adopted task: %v", err)
	}
	gate.releaseRecoveryRead()
	pitrWait(t, "surviving Worker settling the lost operation", func(ctx context.Context) (bool, error) {
		var done bool
		err := db.QueryRowContext(ctx, "SELECT status='done' FROM cmp_operation_tasks WHERE id=$1", critical.ID).Scan(&done)
		return done, err
	})
	assertPITREvidence(t, db, critical.ID, "succeeded", "done", true)
	assertPITREvidence(t, db, other.ID, "succeeded", "done", true)
	settledAt := capacityDatabaseTime(t, db)
	if gate.primary.writes.Load() != 1 || gate.other.writes.Load() != 1 {
		t.Fatalf("unexpected provider effects: original=%d independent=%d", gate.primary.writes.Load(), gate.other.writes.Load())
	}
	select {
	case result := <-assetResult:
		if result.err != nil {
			t.Fatal(result.err)
		}
		sample := result.report.Cases[0]
		t.Logf("asset queries during load=%d, p95=%.2fms, inventory rounds=%d", sample.Succeeded, sample.P95MS, len(result.report.Inventory.Rounds))
		evidence := workerLossEvidence{Provider: target.provider, KillRequestedAt: beforeKill, WorkerAbsentAt: afterKill,
			IndependentDispatchAt: otherEffectAt, OriginalLeaseUntil: leaseUntil, TakeoverAt: recoveredAt, SettledAt: settledAt,
			LostWorkerOperation: critical.ID, IndependentOperation: other.ID, AssetReport: result.report}
		data, err := json.Marshal(evidence)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("worker_loss_capacity=%s", data)
	case <-time.After(38 * time.Second):
		t.Fatal("mixed-load report did not finish")
	}
	t.Logf("operation recovered after natural lease expiry, takeover lag=%s, confirmed operations lost=0, duplicate effects=0",
		recoveredAt.Sub(leaseUntil).Round(time.Millisecond))
}

type workerLossEvidence struct {
	Provider              string                         `json:"provider"`
	KillRequestedAt       time.Time                      `json:"kill_requested_at"`
	WorkerAbsentAt        time.Time                      `json:"worker_absent_at"`
	IndependentDispatchAt time.Time                      `json:"independent_dispatch_at"`
	OriginalLeaseUntil    time.Time                      `json:"original_lease_until"`
	TakeoverAt            time.Time                      `json:"takeover_at"`
	SettledAt             time.Time                      `json:"settled_at"`
	LostWorkerOperation   string                         `json:"lost_worker_operation"`
	IndependentOperation  string                         `json:"independent_operation"`
	AssetReport           commands.AssetCapacityEvidence `json:"asset_report"`
}

type workerLossLoadResult struct {
	report commands.AssetCapacityEvidence
	err    error
}

func startWorkerLossAssetLoad(t *testing.T, api rolloutAPI, target rolloutPowerTarget, from time.Time) <-chan workerLossLoadResult {
	t.Helper()
	count := 2
	cohort := latencyGateFixtureCase(target.provider, target.provider)
	cohort.Region, cohort.MinimumAccepted, cohort.MinimumSuccessBPS = target.region, 2, 10000
	cohort.Queue.MaximumP95MS, cohort.Convergence.MaximumP95MS = latencyGateNumber(10000), latencyGateNumber(110000)
	manifest, err := json.Marshal(commands.AssetCapacityManifest{Tenant: "tenant", Project: "project", Workers: 4, Rate: 20,
		DurationSeconds: workerLossLoadSeconds, MaxP95MS: 250,
		Cases: []commands.AssetCapacityQueryCase{{Name: "instances", Kind: provider.Instance, Account: target.provider, Limit: 5, ExpectedItems: &count}},
		Inventory: &commands.AssetCapacityInventoryManifest{IntervalSeconds: 2, Scopes: []inventory.FreshnessScopeKey{{Provider: target.provider,
			Account: target.provider, Region: target.region, Kind: "instance"}}},
		Operations: &commands.AssetCapacityOperationsManifest{StartAt: from, SettleSeconds: 90, Cases: []commands.OperationLatencyGateCase{cohort}}})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan workerLossLoadResult, 1)
	ctx := t.Context()
	go func() {
		var output bytes.Buffer
		err := commands.RunGovernanceClient(ctx, []string{"asset-capacity", "tenant", "project"}, "http://"+api.address,
			pitrServiceToken, bytes.NewReader(manifest), &output, nil)
		if err != nil {
			done <- workerLossLoadResult{err: fmt.Errorf("degraded capacity report: %w (%s)", err, output.String())}
			return
		}
		var result workerLossLoadResult
		result.err = json.Unmarshal(output.Bytes(), &result.report)
		if result.err == nil && (!result.report.ThresholdMet || len(result.report.Cases) != 1 || result.report.Inventory == nil || result.report.Operations == nil) {
			result.err = errors.New("degraded capacity report missed an expected phase")
		}
		done <- result
	}()
	return done
}

func submitWorkerLossPower(t *testing.T, api rolloutAPI, target rolloutPowerTarget, asset, key string) operations.Operation {
	t.Helper()
	body, err := json.Marshal(operations.Input{Account: target.provider, Region: target.region, AssetID: asset, Action: "start"})
	if err != nil {
		t.Fatal(err)
	}
	return decodeRollout[operations.Operation](t, api, http.MethodPost, rolloutOperations, key, body, http.StatusAccepted)
}

func waitCapacityWorker(t *testing.T, db *sql.DB, name string, present bool) {
	t.Helper()
	pitrWait(t, "Worker database connection state", func(ctx context.Context) (bool, error) {
		var found bool
		err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE application_name=$1)", name).Scan(&found)
		return found == present, err
	})
}

func readWorkerLossLease(t *testing.T, db *sql.DB, id string) (string, time.Time) {
	t.Helper()
	var owner string
	var until time.Time
	if err := db.QueryRowContext(t.Context(), "SELECT lease_owner,lease_until FROM cmp_operation_tasks WHERE id=$1 AND status='leased'", id).
		Scan(&owner, &until); err != nil || owner == "" {
		t.Fatalf("could not read active operation lease: %v", err)
	}
	return owner, until
}

func capacityDatabaseTime(t *testing.T, db *sql.DB) time.Time {
	t.Helper()
	var stamp time.Time
	if err := db.QueryRowContext(t.Context(), "SELECT clock_timestamp()").Scan(&stamp); err != nil {
		t.Fatal(err)
	}
	return stamp
}

func waitLossStage(t *testing.T, reached <-chan struct{}, stage string, timeout time.Duration) {
	t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-reached:
	case <-timer.C:
		t.Fatalf("timed out waiting for %s", stage)
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}
}
