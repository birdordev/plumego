package cloudtest

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/birdordev/plumego/x/messaging/mq"
	mqstore "github.com/birdordev/plumego/x/messaging/mq/store"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/delivery"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

const pitrServiceToken = "fixture-pitr-service-operator-token-value"
const pitrParkedInstance = "ins-parked"

func TestOperationWorkerRejectsUnknownMode(t *testing.T) {
	t.Setenv("CLOUD_MANAGER_DATABASE_URL", "postgresql://postgres@127.0.0.1/postgres")
	t.Setenv("CLOUD_MANAGER_WORKER_MODE", "observer")
	t.Setenv("CLOUD_MANAGER_WORKER_TENANT", "")
	t.Setenv("CLOUD_MANAGER_WORKER_POOL", "")
	t.Setenv("CLOUD_MANAGER_DB_MAX_OPEN_CONNS", "")
	if err := cloudmanager.Run(t.Context(), []string{"worker"}); err == nil ||
		err.Error() != "CLOUD_MANAGER_WORKER_MODE must be dispatch or observe-only" {
		t.Fatalf("unexpected worker startup result: %v", err)
	}
}

func TestOperationWorkerRejectsInvalidTenant(t *testing.T) {
	t.Setenv("CLOUD_MANAGER_DATABASE_URL", "postgresql://postgres@127.0.0.1/postgres")
	t.Setenv("CLOUD_MANAGER_WORKER_MODE", "observe-only")
	t.Setenv("CLOUD_MANAGER_WORKER_TENANT", "tenant/project")
	t.Setenv("CLOUD_MANAGER_DB_MAX_OPEN_CONNS", "")
	if err := cloudmanager.Run(t.Context(), []string{"worker"}); err == nil || err.Error() != "CLOUD_MANAGER_WORKER_TENANT must be a tenant ID" {
		t.Fatalf("unexpected dedicated worker startup result: %v", err)
	}
}

func TestOperationWorkerRejectsInvalidPool(t *testing.T) {
	t.Setenv("CLOUD_MANAGER_DATABASE_URL", "postgresql://postgres@127.0.0.1/postgres")
	t.Setenv("CLOUD_MANAGER_WORKER_MODE", "dispatch")
	t.Setenv("CLOUD_MANAGER_WORKER_TENANT", "")
	t.Setenv("CLOUD_MANAGER_WORKER_POOL", "short,long")
	t.Setenv("CLOUD_MANAGER_DB_MAX_OPEN_CONNS", "")
	if err := cloudmanager.Run(t.Context(), []string{"worker"}); err == nil || err.Error() != "CLOUD_MANAGER_WORKER_POOL must be all, short or long" {
		t.Fatalf("unexpected worker pool startup result: %v", err)
	}
}

func TestAcceptanceCloudManagerPointInTimeRecovery(t *testing.T) {
	if os.Getenv("CLOUD_MANAGER_TEST_PITR") != "1" {
		t.Skip("set CLOUD_MANAGER_TEST_PITR=1 to run the physical PostgreSQL recovery drill")
	}
	for _, target := range priorityRolloutTargets() {
		t.Run(target.provider, func(t *testing.T) {
			t.Parallel()
			exercisePointInTimeRecovery(t, target)
		})
	}
}

