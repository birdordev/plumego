package cloudtest

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

func TestAcceptanceAlibabaDatabaseRecovery(t *testing.T) {
	runAlibabaDatabaseRecoveryCases(t, recoveryNoGuard)
}

func runAlibabaDatabaseRecoveryCases(t *testing.T, guard databaseRecoveryGuard) {
	t.Helper()
	t.Run("mysql/point-in-time", func(t *testing.T) { checkAlibabaDatabaseRecovery(t, "MySQL", "Basic", false, guard) })
	t.Run("mysql/backup", func(t *testing.T) { checkAlibabaDatabaseRecovery(t, "MySQL", "Basic", true, guard) })
	t.Run("postgresql/basic-backup", func(t *testing.T) { checkAlibabaDatabaseRecovery(t, "PostgreSQL", "Basic", true, guard) })
	t.Run("postgresql/ha-backup", func(t *testing.T) {
		checkAlibabaDatabaseRecovery(t, "PostgreSQL", "HighAvailability", true, guard)
	})
	t.Run("postgresql/ha-point-in-time", func(t *testing.T) {
		checkAlibabaDatabaseRecovery(t, "PostgreSQL", "HighAvailability", false, guard)
	})
	t.Run("sqlserver/basic-snapshot", func(t *testing.T) { checkAlibabaDatabaseRecovery(t, "SQLServer", "Basic", true, guard) })
	t.Run("sqlserver/ha-physical", func(t *testing.T) {
		checkAlibabaDatabaseRecovery(t, "SQLServer", "HighAvailability", true, guard)
	})
}

