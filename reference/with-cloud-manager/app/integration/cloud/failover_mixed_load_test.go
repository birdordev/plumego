package cloudtest

import (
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

	"github.com/birdordev/plumego/contract"
	"github.com/birdordev/plumego/x/messaging/mq"
	mqstore "github.com/birdordev/plumego/x/messaging/mq/store"

	"with-cloud-manager/internal/delivery"
	"with-cloud-manager/internal/operations"
)

func TestAcceptancePriorityCloudDatabaseFailoverUnderLoad(t *testing.T) {
	binary := os.Getenv("CLOUD_MANAGER_TEST_MIXED_FAILOVER_BINARY")
	if binary == "" {
		t.Skip("provide the Linux cloud-manager binary for the mixed-load failover drill")
	}
	if runtime.GOOS != "linux" {
		t.Fatal("mixed-load failover drill requires Linux certificate-file trust")
	}
	for _, target := range priorityRolloutTargets() {
		t.Run(target.provider, func(t *testing.T) {
			t.Parallel()
			exerciseMixedDatabaseFailover(t, binary, target)
		})
	}
}

func exerciseMixedDatabaseFailover(t *testing.T, binary string, target rolloutPowerTarget) {
	t.Helper()
	primary, standby, _ := newPITRClusters(t)
	source := primary.start(t)
	rolloutMigrate(t, binary, primary.dsn())
	gate, handler := newWorkerLossProvider(t, target)
	defer gate.releaseMissingResponse()
	defer gate.releaseRecoveryRead()
	seedPowerDrillData(t, source, gate.primary, target.parked)
	seedRolloutAuditReader(t, source)
	sink, err := delivery.NewDestination(delivery.Config{ID: "mixed-failover-fixture", Tenant: "tenant", Project: "project",
		Endpoint: "https://receiver.invalid/events", Secret: "fixture-mixed-failover-key-over-32-bytes"})
	if err != nil {
		t.Fatal(err)
	}
	if err := delivery.NewStore(source).Register(t.Context(), sink); err != nil {
		t.Fatal(err)
	}
	replica := startCloudFailoverStandby(t, primary, standby, source)
	writer := cloudFailoverWriter(t, primary, standby)
	dsn := cloudFailoverDSN(t, primary, standby)
	api := startRolloutAPI(t, binary, dsn, rolloutAddress(t))
	api.waitProbe(t, "/readyz", http.StatusOK)
	workers := rolloutWorkerProcessStarter(t, dsn, pitrWorkerProfile(t, gate.primary), "short", target.hosts, handler)
	stopOriginal := workers(binary, "dispatch", "cmp-mixed-failover-original")
	waitCapacityWorker(t, source, "cmp-mixed-failover-original", true)

	admin := api
	admin.credential = rolloutAuditToken
	policy := rolloutProject + "/cloud-accounts/" + target.provider + "/operation-rollout"
	allowed := fmt.Sprintf(`{"rules":[{"region":%q,"action":"start"},{"region":%q,"action":"stop"}]}`, target.region, target.region)
	setRolloutAccount(t, admin, http.MethodPut, policy, `"0"`, allowed)
	confirmed := submitWorkerLossPower(t, api, target, target.parked, "failover-confirmed")
	waitPITRDone(t, writer, confirmed.ID)
	deliveryID := assertPITREvidence(t, replica, confirmed.ID, "succeeded", "done", true)
	critical := submitWorkerLossPower(t, api, target, target.instance, "failover-in-flight")
	waitLossStage(t, gate.firstEffect, "provider effect before database loss", 8*time.Second)
	owner, leaseUntil := readWorkerLossLease(t, replica, critical.ID)
	assertPITREvidence(t, replica, critical.ID, "applying", "leased", false)
	setRolloutAccount(t, admin, http.MethodPut, policy, `"1"`, `{"rules":[]}`)
	staleConnection, err := source.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := staleConnection.Close(); err != nil && !errors.Is(err, sql.ErrConnDone) {
			t.Error(err)
		}
	}()

	watch := startFailoverWatch(t, api, critical.ID)
	startingCursor := watch.assertStarted(t)
	load := startFailoverMixedReads(t, api, target)
	load.wait(t, failoverBefore)
	load.phase.Store(failoverTransition)
	disruptedAt := time.Now().UTC()
	pitrCommand(t, "pg_ctl", "-D", primary.data, "-m", "immediate", "-w", "stop")
	assertCloudPrimaryStopped(t, primary)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	_, staleWrite := staleConnection.ExecContext(ctx, "UPDATE cmp_cloud_accounts SET mode='read_only' WHERE account_id=$1", target.provider)
	cancel()
	if staleWrite == nil {
		t.Fatal("connection to the stopped primary still accepted writes")
	}
	api.waitProbe(t, "/healthz", http.StatusOK)
	api.waitProbe(t, "/readyz", http.StatusServiceUnavailable)
	load.phase.Store(failoverUnavailable)
	payload, err := json.Marshal(operations.Input{Account: target.provider, Region: target.region, AssetID: target.parked, Action: "stop"})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		assertMixedWriteRejected(t, api, fmt.Sprintf("failover-retry-%d", i), payload, http.StatusServiceUnavailable, contract.CodeUnavailable)
	}
	load.wait(t, failoverUnavailable)
	watch.assertUnavailable(t, startingCursor)
	stopOriginal(true)
	gate.killed.Store(true)
	gate.releaseMissingResponse()

	load.phase.Store(failoverTransition)
	pitrCommand(t, "pg_ctl", "-D", standby.data, "-w", "-t", "20", "promote")
	api.waitProbe(t, "/readyz", http.StatusOK)
	readyAt := time.Now().UTC()
	load.phase.Store(failoverRecovered)
	assertCloudPrimaryStopped(t, primary)
	if got := assertPITREvidence(t, writer, confirmed.ID, "succeeded", "done", true); got != deliveryID {
		t.Fatal("promotion changed the confirmed event identity")
	}
	if currentOwner, currentExpiry := readWorkerLossLease(t, writer, critical.ID); currentOwner != owner || !currentExpiry.Equal(leaseUntil) {
		t.Fatal("promotion changed the original lease before expiry")
	}
	assertMixedWriteRejected(t, api, "failover-retry-frozen", payload, http.StatusForbidden, contract.CodeForbidden)
	var accepted int
	if err := writer.QueryRowContext(t.Context(), "SELECT count(*) FROM cmp_instance_operations WHERE idempotency_key LIKE 'failover-retry-%'").Scan(&accepted); err != nil || accepted != 0 {
		t.Fatalf("failed or frozen requests persisted operations: count=%d error=%v", accepted, err)
	}
	stopObserver := workers(binary, "observe-only", "cmp-mixed-failover-observer")
	load.wait(t, failoverRecovered)
	reads := load.report(t)

	waitLossStage(t, gate.recoveryRead, "read-only reconciliation after lease expiry", time.Until(leaseUntil)+15*time.Second)
	takeoverAt := capacityDatabaseTime(t, writer).UTC()
	newOwner, _ := readWorkerLossLease(t, writer, critical.ID)
	if newOwner == owner || takeoverAt.Before(leaseUntil) {
		t.Fatal("read-only reconciliation did not acquire a new lease after the original expired")
	}
	queue := mqstore.DefaultSQLConfig()
	queue.Table = "cmp_operation_tasks"
	if err := mqstore.NewSQL(writer, queue).Ack(t.Context(), critical.ID, owner, takeoverAt); !errors.Is(err, mq.ErrLeaseLost) {
		t.Fatalf("stale lease acknowledged work on the promoted primary: %v", err)
	}
	gate.releaseRecoveryRead()
	waitPITRDone(t, writer, critical.ID)
	assertPITREvidence(t, writer, critical.ID, "succeeded", "done", true)
	assertRolloutOperation(t, api, critical.ID, "succeeded")
	settledAt := capacityDatabaseTime(t, writer).UTC()
	watchedEvents := watch.assertCompleted(t, api, critical.ID)
	stopObserver(false)
	if gate.primary.writes.Load() != 1 || gate.other.writes.Load() != 1 {
		t.Fatal("observation before resuming dispatch repeated or lost an effect")
	}

	setRolloutAccount(t, admin, http.MethodPut, policy, `"2"`, allowed)
	replayed := submitWorkerLossPower(t, api, target, target.parked, "failover-confirmed")
	if replayed.ID != confirmed.ID || replayed.Status != "succeeded" {
		t.Fatal("confirmed receipt could not be replayed after failover")
	}
	retried := decodeRollout[operations.Operation](t, api, http.MethodPost, rolloutOperations, "failover-retry-0", payload, http.StatusAccepted)
	if retried.ID == "" || retried.ID == confirmed.ID || retried.ID == critical.ID {
		t.Fatal("retry after thaw did not receive a distinct operation ID")
	}
	resumed := workers(binary, "dispatch", "cmp-mixed-failover-resumed")
	waitPITRDone(t, writer, retried.ID)
	resumed(false)
	assertPITREvidence(t, writer, retried.ID, "succeeded", "done", true)
	if gate.primary.writes.Load() != 1 || gate.other.writes.Load() != 2 || gate.other.running.Load() {
		t.Fatal("write after thaw did not produce exactly one expected provider effect")
	}
	evidence, err := json.Marshal(mixedFailoverEvidence{
		Provider: target.provider, DisruptedAt: disruptedAt, ReadyAt: readyAt, OriginalLeaseUntil: leaseUntil.UTC(),
		TakeoverAt: takeoverAt, SettledAt: settledAt, ConfirmedOperation: confirmed.ID,
		RecoveredOperation: critical.ID, RetriedOperation: retried.ID, ReadPhases: reads, WatchedEvents: watchedEvents,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("mixed_db_failover=%s", evidence)
}

type mixedFailoverEvidence struct {
	Provider           string               `json:"provider"`
	DisruptedAt        time.Time            `json:"disrupted_at"`
	ReadyAt            time.Time            `json:"ready_at"`
	OriginalLeaseUntil time.Time            `json:"original_lease_until"`
	TakeoverAt         time.Time            `json:"takeover_at"`
	SettledAt          time.Time            `json:"settled_at"`
	ConfirmedOperation string               `json:"confirmed_operation"`
	RecoveredOperation string               `json:"recovered_operation"`
	RetriedOperation   string               `json:"retried_operation"`
	ReadPhases         []mixedFailoverReads `json:"read_phases"`
	WatchedEvents      int                  `json:"watched_events"`
}
