package cloudtest

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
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
	runMixedFailoverMatrix(t, mixedFailoverConfig{})
}

func TestAcceptancePriorityCloudDatabaseFailoverWithLostAdmission(t *testing.T) {
	runMixedFailoverMatrix(t, mixedFailoverConfig{dropReceipt: true})
}

func TestAcceptancePriorityCloudDatabaseFailoverAtCapacity(t *testing.T) {
	runMixedFailoverMatrix(t, mixedFailoverConfig{dropReceipt: true, capacity: true})
}

type mixedFailoverConfig struct {
	dropReceipt bool
	capacity    bool
}

func runMixedFailoverMatrix(t *testing.T, config mixedFailoverConfig) {
	t.Helper()
	binary := os.Getenv("CLOUD_MANAGER_TEST_MIXED_FAILOVER_BINARY")
	if binary == "" {
		t.Skip("provide the Linux cloud-manager binary for the mixed-load failover drill")
	}
	if runtime.GOOS != "linux" {
		t.Fatal("mixed-load failover drill requires Linux certificate-file trust")
	}
	revision := cleanCandidateBuildRevision(t, binary)
	if revision == "" {
		t.Fatal("主备切换演练须使用干净提交构建的候选程序")
	}
	for _, target := range priorityRolloutTargets() {
		t.Run(target.provider, func(t *testing.T) {
			if !config.capacity {
				t.Parallel()
			}
			exerciseMixedDatabaseFailover(t, binary, revision, target, config)
		})
	}
}