func checkAlibabaDatabaseRecovery(t *testing.T, engine, category string, fromBackup bool, guard databaseRecoveryGuard) {
	t.Helper()
	if guard != recoveryNoGuard {
		t.Parallel()
	}
	ctx, db := t.Context(), dbtest.Open(t)
	f := &alibabaDatabaseRecoveryFixture{
		databaseFixture: databaseFixture{
			vpcCreationFixture: vpcCreationFixture{vendor: provider.AlibabaECS, account: "1000000000000002", region: "cn-hangzhou"},
			id:                 alibabaRecoverySource, product: provider.AlibabaRDS,
		},
		engine: engine, version: "8.0", category: category, target: alibabaRecoveryTarget, backupMethod: "Snapshot",
		point: time.Now().UTC().Add(-time.Hour).Truncate(time.Second),
		placement: provider.DatabaseRecoveryPlacement{VPC: alibabaRecoveryVPC, Subnet: alibabaRecoverySubnet,
			Zone: "cn-hangzhou-b", Flavor: "mysql.n2.medium.1", StorageType: "cloud_essd", StorageGiB: 40},
	}
	if engine == "PostgreSQL" {
		f.id, f.target, f.version = "pgm-recoverysource", "pgm-recoverytarget", "16.0"
		f.placement.Flavor, f.placement.StorageType = "pg.n2.2c.4m", "general_essd"
	}
	if engine == "SQLServer" {
		f.id, f.target, f.version = "rm-sqlrecoverysource", "rm-sqlrecoverytarget", "2019_std_ha"
		f.placement.Flavor = "mssql.x2.medium.s2"
		if category == "HighAvailability" {
			f.backupMethod = "Physical"
		}
	}
	if fromBackup {
		f.backupID = "9007199254740993"
	}
	f.pointRow = func(family string) map[string]any {
		row := f.databaseRow(family, f.id, "source-db", f.version, f.region)
		row["Engine"] = f.engine
		return row
	}
	seedAlibabaDatabaseRecovery(t, db, f)
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { f.serve(t, w, r) }))
	t.Cleanup(remote.Close)
	endpoint, err := url.Parse(remote.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := cloudFixtureTransport{endpoint, remote.Client().Transport}
	cfg := publiccloud.Config{Regions: []string{f.region}, AccountID: f.account, AccessKeyID: fixtureLaunchKey, AccessKeySecret: fixtureLaunchSecret,
		SecurityToken: fixtureLaunchSession}
	placements := map[string]provider.DatabaseRecoveryPlacement{f.region: f.placement}
	switch engine {
	case "PostgreSQL":
		cfg.AlibabaPostgresRecoveryPlacements = placements
	case "SQLServer":
		cfg.AlibabaSQLServerRecoveryPlacements = placements
	default:
		cfg.AlibabaDatabaseRecoveryPlacements = placements
	}
	connect := func(ctx context.Context) (*publiccloud.Client, error) {
		return publiccloud.Connect(ctx, f.vendor, cfg, transport)
	}
	client, err := connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	assets := inventory.NewStore(db)
	assetKey := inventory.Key{Tenant: "tenant", Account: f.vendor, Region: f.region, Kind: provider.DatabaseInstance}
	query := inventory.DatabaseAssetQuery{Tenant: "tenant", Project: "project", Account: f.vendor, Region: f.region, ID: f.id}
	var observedAt time.Time
	if engine != "SQLServer" {
		if err := assets.RefreshDatabaseRestoreWindows(ctx, assetKey, f.id, 1, client); err != nil {
			t.Fatal(err)
		}
		observed, err := assets.ReadDatabaseRestoreWindows(ctx, recoveryActor, query)
		if err != nil {
			t.Fatal(err)
		}
		observedAt = observed.ObservedAt
	}
	input := operations.DatabaseRecoveryInput{Account: f.vendor, Region: f.region, ObservedAt: observedAt,
		DatabaseRecovery: provider.DatabaseRecovery{SourceID: f.id, Name: recoveryName, RestoreTime: f.point, DatabaseRecoveryPlacement: f.placement}}
	if engine != "MySQL" {
		input.Engine = strings.ToLower(engine)
	}
	if fromBackup {
		selectDatabaseRecoveryBackup(t, assets, assetKey, client, &input, f.backupID)
	}
	if guard == recoverySettlementGuard {
		verifyDatabaseRecoverySettlementGuard(t, db, input, cfg, transport, f.writes.Load, func(id string) { f.token.Store(id) }, f.target)
		return
	}
	if guard == recoverySendGuard {
		verifyDatabaseRecoveryWriteBlocked(t, db, input, cloudDispatchFixtureConnector(cfg, transport), f.writes.Load,
			func(id string) { f.token.Store(id) }, false)
		return
	}
	app, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	local := httptest.NewTLSServer(app)
	t.Cleanup(local.Close)
	store := operations.NewStore(db)
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	loseConfirmationReply, assertRecovered := startDatabaseRecoveryWorker(t, db, func(ctx context.Context, binding identity.CloudAccountBinding) (provider.InstanceOperator, error) {
		client, err := connect(ctx)
		if err != nil {
			return nil, err
		}
		if binding.Provider != f.vendor || client.Identity() != binding.RemoteIdentity {
			return nil, identity.ErrForbidden
		}
		return client.InstanceOperator(), nil
	})
	wait := func(op operations.Operation, state string) operations.Operation {
		t.Helper()
		return waitFixturePower(t, db, store, scope, recoveryActor, op.ID, state, true)
	}
	submit := func(key string, input operations.DatabaseRecoveryInput) operations.Operation {
		t.Helper()
		var output bytes.Buffer
		err := commands.RunOperationsClient(ctx, []string{"recover-database-instance", "tenant", "project", "--idempotency-key", key, "--if-match", "1"},
			local.URL, recoveryActor, bytes.NewReader(recoveryTestJSON(t, input)), &output, local.Client().Transport)
		var op operations.Operation
		if err != nil || json.Unmarshal(output.Bytes(), &op) != nil || op.ID == "" || op.Status != "awaiting_approval" || op.AssetID != f.id {
			t.Fatalf("wrong clone CLI receipt: %v %s", err, &output)
		}
		return op
	}
	approve := func(op operations.Operation) {
		t.Helper()
		f.token.Store(op.ID)
		if _, err := store.Approve(ctx, recoveryReviewer, scope, op.ID, operations.Approval{Decision: "approve"}); err != nil {
			t.Fatal(err)
		}
	}
	subsecond := input
	subsecond.RestoreTime = subsecond.RestoreTime.Add(time.Millisecond)
	if _, err := store.SubmitDatabaseRecovery(ctx, recoveryActor, scope, "subsecond", 1, subsecond); !errors.Is(err, operations.ErrInvalid) {
		t.Fatalf("Alibaba accepted an ambiguous sub-second window: %v", err)
	}
	wrongZone := input
	wrongZone.Zone = "cn-hangzhou-f"
	if _, err := store.SubmitDatabaseRecovery(ctx, recoveryActor, scope, "wrong-subnet-zone", 1, wrongZone); !errors.Is(err, identity.ErrAccountStale) {
		t.Fatalf("Alibaba accepted a vSwitch outside the selected zone: %v", err)
	}
	type preflightFailure struct {
		mode int32
		key  string
	}
	policies := []preflightFailure{
		{alibabaRecoveryPublicSource, "public-source"}, {alibabaRecoveryOpenList, "unsafe-source-whitelist"},
		{alibabaRecoverySecurityLink, "associated-security-group"},
	}
	if engine != "MySQL" {
		policies = []preflightFailure{{alibabaRecoverySourceTDE, "encrypted-source"}, {alibabaRecoveryWrongSwitch, "wrong-switch"}}
		if fromBackup {
			policies = append(policies, preflightFailure{alibabaRecoveryUnavailableBackup, "backup-no-longer-available"})
		}
		if engine == "PostgreSQL" && category == "Basic" {
			timeInput := input
			timeInput.BackupID, timeInput.RestoreTime, timeInput.ObservedAt = "", f.point, observedAt
			op := submit("basic-pitr", timeInput)
			approve(op)
			wait(op, "failed")
		}
	}
	if engine == "SQLServer" {
		timeInput := input
		timeInput.BackupID, timeInput.RestoreTime = "", f.point
		if _, err := store.SubmitDatabaseRecovery(ctx, recoveryActor, scope, "sqlserver-pitr", 1, timeInput); !errors.Is(err, operations.ErrInvalid) {
			t.Fatalf("SQL Server accepted an unverified time point: %v", err)
		}
		policies = append(policies,
			preflightFailure{alibabaRecoveryColdDatabase, "cold-database-on-second-page"},
			preflightFailure{alibabaRecoveryInconsistentPages, "inconsistent-database-pages"},
		)
		if f.backupMethod == "Physical" {
			policies = append(policies, preflightFailure{alibabaRecoveryPartialPhysical, "partial-physical-backup"})
		}
	}
	for _, policy := range policies {
		f.mode.Store(policy.mode)
		op := submit(policy.key, input)
		approve(op)
		wait(op, "failed")
	}
	if f.writes.Load() != 0 {
		t.Fatal("unsafe source was cloned")
	}

	f.mode.Store(alibabaRecoveryPublicTarget)
	op := submit("clone", input)
	if replay := submit("clone", input); replay.ID != op.ID {
		t.Fatal("idempotent submission changed the operation ID")
	}
	if _, err := store.Approve(ctx, recoveryActor, scope, op.ID, operations.Approval{Decision: "approve"}); !errors.Is(err, identity.ErrForbidden) {
		t.Fatalf("clone author could approve their request: %v", err)
	}
	approve(op)
	if engine == "PostgreSQL" {
		assertRecoveryQueue(t, db, op.ID, "cmp.database-recovery.alibaba-postgresql.v1", 1921)
	} else if engine == "SQLServer" {
		assertRecoveryQueue(t, db, op.ID, "cmp.database-recovery.alibaba-sqlserver.v1", 1921)
	} else if fromBackup {
		assertBackupRecoveryQueue(t, db, op.ID)
	}
	op = wait(op, "needs_review")
	if op.ProviderRequestID != alibabaRecoveryJob || op.DatabaseRecoveryIntent == nil ||
		op.DatabaseRecoveryIntent.TargetID != f.target || f.writes.Load() != 1 {
		t.Fatalf("unexpected clone receipt or dispatch count: %+v", op)
	}
	if category == "HighAvailability" {
		f.mode.Store(alibabaRecoveryWrongStandby)
		retryFixtureObservation(t, store, scope, recoveryReviewer, op.ID, "evidence/standby-placement")
		wait(op, "needs_review")
	}
	f.mode.Store(alibabaRecoveryWrongKey)
	retryFixtureObservation(t, store, scope, recoveryReviewer, op.ID, "evidence/private-addresses")
	op = wait(op, "needs_review")
	if engine == "SQLServer" {
		f.mode.Store(alibabaRecoveryWrongTimeZone)
		retryFixtureObservation(t, store, scope, recoveryReviewer, op.ID, "evidence/time-zone")
		wait(op, "needs_review")
		f.mode.Store(alibabaRecoveryWrongCollation)
		retryFixtureObservation(t, store, scope, recoveryReviewer, op.ID, "evidence/collation")
		wait(op, "needs_review")
	}
	q := query
	q.ID = f.target
	if _, err := assets.ReadDatabaseRestoreWindows(ctx, recoveryActor, q); !errors.Is(err, inventory.ErrDatabaseRestoreWindowsNotFound) {
		t.Fatal("unexpected target restore snapshot")
	}
	assertAlibabaRecoveryInventory(t, db, op.ID, f, false)
	f.mode.Store(0)
	loseConfirmationReply()
	retryFixtureObservation(t, store, scope, recoveryReviewer, op.ID, "evidence/valid-protection")
	op = wait(op, "succeeded")
	assertRecovered(op)
	assertAlibabaRecoveryInventory(t, db, op.ID, f, true)
	detail := scheduleResponse(t, app, http.MethodGet, "/v1/tenants/tenant/projects/project/operations/"+op.ID, recoveryActor, "", "", http.StatusOK)
	if strings.Contains(detail.Body.String(), alibabaRecoveryKey) || strings.Contains(detail.Body.String(), fixtureDatabaseHost) ||
		strings.Contains(detail.Body.String(), "172.16.8.0") || f.writes.Load() != 1 {
		t.Fatal("native security evidence was disclosed or retry dispatched a second clone")
	}

	f.mode.Store(alibabaRecoveryLostReceipt)
	lost := submit("lost-clone-receipt", input)
	approve(lost)
	op = wait(lost, "needs_review")
	if op.OutcomeReason != "database_recovery_receipt_unavailable" || f.writes.Load() != 2 {
		t.Fatalf("accepted clone with lost receipt was resent or inferred: %+v", op)
	}
	if _, err := store.RetryCreationObservation(ctx, recoveryReviewer, scope, op.ID, operations.ObservationRetry{EvidenceRef: "evidence/no-receipt"}); !errors.Is(err, operations.ErrConflict) {
		t.Fatalf("clone without native receipt allowed read-only retry: %v", err)
	}
}

