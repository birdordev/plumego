package fleet

import (
	"crypto/sha256"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/birdordev/plumego/core"

	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
)

func TestFleetConnectorDrillPostgresRejectsHeartbeatAndDelayedSnapshot(t *testing.T) {
	p := testPlan()
	station := Station{Plan: p}
	db, ctx := dbtest.Open(t), t.Context()
	if err := identity.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	if err := identity.MigrateServiceTokens(ctx, db); err != nil {
		t.Fatal(err)
	}
	if err := identity.MigrateProjectServiceAccounts(ctx, db); err != nil {
		t.Fatal(err)
	}
	if err := dbschema.Apply(ctx, db, localruntime.Migration); err != nil {
		t.Fatal(err)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO cmp_tenants(tenant_id) VALUES ('tenant');
		INSERT INTO cmp_projects(tenant_id,project_id) VALUES ('tenant','project');
		INSERT INTO cmp_principals(tenant_id,principal_id,kind,issuer,subject) VALUES ('tenant','site','service','test','site');
		INSERT INTO cmp_memberships(tenant_id,project_id,principal_id,role) VALUES ('tenant','project','site','viewer');
		INSERT INTO cmp_project_service_accounts(tenant_id,project_id,principal_id) VALUES ('tenant','project','site');
		INSERT INTO cmp_local_connectors(tenant_id,project_id,connector_id,agent_id) VALUES ('tenant','project','fleet','site');`)
	token := strings.Repeat("fleet-drill-fixture-", 2)
	hash := sha256.Sum256([]byte(token))
	exec(`INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at) VALUES ($1,'tenant','site',clock_timestamp()+interval '1 hour')`, hash[:])
	store := localruntime.NewStore(db)
	api := core.New(core.DefaultConfig(), core.AppDependencies{})
	if err := localruntime.Register(api, store); err != nil {
		t.Fatal(err)
	}
	if err := api.Prepare(); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(api)
	defer server.Close()
	cloud, err := NewCloud(p, server.URL, token, server.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	scope := identity.Scope{Tenant: p.Tenant, Project: p.Project}
	publish := func(seq int64, resources *[]localruntime.Resource) {
		t.Helper()
		if _, err := store.Publish(ctx, token, scope, "fleet", localruntime.Report{Sequence: seq, Resources: resources}); err != nil {
			t.Fatal(err)
		}
	}
	capture := func() DrillSample {
		t.Helper()
		o := healthyDrillObservation(p, time.Now().UTC())
		connector, witness, err := station.captureDrillConnector(ctx, cloud, "fleet", o.Nodes)
		if err != nil {
			t.Fatal(err)
		}
		return DrillSample{PlanSHA: p.digest(), ClusterUID: "cluster-id", Observation: o, Connector: &connector, Snapshot: &witness}
	}
	initial := healthyDrillObservation(p, time.Now().UTC().Add(-3*time.Minute))
	resources := station.observationResources(initial, nil, nil)
	publish(1, &resources)
	exec(`UPDATE cmp_local_connectors SET observed_at=clock_timestamp()-interval '2 minutes',
		last_seen_at=clock_timestamp()-interval '87 seconds' WHERE connector_id='fleet'`)
	base := capture()
	if base.Connector.Status != "online" {
		t.Fatal("expected online connector at baseline")
	}
	var down DrillSample
	for deadline := time.Now().Add(6 * time.Second); time.Now().Before(deadline); {
		down = capture()
		if down.Connector.Status == "offline" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if down.Connector.Status != "offline" || base.Snapshot.SHA256 != down.Snapshot.SHA256 {
		t.Fatal("storage did not preserve the baseline snapshot during the outage")
	}
	check := func(wantPass bool) {
		t.Helper()
		up := capture()
		report, err := CheckDrill(p, "connector-loss", "", time.Minute, 100, true, base, down, up)
		if report.Passed != wantPass || (err == nil) != wantPass {
			t.Fatalf("unexpected connector drill result: %+v %v", report, err)
		}
	}
	publish(2, nil)
	check(false)
	publish(3, &resources)
	check(false)
	recovered := healthyDrillObservation(p, time.Now().UTC())
	resources = station.observationResources(recovered, nil, nil)
	publish(4, &resources)
	check(true)
}