func exerciseMixedDatabaseFailover(t *testing.T, binary, revision string, target rolloutPowerTarget, config mixedFailoverConfig) {
	t.Helper()
	primary, standby, _ := newPITRClusters(t)
	source := primary.start(t)
	rolloutMigrate(t, binary, primary.dsn())
	gate, handler := newWorkerLossProvider(t, target)
	defer gate.releaseMissingResponse()
	defer gate.releaseRecoveryRead()
	seedPowerDrillData(t, source, gate.primary, target.parked)
	seedRolloutAuditReader(t, source)
	seedSignedOverlapPeer(t, source, gate.primary)
	profile := smallFailoverReadProfile(target)
	if config.capacity {
		seedAssetCapacityData(t, source)
		seedAssetCapacityIsolation(t, source)
		profile = capacityFailoverReadProfile()
		assertFailoverAssetCapacitySize(t, source)
	}
	pitrExec(t, source, `CREATE ROLE admission_reader LOGIN;
		GRANT USAGE ON SCHEMA public TO admission_reader;
		GRANT SELECT ON cmp_instance_operations, cmp_operation_batches, cmp_operation_batch_items, cmp_operation_approval_batches TO admission_reader`)
	receiver := startPITREventReceiver(t, filepath.Dir(primary.data), target, target.parked)
	if err := delivery.NewStore(source).Register(t.Context(), receiver.destination); err != nil {
		t.Fatal(err)
	}
	replica := startCloudFailoverStandby(t, primary, standby, source)
	writer := cloudFailoverWriter(t, primary, standby)
	dsn := cloudFailoverDSN(t, primary, standby)
	api := startMixedFailoverStandbyAPI(t, binary, dsn)
	api.waitProbe(t, "/readyz", http.StatusOK)
	releaseAPI := api
	var fault *mixedAdmissionReadbackRelay
	if config.dropReceipt {
		fault = startMixedAdmissionReadbackRelay(t, api, revision)
		releaseAPI = fault.api
	}
	workers := rolloutWorkerProcessStarter(t, dsn, pitrWorkerProfile(t, gate.primary), "short", target.hosts, handler)
	stopOriginal := workers(binary, "dispatch", "cmp-mixed-failover-original")
	waitCapacityWorker(t, source, "cmp-mixed-failover-original", true)

	admin := api
	admin.credential = rolloutAuditToken
	policy := rolloutProject + "/cloud-accounts/" + target.provider + "/operation-rollout"
	allowed := fmt.Sprintf(`{"rules":[{"region":%q,"action":"start"},{"region":%q,"action":"stop"}]}`, target.region, target.region)
	setRolloutAccount(t, admin, http.MethodPut, policy, `"0"`, allowed)
	admissions := measureMixedFailoverAdmissions(t, binary, revision, releaseAPI, target, config.dropReceipt)
	if fault != nil && len(fault.dropped) != 1 {
		t.Fatalf("客户端断连必须对应已在备库核验的实际 202: %s", admissions.client.output)
	}
	confirmed := readWorkerLossReceipt(t, api, mixedFailoverConfirmedKey)
	waitPITRDone(t, writer, confirmed.ID)
	deliveryID := assertPITREvidence(t, replica, confirmed.ID, "succeeded", "done", true)
	critical := readWorkerLossReceipt(t, api, mixedFailoverApplyingKey)
	if fault == nil {
		admissions.client.receiptTimes(t, confirmed.ID, critical.ID)
	} else {
		fault.assertDropped(t, admissions.client.output, confirmed.ID, critical)
	}
	waitLossStage(t, gate.firstEffect, "provider effect before database loss", 8*time.Second)
	owner, leaseUntil := readWorkerLossLease(t, replica, critical.ID)
	assertPITREvidence(t, replica, critical.ID, "applying", "leased", false)
	setRolloutAccount(t, admin, http.MethodPut, policy, `"1"`, `{"rules":[]}`)
	fence, frozenAt := freezeMixedFailover(t, binary, dsn, source)
	confirmedEvent := readWorkerLossEvents(t, api, revision, confirmed.ID, "succeeded")["succeeded"]
	dispatchEvent := readWorkerLossEvents(t, api, revision, critical.ID, "applying")["applying"]
	receiver.publish(t, source)
	archived := readMixedFailoverArchive(t, receiver, admissions, confirmed.ID, critical.ID)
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
	load := startFailoverMixedReads(t, api, profile)
	load.wait(t, failoverBefore)
	load.phase.Store(failoverTransition)
	recoveryPoint := mixedFailoverReplayPoint(t, replica, confirmedEvent.RecordedAt, dispatchEvent.RecordedAt)
	disruptedAt := time.Now().UTC()
	pitrCommand(t, "pg_ctl", "-D", primary.data, "-m", "immediate", "-w", "stop")
	assertCloudPrimaryStopped(t, primary)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	_, staleWrite := staleConnection.ExecContext(ctx, "UPDATE cmp_cloud_accounts SET mode='read_only' WHERE account_id=$1", target.provider)
	cancel()
	if staleWrite == nil {
		t.Fatal("connection to the stopped primary still accepted writes")
	}
	fencedAt := time.Now().UTC()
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
	pitrWait(t, "promoted primary accepts read-write sessions", func(ctx context.Context) (bool, error) {
		var writable bool
		err := writer.QueryRowContext(ctx, `SELECT NOT pg_is_in_recovery() AND current_setting('transaction_read_only')='off'`).Scan(&writable)
		return writable, err
	})
	writableAt := capacityDatabaseTime(t, writer).UTC()
	api.waitProbe(t, "/readyz", http.StatusServiceUnavailable)
	assertMixedReplayWithoutStandby(t, api, target)
	replacement := pitrCluster{data: primary.data + "-replacement", socket: primary.socket}
	startCloudFailoverStandby(t, standby, replacement, replica)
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
	if fault != nil {
		admissions.reconciliation = fault.reconcile(t, binary, revision, admissions, critical)
	}
	thaw := reviewMixedFailoverThaw(t, binary, dsn, receiver, admissions, fence, confirmed.ID, critical.ID)
	thaw.assertBlocked(t, critical.ID)
	stopObserver := workers(binary, "observe-only", "cmp-mixed-failover-observer")
	load.wait(t, failoverRecovered)
	reads := load.report(t)
	if config.capacity {
		assertFailoverAssetCapacitySize(t, writer)
	}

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
	observation := readWorkerLossEvents(t, api, revision, critical.ID, "observing", "succeeded")
	if evidence := observation["observing"].PowerEvidence; evidence == nil || evidence.ExpiredDispatchLeaseUntil == nil ||
		!evidence.ExpiredDispatchLeaseUntil.Equal(leaseUntil) {
		t.Fatalf("新主库上的只读观察未保留原租约到期时间: %+v", evidence)
	}
	watchedEvents := watch.assertCompleted(t, api, critical.ID)
	stopObserver(false)
	if gate.primary.writes.Load() != 1 || gate.other.writes.Load() != 1 {
		t.Fatal("observation before resuming dispatch repeated or lost an effect")
	}

	assertPITRProjection(t, writer, gate.primary, "running")
	assertPITRProjection(t, writer, gate.other, "running")
	peer := api
	peer.credential = signedOverlapPeerToken
	for _, id := range []string{confirmed.ID, critical.ID} {
		status, _, err := peer.request(t.Context(), http.MethodGet, rolloutOperations+"/"+id, "", nil)
		if err != nil || (status != http.StatusForbidden && status != http.StatusNotFound) {
			t.Fatalf("切换后其他租户的操作读取应被拒绝: HTTP %d %v", status, err)
		}
	}
	material := captureMixedFailoverRelease(t, api, writer, receiver, admissions, archived, confirmed.ID, critical.ID)
	if config.capacity {
		material.loadProfile = archiveFailoverReadProfile(t, revision, profile, reads)
	}
	setRolloutAccount(t, admin, http.MethodPut, policy, `"2"`, allowed)
	retried := decodeRollout[operations.Operation](t, api, http.MethodPost, rolloutOperations, "failover-retry-0", payload, http.StatusAccepted)
	if retried.ID == "" || retried.ID == confirmed.ID || retried.ID == critical.ID || !retried.CreatedAt.After(*fence.CutoffAt) {
		t.Fatal("retry during recovery did not create a distinct post-cutoff operation")
	}
	const resumedName = "cmp-mixed-failover-resumed"
	resumed := workers(binary, "dispatch", resumedName)
	assertMixedFailoverFrozenTask(t, writer, resumedName, retried.ID)
	if gate.primary.writes.Load() != 1 || gate.other.writes.Load() != 1 {
		t.Fatal("normal Worker executed a queued task while recovery was frozen")
	}
	thawedAt := thaw.commit(t, api)
	material.thaw = thaw.proof
	checkMixedFailoverRelease(t, binary, revision, releaseAPI, target, material, mixedFailoverTimeline{
		frozen: frozenAt, point: recoveryPoint, disrupted: disruptedAt, fenced: fencedAt,
		writable: writableAt, ready: readyAt, settled: settledAt, thawed: thawedAt,
		confirmed: workerLossAnchor(confirmedEvent), dispatch: workerLossAnchor(dispatchEvent), terminal: workerLossAnchor(observation["succeeded"]),
	})
	replayed := submitWorkerLossPower(t, api, target, target.parked, mixedFailoverConfirmedKey)
	if replayed.ID != confirmed.ID || replayed.Status != "succeeded" {
		t.Fatal("confirmed receipt could not be replayed after failover")
	}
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