func exercisePointInTimeRecovery(t *testing.T, target rolloutPowerTarget) {
	t.Helper()
	primary, backup, archive := newPITRClusters(t)
	source := primary.start(t)
	if err := cloudmanager.MigrateCloudManager(t.Context(), source); err != nil {
		t.Fatal(err)
	}
	fixture := target.fixture()
	seedPowerDrillData(t, source, fixture, target.parked)
	receiver := startPITREventReceiver(t, filepath.Dir(primary.data), target)
	if err := delivery.NewStore(source).Register(t.Context(), receiver.destination); err != nil {
		t.Fatal(err)
	}
	sourceAPI := pitrAPI(t, source)
	pitrCommand(t, "pg_basebackup", "--dbname", primary.dsn(), "--pgdata", backup.data, "--wal-method=stream", "--checkpoint=fast", "--no-password")

	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fixture.serve(t, w, r)
	}))
	t.Cleanup(server.Close)
	endpoint, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	cloud := cloudFixtureTransport{endpoint, server.Client().Transport}
	applied, acknowledge := make(chan struct{}), make(chan struct{})
	signalApplied := sync.OnceFunc(func() { close(applied) })
	sourceTransport := pitrPowerTransport(func(req *http.Request) (*http.Response, error) {
		writes := fixture.writes.Load()
		response, err := cloud.RoundTrip(req)
		if writes == 1 && fixture.writes.Load() == 2 {
			signalApplied()
			select {
			case <-acknowledge:
			case <-req.Context().Done():
			}
		}
		return response, err
	})
	path := pitrWorkerProfile(t, fixture)
	sourceWorker := startPITRWorker(t, source, path, "dispatch", sourceTransport)

	var evidenceFrom time.Time
	if err := source.QueryRowContext(t.Context(), "SELECT clock_timestamp()").Scan(&evidenceFrom); err != nil {
		t.Fatal(err)
	}
	prior := submitPITRPower(t, sourceAPI, fixture, "start", "before-point")
	waitPITRDone(t, source, prior.ID)
	priorDelivery := assertPITREvidence(t, source, prior.ID, "succeeded", "done", true)
	priorEvent := readRecoveryTerminalEvent(t, sourceAPI, prior.ID)
	if fixture.writes.Load() != 1 || !fixture.running.Load() {
		t.Fatal("pre-target startup was not confirmed by the provider fixture")
	}
	pending := submitPITRPower(t, sourceAPI, fixture, "stop", "in-flight")
	waitLossStage(t, applied, "in-flight provider stop before the recovery point", 8*time.Second)
	assertPITREvidence(t, source, pending.ID, "applying", "leased", false)
	oldOwner, oldLeaseUntil := readWorkerLossLease(t, source, pending.ID)
	parked := submitFixturePower(t, sourceAPI, fixture.provider, fixture.region, target.parked,
		pitrServiceToken, "start", "parked-before-point", http.StatusAccepted)
	pitrExec(t, source, "UPDATE cmp_operation_tasks SET available_at=clock_timestamp()+interval '1 hour' WHERE id=$1", parked.ID)
	var markerFile string
	var restorePointAt time.Time
	if err := source.QueryRowContext(t.Context(), "SELECT pg_walfile_name(pg_create_restore_point($1)),clock_timestamp()", pitrRestorePoint).
		Scan(&markerFile, &restorePointAt); err != nil {
		t.Fatal(err)
	}
	close(acknowledge)
	waitPITRDone(t, source, pending.ID)
	sourceWorker()
	pendingDelivery := assertPITREvidence(t, source, pending.ID, "succeeded", "done", true)
	discardedEvent := readRecoveryTerminalEvent(t, sourceAPI, pending.ID)
	requireRecoveryEventAnchor(t, sourceAPI, pending.ID, discardedEvent)
	sentAt := time.Now()
	later := submitPITRPower(t, sourceAPI, fixture, "start", "after-point")
	clientReceivedAt := time.Now()
	clientEvidence := pitrClientAdmissionEvidence(t, sentAt, clientReceivedAt, later)
	assertPITREvidence(t, source, later.ID, "queued", "queued", false)
	receiver.assertAdmissionArchiveGap(t, clientEvidence, clientReceivedAt, later.ID, "archive_missing")
	receiver.publish(t, source)
	receiver.assertAdmissionArchiveGap(t, clientEvidence, clientReceivedAt, later.ID, "archived_after_cutoff")
	receiver.assertEffects(t, prior.ID, pending.ID, 1)
	dispositions := map[string]string{prior.ID: "succeeded", pending.ID: "succeeded", parked.ID: "failed", later.ID: "failed"}
	receipts := receiver.receiptManifest(t)
	var evidenceUntil time.Time
	if err := source.QueryRowContext(t.Context(), "SELECT clock_timestamp()").Scan(&evidenceUntil); err != nil {
		t.Fatal(err)
	}
	receipts.Coverage = &delivery.ReceiptCoverage{From: evidenceFrom, Until: evidenceUntil}
	receipts.ExpectedEffects = []delivery.ExpectedTerminalEffect{
		{OperationID: prior.ID, Status: "succeeded"},
		{OperationID: pending.ID, Status: "succeeded"},
	}
	archivePITRTail(t, source, markerFile, archive)
	staleConnection, err := source.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := staleConnection.Close(); err != nil && !errors.Is(err, sql.ErrConnDone) {
			t.Error(err)
		}
	}()
	disruptedAt := time.Now().UTC()
	pitrCommand(t, "pg_ctl", "-D", primary.data, "-m", "fast", "-w", "stop")
	assertCloudPrimaryStopped(t, primary)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	_, staleWrite := staleConnection.ExecContext(ctx, `UPDATE cmp_cloud_accounts SET mode='read_only' WHERE account_id=$1`, target.provider)
	cancel()
	if staleWrite == nil {
		t.Fatal("stopped PITR source still accepted writes")
	}
	fencedAt := time.Now().UTC()

	restored := backup.startRestore(t, archive)
	restoredAPI := pitrAPI(t, restored)
	readyAt := time.Now().UTC()
	recoveryStore := operations.NewStore(restored)
	const freezeRef = "fixture/pitr/restored-database"
	fence, err := recoveryStore.FreezeRecoveryDispatch(t.Context(), freezeRef)
	if err != nil || !fence.Frozen || fence.CutoffAt == nil || fence.Undispatched != 1 || fence.PendingReadback != 1 {
		t.Fatalf("restored queue was not fenced: %+v, error %v", fence, err)
	}
	var frozenAt time.Time
	if err := restored.QueryRowContext(t.Context(), `SELECT recorded_at FROM cmp_operation_recovery_fence_events
		WHERE generation=$1 AND action='freeze'`, fence.Generation).Scan(&frozenAt); err != nil {
		t.Fatal(err)
	}
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	snapshot, err := recoveryStore.ProjectRollout(t.Context(), pitrServiceToken, scope)
	if err != nil || !snapshot.Recovery.Frozen || snapshot.Recovery.Generation != fence.Generation ||
		!snapshot.RecoveryFrozenAt.Equal(frozenAt) || !snapshot.RecoveryCutoffAt.Equal(*fence.CutoffAt) {
		t.Fatalf("恢复主库的放量快照未返回当前冻结代次: %+v, %v", snapshot, err)
	}
	if got := assertPITREvidence(t, restored, prior.ID, "succeeded", "done", true); got != priorDelivery {
		t.Fatal("pre-target delivery identity changed after recovery")
	}
	requireRecoveryEventAnchor(t, restoredAPI, prior.ID, priorEvent)
	rewoundSequence := requirePITREwoundEventAnchor(t, restoredAPI, pending.ID, discardedEvent)
	assertPITREvidence(t, restored, pending.ID, "applying", "leased", false)
	if owner, leaseUntil := readWorkerLossLease(t, restored, pending.ID); owner != oldOwner || !leaseUntil.Equal(oldLeaseUntil) {
		t.Fatal("the physical restore changed the in-flight lease")
	}
	assertPITREvidence(t, restored, parked.ID, "queued", "queued", false)
	assertPITRProjection(t, restored, fixture, "running")
	var missing bool
	if err := restored.QueryRowContext(t.Context(), `SELECT NOT EXISTS (SELECT 1 FROM cmp_instance_operations WHERE operation_id=$1)
		AND NOT EXISTS (SELECT 1 FROM cmp_operation_tasks WHERE id=$1)
		AND NOT EXISTS (SELECT 1 FROM cmp_project_audit WHERE subject_id=$1)`, later.ID).Scan(&missing); err != nil || !missing {
		t.Fatalf("restore included a post-target request: %v", err)
	}
	if got := submitPITRPower(t, restoredAPI, fixture, "start", "before-point"); got.ID != prior.ID || got.Status != "succeeded" {
		t.Fatalf("pre-target key changed after recovery: %+v", got)
	}
	if got := submitPITRPower(t, restoredAPI, fixture, "stop", "in-flight"); got.ID != pending.ID || got.Status != "applying" {
		t.Fatalf("in-flight key changed after recovery: %+v", got)
	}
	coverageFrom := prior.CreatedAt.Add(time.Microsecond)
	proof, proofRaw := receiver.archiveProof(t, coverageFrom, fence, dispositions)
	proofDigest := sha256.Sum256(proofRaw)
	if preview := previewSignedArchiveProof(t, recoveryStore, proofRaw); preview.ReadyToThaw ||
		preview.Counts["pending_readback"] != 1 || preview.Counts["undispatched"] != 1 || preview.Counts["missing"] != 1 {
		t.Fatalf("preview conflated the lost admission and the in-flight provider effect: %+v", preview)
	}
	reconcile := func(manifest delivery.ReceiptManifest) delivery.Reconciliation {
		t.Helper()
		report, err := delivery.NewStore(restored).ReconcileTerminalReceipts(t.Context(), receiver.destination, manifest)
		if err != nil {
			t.Fatal(err)
		}
		return report
	}
	if report := reconcile(receipts); report.Clean || report.Counts["matched"] != 1 || report.Counts["source_unsettled"] != 1 ||
		len(report.ExpectedEffects) != 2 || report.ExpectedEffects[0].State != "verified" || report.ExpectedEffects[1].State != "receipt_unverified" {
		t.Fatalf("unexpected reconciliation before cloud readback: %+v", report)
	}

	// Shorten the drill: verify the original lease exists, then let it expire through the
	// normal reservation path.
	pitrExec(t, restored, "UPDATE cmp_operation_tasks SET lease_until=clock_timestamp()-interval '1 second' WHERE id=$1 AND status='leased'", pending.ID)
	pitrExec(t, restored, "UPDATE cmp_operation_tasks SET available_at=clock_timestamp()-interval '1 hour' WHERE id=$1", parked.ID)
	readsBefore := fixture.reads.Load()
	observed, releaseObservation := make(chan struct{}), make(chan struct{})
	signalObservation := sync.OnceFunc(func() { close(observed) })
	observationTransport := pitrPowerTransport(func(req *http.Request) (*http.Response, error) {
		response, err := cloud.RoundTrip(req)
		if fixture.reads.Load() > readsBefore {
			signalObservation()
			select {
			case <-releaseObservation:
			case <-req.Context().Done():
			}
		}
		return response, err
	})
	restoreWorker := startPITRWorker(t, restored, path, "dispatch", observationTransport)
	waitLossStage(t, observed, "read-only observation after PITR", 8*time.Second)
	takeoverAt := time.Now().UTC()
	if owner := failoverLeaseOwner(t, restored, pending.ID); owner == oldOwner {
		t.Fatal("PITR worker reused the source lease")
	}
	cfg := mqstore.DefaultSQLConfig()
	cfg.Table = "cmp_operation_tasks"
	if err := mqstore.NewSQL(restored, cfg).Ack(t.Context(), pending.ID, oldOwner, takeoverAt); !errors.Is(err, mq.ErrLeaseLost) {
		t.Fatalf("the old lease could acknowledge the recovered operation: %v", err)
	}
	close(releaseObservation)
	waitPITRDone(t, restored, pending.ID)
	settledAt := time.Now().UTC()
	restoreWorker()
	if got := assertPITREvidence(t, restored, pending.ID, "succeeded", "done", true); got == pendingDelivery {
		t.Fatal("recovery fixture did not regenerate the terminal delivery")
	}
	recoveredEvent := readRecoveryTerminalEvent(t, restoredAPI, pending.ID)
	if recoveredEvent.Sequence < discardedEvent.Sequence || recoveredEvent.CursorFingerprint == discardedEvent.CursorFingerprint {
		t.Fatal("recovered terminal event did not exercise history diverging at or beyond the discarded cursor")
	}
	requirePITRDivergedEventAnchor(t, restoredAPI, pending.ID, discardedEvent, recoveredEvent)
	requireRecoveryEventAnchor(t, restoredAPI, pending.ID, recoveredEvent)
	requirePITRWatchCursors(t, restoredAPI, pending.ID, discardedEvent, recoveredEvent)
	assertPITREvidence(t, restored, parked.ID, "queued", "queued", false)
	var attempts int
	if err := restored.QueryRowContext(t.Context(), "SELECT attempts FROM cmp_operation_tasks WHERE id=$1", parked.ID).
		Scan(&attempts); err != nil || attempts != 0 {
		t.Fatalf("undispatched task consumed attempts: %d, %v", attempts, err)
	}
	assertPITRProjection(t, restored, fixture, "stopped")
	if fixture.writes.Load() != 2 || fixture.reads.Load() <= readsBefore || fixture.running.Load() {
		t.Fatal("restored operation failed to observe the original effect without resending")
	}
	if state, err := recoveryStore.RecoveryFenceStatus(t.Context()); err != nil || !state.Frozen || state.Undispatched != 1 || state.PendingReadback != 0 {
		t.Fatalf("read-only recovery did not preserve the undispatched hold: %+v, %v", state, err)
	}
	if _, err := recoveryStore.ThawRecoveryDispatch(t.Context(), proof, proofDigest); !errors.Is(err, operations.ErrRecoveryUnresolved) {
		t.Fatalf("thaw accepted an ambiguous restored admission: %v", err)
	}
	if report := reconcile(receipts); !report.Clean || report.Counts["matched"] != 1 || report.Counts["regenerated"] != 1 ||
		len(report.ExpectedEffects) != 2 || report.ExpectedEffects[0].State != "verified" || report.ExpectedEffects[1].State != "verified" {
		t.Fatalf("unexpected reconciliation before resuming delivery: %+v", report)
	}
	withLaterAdmission := receipts
	withLaterAdmission.ExpectedEffects = append(append([]delivery.ExpectedTerminalEffect(nil), receipts.ExpectedEffects...),
		delivery.ExpectedTerminalEffect{OperationID: later.ID, Status: "succeeded"})
	if report := reconcile(withLaterAdmission); report.Clean || len(report.ExpectedEffects) != 3 ||
		report.ExpectedEffects[2].OperationID != later.ID || report.ExpectedEffects[2].State != "receipt_missing" {
		t.Fatalf("reconciliation accepted the missing post-point admission: %+v", report)
	}
	receiver.publish(t, restored)
	receiver.assertEffects(t, prior.ID, pending.ID, 2)
	if _, replay := receiver.archiveProof(t, coverageFrom, fence, dispositions); sha256.Sum256(replay) != proofDigest {
		t.Fatal("replayed deliveries changed the recovery draft")
	}
	reconciledAt := time.Now().UTC()
	if canceled, err := recoveryStore.CancelBeforeDispatch(t.Context(), pitrServiceToken, scope, parked.ID); err != nil || canceled.Status != "failed" {
		t.Fatalf("could not dispose of the unchanged restored operation: %+v, %v", canceled, err)
	}
	if state, err := recoveryStore.RecoveryFenceStatus(t.Context()); err != nil || !state.Frozen || state.Undispatched != 0 || state.PendingReadback != 0 {
		t.Fatalf("test requires an empty restored operational backlog: %+v, %v", state, err)
	}
	if preview, err := recoveryStore.PreviewRecoveryDispatch(t.Context(), proof, proofDigest, "", 10); err != nil ||
		preview.ReadyToThaw || preview.Counts["matched"] != 3 || len(preview.Findings) != 1 || preview.Findings[0].ID != later.ID || preview.Findings[0].State != "missing" {
		t.Fatalf("preview did not retain the exact missing admission after readback: %+v, error %v", preview, err)
	}
	if _, err := recoveryStore.ThawRecoveryDispatch(t.Context(), proof, proofDigest); !errors.Is(err, operations.ErrRecoveryAdmissionMissing) {
		t.Fatalf("empty backlog concealed the lost post-point admission: %v", err)
	}
	logPITRRecovery(t, pitrRecoveryEvidence{
		Provider: target.provider, Region: target.region, RestorePointAt: restorePointAt.UTC(),
		DisruptedAt: disruptedAt, FencedAt: fencedAt, ReadyAt: readyAt, TakeoverAt: takeoverAt, SettledAt: settledAt,
		ReconciledAt: reconciledAt, ConfirmedOperation: prior.ID, RecoveredOperation: pending.ID,
		MissingPostPointAdmission: later.ID, OriginalLeaseUntil: oldLeaseUntil.UTC(), ProviderWrites: fixture.writes.Load(),
		EventContinuity: pitrEventContinuity{
			RetainedSequence: priorEvent.Sequence, DiscardedSequence: discardedEvent.Sequence,
			RewoundSequence: rewoundSequence, RecoveredSequence: recoveredEvent.Sequence,
		},
	})
}

