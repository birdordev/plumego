package cloudtest

import (
	"database/sql"
	"net/http"
	"testing"
	"time"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

func TestAcceptanceDNSWritesRejectLateAuthorizationChanges(t *testing.T) {
	for _, f := range dnsCreationFixtures() {
		t.Run(f.command+"/create", func(t *testing.T) {
			t.Parallel()
			verifyDNSCreationGuard(t, f)
		})
	}
	for _, change := range []string{"update", "delete", "enable", "disable"} {
		for _, f := range dnsStatusFixtures() {
			t.Run(f.command+"/"+change, func(t *testing.T) {
				t.Parallel()
				verifyDNSChangeGuard(t, f, change)
			})
		}
	}
}

type dnsGuardSnapshot struct {
	observedAt time.Time
	records    string
}

func seedDNSGuardSnapshot(t *testing.T, db *sql.DB, f *dnsFixture, config publiccloud.Config, transport http.RoundTripper) dnsGuardSnapshot {
	t.Helper()
	seedNetworkDispatchAccount(t, db, &f.vpcCreationFixture)
	pitrExec(t, db, `UPDATE cmp_memberships SET role='admin'
		WHERE (tenant_id,project_id,principal_id)=('tenant','project','operator')`)
	pitrExec(t, db, `WITH scope AS (
		INSERT INTO cmp_inventory_scopes(tenant_id,account_id,region,kind,credential_revision,lease_until)
		VALUES ('tenant',$1,'global','dns-zone',1,now()) RETURNING scope_id
	) INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation)
	SELECT scope_id,$2,'example.test','active',1 FROM scope`, f.vendor, f.id)
	client, err := publiccloud.Connect(t.Context(), f.vendor, config, transport)
	if err != nil {
		t.Fatal(err)
	}
	key := inventory.Key{Tenant: "tenant", Account: f.vendor, Region: provider.DNSGlobalScope, Kind: provider.DNSZone}
	if err := inventory.NewStore(db).RefreshDNSRecords(t.Context(), key, f.id, 1, client); err != nil {
		t.Fatal(err)
	}
	var snapshot dnsGuardSnapshot
	if err := db.QueryRowContext(t.Context(), `SELECT observed_at,records::text FROM cmp_dns_zone_records WHERE external_id=$1`, f.id).
		Scan(&snapshot.observedAt, &snapshot.records); err != nil {
		t.Fatal(err)
	}
	return snapshot
}

func verifyDNSCreationGuard(t *testing.T, f *dnsCreationFixture) {
	t.Helper()
	db := openCloudDispatchFixture(t)
	config := publicCloudDispatchFixtureConfig(&f.vpcCreationFixture)
	config.AllowDNSRecordCreation = true
	transport := cloudDispatchFixtureTransport(t, func(w http.ResponseWriter, r *http.Request) { f.serveCreation(t, w, r) })
	snapshot := seedDNSGuardSnapshot(t, db, &f.dnsFixture, config, transport)
	const action = "create-dns-record"
	seedFixtureOperationRollout(t, db, f.vendor, provider.DNSGlobalScope, action)
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	op, err := operations.NewStore(db).SubmitDNSRecordCreation(t.Context(), networkDispatchActor, scope, action+"-send-guard", 1,
		operations.DNSRecordCreationInput{Account: f.vendor, AssetID: f.id, ObservedAt: snapshot.observedAt, DNSRecordSpec: f.spec()})
	if err != nil {
		t.Fatal(err)
	}
	verifyDNSWriteBlockedAtSend(t, db, f.id, op, snapshot, cloudDispatchFixtureConnector(config, transport), f.writes.Load)
	var missing bool
	if err := db.QueryRowContext(t.Context(), `SELECT record_id='' FROM cmp_dns_record_creation_intents WHERE operation_id=$1`, op.ID).
		Scan(&missing); err != nil || !missing {
		t.Fatalf("被拦截的创建操作登记了厂商记录标识 missing=%t err=%v", missing, err)
	}
}

func verifyDNSChangeGuard(t *testing.T, f *dnsStatusFixture, change string) {
	t.Helper()
	db := openCloudDispatchFixture(t)
	config := publicCloudDispatchFixtureConfig(&f.vpcCreationFixture)
	serve, writes := f.serveStatus, f.writes.Load
	switch change {
	case "update":
		config.AllowDNSRecordUpdate = true
		update := &dnsUpdateFixture{dnsStatusFixture: f}
		serve, writes = update.serveUpdate, update.updateWrites.Load
	case "delete":
		config.AllowDNSRecordDeletion = true
		f.lastDisabled.Store(true)
		deletion := &dnsDeletionFixture{dnsStatusFixture: f}
		serve, writes = deletion.serveDeletion, deletion.deletions.Load
	case "enable", "disable":
		config.AllowDNSRecordStatus = true
		enabled := change == "enable"
		f.enable.Store(enabled)
		f.lastDisabled.Store(enabled)
	}
	transport := cloudDispatchFixtureTransport(t, func(w http.ResponseWriter, r *http.Request) { serve(t, w, r) })
	snapshot := seedDNSGuardSnapshot(t, db, &f.dnsFixture, config, transport)
	op := submitDNSGuardChange(t, db, f, change, snapshot.observedAt)
	verifyDNSWriteBlockedAtSend(t, db, f.id, op, snapshot, cloudDispatchFixtureConnector(config, transport), writes)
}

func submitDNSGuardChange(t *testing.T, db *sql.DB, f *dnsStatusFixture, change string, observedAt time.Time) operations.Operation {
	t.Helper()
	store := operations.NewStore(db)
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	key := change + "-dns-send-guard"
	var op operations.Operation
	var err error
	switch change {
	case "update":
		seedFixtureOperationRollout(t, db, f.vendor, provider.DNSGlobalScope, "update-dns-record")
		values := []string{f.recordValue("192.0.2.44")}
		if f.vendor == provider.HuaweiECS {
			values = append(values, f.recordValue("192.0.2.43"))
		}
		op, err = store.SubmitDNSRecordUpdate(t.Context(), networkDispatchActor, scope, key, 1,
			operations.DNSRecordUpdateInput{Account: f.vendor, AssetID: f.id, RecordID: f.recordID(),
				ObservedAt: observedAt, Values: values, TTL: 300})
	case "delete":
		seedFixtureOperationRollout(t, db, f.vendor, provider.DNSGlobalScope, "delete-dns-record")
		op, err = store.SubmitDNSRecordDeletion(t.Context(), networkDispatchActor, scope, key, 1,
			operations.DNSRecordDeletionInput{Account: f.vendor, AssetID: f.id, RecordID: f.recordID(), ObservedAt: observedAt})
	case "enable", "disable":
		seedFixtureOperationRollout(t, db, f.vendor, provider.DNSGlobalScope, "set-dns-record-status")
		enabled := change == "enable"
		op, err = store.SubmitDNSRecordStatus(t.Context(), networkDispatchActor, scope, key, 1,
			operations.DNSRecordStatusInput{Account: f.vendor, AssetID: f.id, RecordID: f.recordID(), ObservedAt: observedAt, Enabled: &enabled})
	}
	if err != nil || op.ID == "" {
		t.Fatalf("DNS 申请未受理 operation=%q err=%v", op.ID, err)
	}
	return op
}

func verifyDNSWriteBlockedAtSend(t *testing.T, db *sql.DB, id string, op operations.Operation, snapshot dnsGuardSnapshot,
	connect operations.ConnectBudgetedOperator, writes func() int32,
) {
	t.Helper()
	var reserved bool
	err := db.QueryRowContext(t.Context(), `SELECT EXISTS (
		SELECT FROM cmp_dns_zone_change_reservations WHERE operation_id=$1
	)`, op.ID).Scan(&reserved)
	if err != nil || !reserved {
		t.Fatalf("DNS 写入受理后缺少预留 reserved=%t err=%v", reserved, err)
	}
	approveAndAssertCloudWriteBlockedAtSend(t, db, op, networkDispatchReviewer, connect, writes)
	var unchanged bool
	err = db.QueryRowContext(t.Context(), `SELECT observed_at=$2 AND records=$3::jsonb AND NOT invalidated,
		EXISTS(SELECT FROM cmp_dns_zone_change_reservations WHERE operation_id=$4)
		FROM cmp_dns_zone_records WHERE external_id=$1`, id, snapshot.observedAt, snapshot.records, op.ID).
		Scan(&unchanged, &reserved)
	if err != nil || !unchanged || reserved {
		t.Fatalf("DNS 快照或写入预留状态不符 unchanged=%t reserved=%t err=%v", unchanged, reserved, err)
	}
}