func seedAlibabaDatabaseRecovery(t *testing.T, db *sql.DB, f *alibabaDatabaseRecoveryFixture) {
	t.Helper()
	ctx := t.Context()
	if err := cloudmanager.MigrateCloudManager(ctx, db); err != nil {
		t.Fatal(err)
	}
	seedSnapshotDeletion(t, db, &snapshotDeletionFixture{vendor: f.vendor, region: f.region, volume: "fixture-volume",
		id: "fixture-snapshot", class: "standard"}, f.remoteIdentity(), recoveryActor, recoveryReviewer)
	if _, err := db.ExecContext(ctx, `INSERT INTO cmp_inventory_scopes
		(tenant_id,account_id,region,kind,credential_revision,lease_until)
		SELECT 'tenant',$1,$2,kind,1,now() FROM unnest(ARRAY['database-instance','network','subnet']) kind`, f.vendor, f.region); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation,links,database_instance)
		SELECT scope_id,source.id,source.name,'Running',1,source.links,source.db FROM cmp_inventory_scopes JOIN (VALUES
			('database-instance',$3::text,'source-db',jsonb_build_array(jsonb_build_object('kind','network','relation','in_network','id',$4::text)),
				jsonb_build_object('product','alibaba-rds','engine',$8::text,'version',$9::text)),
			('network',$5::text,'isolated-vpc','[]'::jsonb,NULL),
			('subnet',$6::text,'isolated-subnet',jsonb_build_array(jsonb_build_object('kind','network','relation','in_network','id',$5::text),
				jsonb_build_object('kind','zone','relation','in_zone','id',$7::text)),NULL)
		) AS source(kind,id,name,links,db) USING(kind)
		WHERE tenant_id='tenant' AND account_id=$1 AND region=$2`,
		f.vendor, f.region, f.id, f.databaseVPC(), f.placement.VPC, f.placement.Subnet, f.placement.Zone, strings.ToLower(f.engine), f.version); err != nil {
		t.Fatal(err)
	}
}

func assertAlibabaRecoveryInventory(t *testing.T, db *sql.DB, operation string, fixture *alibabaDatabaseRecoveryFixture, succeeded bool) {
	t.Helper()
	var targets, outbox int
	err := db.QueryRowContext(t.Context(), `SELECT
		(SELECT count(*) FROM cmp_inventory_objects o JOIN cmp_asset_ownership a USING(scope_id,external_id)
		 WHERE o.external_id=$2 AND a.project_id='project' AND o.database_instance->>'product'='alibaba-rds'
		   AND o.database_instance->>'engine'=$3 AND o.database_instance->>'version'=$4),
		(SELECT count(*) FROM cmp_operation_event_outbox AS o JOIN cmp_instance_operation_events AS e ON e.event_id=o.sequence
		 WHERE o.event_type='database-instance.operation.succeeded' AND e.operation_id=$1)`,
		operation, fixture.target, strings.ToLower(fixture.engine), fixture.version).Scan(&targets, &outbox)
	want := 0
	if succeeded {
		want = 1
	}
	if err != nil || targets != want || outbox != want {
		t.Fatalf("inconsistent clone inventory/outbox state: %d %d %v", targets, outbox, err)
	}
}