type pitrPowerTransport func(*http.Request) (*http.Response, error)

func (f pitrPowerTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func seedPITRPower(t *testing.T, db *sql.DB) *powerFixture {
	t.Helper()
	if err := cloudmanager.MigrateCloudManager(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	fixture := &powerFixture{publicCloudResourceFixture: publicCloudResourceFixture{
		provider: provider.TencentCVM, account: "100000000001", region: "ap-guangzhou",
		key: "fixture-key", secret: "fixture-secret", session: "fixture-session",
	}, instance: "ins-pitr"}
	seedPowerDrillData(t, db, fixture, pitrParkedInstance)
	return fixture
}

func seedPowerDrillData(t *testing.T, db *sql.DB, fixture *powerFixture, parkedInstance string) {
	t.Helper()
	pitrExec(t, db, `INSERT INTO cmp_tenants VALUES ('tenant');
		INSERT INTO cmp_projects VALUES ('tenant','project');
		INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject) VALUES ('tenant','operator','service','fixture','operator');
		INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role) VALUES ('tenant','project','operator','operator');`)
	hash := sha256.Sum256([]byte(pitrServiceToken))
	pitrExec(t, db, `INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,'tenant','operator',now()+interval '1 hour')`, hash[:])
	identity := fixture.account
	if fixture.provider == provider.HuaweiECS {
		identity += ":" + fixture.project
	}
	pitrExec(t, db, `INSERT INTO cmp_cloud_accounts(tenant_id,account_id,project_id,provider,credential_ref,remote_identity,mode)
		VALUES ('tenant',$1,'project',$1,'fixture/pitr',$2,'write_enabled')`, fixture.provider, identity)
	pitrExec(t, db, `INSERT INTO cmp_inventory_scopes(tenant_id,account_id,region,kind,credential_revision,lease_until)
		VALUES ('tenant',$1,$2,'instance',1,now())`, fixture.provider, fixture.region)
	pitrExec(t, db, `INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation)
		SELECT scope_id,asset,'fixture-instance','stopped',1 FROM cmp_inventory_scopes
		CROSS JOIN unnest(ARRAY[$1,$2]::text[]) AS asset`, fixture.instance, parkedInstance)
}

func pitrAPI(t *testing.T, db *sql.DB) http.Handler {
	t.Helper()
	app, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/readyz", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("cloud manager not ready: %d: %s", w.Code, w.Body)
	}
	return app
}

func submitPITRPower(t *testing.T, app http.Handler, f *powerFixture, action, key string) operations.Operation {
	t.Helper()
	return submitFixturePower(t, app, f.provider, f.region, f.instance, pitrServiceToken, action, key, http.StatusAccepted)
}

func pitrWorkerProfile(t *testing.T, f *powerFixture) string {
	t.Helper()
	profile := cloud.PublicCloudProfile{Ref: "fixture/pitr", Config: publiccloud.Config{
		Regions: []string{f.region}, AccountID: f.account, AllowInstancePower: true,
	}}
	if f.provider == provider.HuaweiECS {
		profile.ProjectID, profile.IAMToken = f.project, f.token
	} else {
		profile.AccessKeyID, profile.AccessKeySecret, profile.SecurityToken = f.key, f.secret, f.session
	}
	data, err := json.Marshal(profile)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "profile.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func startPITRWorker(t *testing.T, db *sql.DB, profile, mode string, transport http.RoundTripper) func() {
	t.Helper()
	store, err := cloud.ConfiguredOperationWorkerStore(db, cloud.WorkerConfig{Mode: mode})
	if err != nil {
		t.Fatal(err)
	}
	return runPITRWorkerStore(t, store, profile, transport)
}

func runPITRWorkerStore(t *testing.T, store operations.Store, profile string, transport http.RoundTripper) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- store.RunWorker(ctx, func(ctx context.Context, binding identity.CloudAccountBinding) (provider.InstanceOperator, error) {
			return cloud.ConnectPublicCloudOperator(ctx, binding, profile, transport)
		})
	}()
	stop := sync.OnceFunc(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("PITR worker stopped with error: %v", err)
			}
		case <-time.After(8 * time.Second):
			t.Error("PITR worker did not stop")
		}
	})
	t.Cleanup(stop)
	return stop
}

func waitPITRDone(t *testing.T, db *sql.DB, id string) {
	t.Helper()
	pitrWait(t, "operation completion", func(ctx context.Context) (bool, error) {
		var state string
		if err := db.QueryRowContext(ctx, "SELECT status FROM cmp_operation_tasks WHERE id=$1", id).Scan(&state); err != nil {
			return false, err
		}
		if state == "queued" {
			_, err := db.ExecContext(ctx, `UPDATE cmp_operation_tasks SET available_at=clock_timestamp()
				WHERE id=$1 AND status='queued' AND available_at>clock_timestamp()`, id)
			return false, err
		}
		return state == "done", nil
	})
}

func assertPITREvidence(t *testing.T, db *sql.DB, id, operationState, taskState string, terminal bool) string {
	t.Helper()
	var op, task string
	var audited, validLease bool
	var delivery sql.NullString
	err := db.QueryRowContext(t.Context(), `SELECT o.status,t.status,
		CASE WHEN t.status='leased' THEN t.lease_until>clock_timestamp() ELSE true END,
		EXISTS (SELECT 1 FROM cmp_project_audit WHERE subject_id=o.operation_id AND category='operation' AND outcome=o.status),
		(SELECT x.public_id::text FROM cmp_instance_operation_events e JOIN cmp_operation_event_outbox x ON x.sequence=e.event_id
		  WHERE e.operation_id=o.operation_id AND e.status='succeeded')
		FROM cmp_instance_operations o JOIN cmp_operation_tasks t ON t.id=o.operation_id WHERE o.operation_id=$1`, id).
		Scan(&op, &task, &validLease, &audited, &delivery)
	if err != nil || op != operationState || task != taskState || !validLease || !audited || delivery.Valid != terminal {
		t.Fatalf("operation evidence: op=%s task=%s lease=%t audit=%t delivery=%t error=%v", op, task, validLease, audited, delivery.Valid, err)
	}
	return delivery.String
}

func assertPITRProjection(t *testing.T, db *sql.DB, fixture *powerFixture, status string) {
	t.Helper()
	var projected string
	err := db.QueryRowContext(t.Context(), "SELECT status FROM cmp_inventory_objects WHERE external_id=$1", fixture.instance).Scan(&projected)
	if err != nil || inventory.InstancePowerState(fixture.provider, projected) != status {
		t.Fatalf("inventory status %q, want %q: %v", projected, status, err)
	}
}

func pitrExec(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
}
