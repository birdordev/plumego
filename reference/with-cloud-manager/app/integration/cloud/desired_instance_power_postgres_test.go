package cloudtest

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	dbutil "github.com/birdordev/plumego/store/db"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

const targetPowerPath = "/v1/tenants/lab/projects/compute/assets/instances/instance-a/desired-power"
const tencentPowerPath = targetPowerPath + "?account=tc&region=ap-test"

func TestAcceptanceDesiredInstancePower(t *testing.T) {
	db, app := prepareFreshnessReport(t)
	execFreshness(t, db, `INSERT INTO cmp_inventory_scopes (tenant_id,account_id,region,kind,credential_revision,lease_until,running,completed_at)
		VALUES ('lab','tc','ap-test','instance',1,now(),false,now()),('lab','ali','cn-test','instance',1,now(),false,now());
		INSERT INTO cmp_inventory_objects (scope_id,external_id,name,status,seen_generation)
		SELECT scope_id,'instance-a','example',CASE account_id WHEN 'tc' THEN 'RUNNING' WHEN 'ali' THEN 'Running' ELSE 'ACTIVE' END,generation
		FROM cmp_inventory_scopes WHERE tenant_id='lab' AND kind='instance';`)
	for _, test := range []struct{ path, provider string }{
		{tencentPowerPath, "tencent-cvm"}, {targetPowerPath + "?account=ali&region=cn-test", "alibaba-ecs"},
		{targetPowerPath + "?account=hw&region=cn-test", "huawei-ecs"},
	} {
		report := readPowerReport(t, app, test.path, "unconfigured")
		if report.Observation.State != "running" || report.Observation.Provider != test.provider || report.Spec.Revision != 0 {
			t.Fatalf("initial power baseline: %+v", report)
		}
	}
	const setStopped = `{"state":"stopped","max_age_seconds":900,"ownership_revision":"1"}`
	scheduleResponse(t, app, "PUT", tencentPowerPath, freshnessToken, `"0"`, setStopped, 403)
	execFreshness(t, db, `UPDATE cmp_memberships SET role='admin' WHERE tenant_id='lab' AND principal_id='viewer'`)
	scheduleResponse(t, app, "PUT", tencentPowerPath, freshnessToken, "", setStopped, 412)
	scheduleResponse(t, app, "PUT", tencentPowerPath, freshnessToken, `"0"`, strings.Replace(setStopped, `"1"`, `"2"`, 1), 412)
	scheduleResponse(t, app, "PUT", tencentPowerPath, freshnessToken, `"0"`, strings.Replace(setStopped, "900", "5", 1), 400)
	set := scheduleResponse(t, app, "PUT", tencentPowerPath, freshnessToken, `"0"`, setStopped, 200)
	if set.Header().Get("ETag") != `"1"` {
		t.Fatalf("unexpected power ETag: %s", set.Header().Get("ETag"))
	}
	readPowerReport(t, app, tencentPowerPath, "awaiting_observation")
	scheduleResponse(t, app, "PUT", tencentPowerPath, freshnessToken, `"1"`, setStopped, 200)
	verifyPowerObservation(t, db, app)
	verifyPowerAuditRollback(t, db, app)
	verifyPowerOwnership(t, app)
	verifyPowerCLIAndContract(t, app)
	verifyPowerAccountFence(t, db, app)
}

func verifyPowerObservation(t *testing.T, db *sql.DB, app http.Handler) {
	t.Helper()
	var scopeID int64
	if err := db.QueryRowContext(t.Context(), `SELECT scope_id FROM cmp_inventory_scopes
		WHERE (tenant_id,account_id,region,kind)=('lab','tc','ap-test','instance')`).Scan(&scopeID); err != nil {
		t.Fatal(err)
	}
	err := dbutil.WithTransaction(t.Context(), db, nil, func(tx *sql.Tx) error {
		return inventory.RecordObservedAssetStatus(t.Context(), tx, scopeID, "instance-a", "STOPPED")
	})
	if err != nil {
		t.Fatal(err)
	}
	aligned := readPowerReport(t, app, tencentPowerPath, "aligned")
	if aligned.Observation.Source != "operation_readback" || aligned.Observation.State != "stopped" {
		t.Fatalf("unexpected readback evidence: %+v", aligned.Observation)
	}
	store := inventory.NewStore(db)
	claim := startFreshnessScan(t, store, inventory.Key{Tenant: "lab", Account: "tc", Region: "ap-test", Kind: provider.Instance})
	_, done, err := store.ScanPage(t.Context(), claim, desiredPowerDiscovery{})
	if err != nil || !done {
		t.Fatalf("scan for drift: %v %v", done, err)
	}
	drift := readPowerReport(t, app, tencentPowerPath, "drifted")
	if drift.Observation.Source != "inventory_snapshot" {
		t.Fatalf("scan did not replace the readback source: %+v", drift.Observation)
	}
	execFreshness(t, db, "UPDATE cmp_inventory_objects SET status='REBOOTING' WHERE scope_id=$1", scopeID)
	readPowerReport(t, app, tencentPowerPath, "unknown_power")
	execFreshness(t, db, "UPDATE cmp_inventory_objects SET observed_at=now()-interval '2 hours' WHERE scope_id=$1", scopeID)
	readPowerReport(t, app, tencentPowerPath, "stale")
	execFreshness(t, db, "UPDATE cmp_inventory_objects SET observed_at=now(),missing_generation=2 WHERE scope_id=$1", scopeID)
	readPowerReport(t, app, tencentPowerPath, "missing_candidate")
	execFreshness(t, db, "UPDATE cmp_inventory_objects SET removed_at=now() WHERE scope_id=$1", scopeID)
	readPowerReport(t, app, tencentPowerPath, "removed")
	execFreshness(t, db, "UPDATE cmp_inventory_objects SET removed_at=NULL,missing_generation=NULL WHERE scope_id=$1", scopeID)
	execFreshness(t, db, "UPDATE cmp_inventory_scopes SET credential_revision=2 WHERE scope_id=$1", scopeID)
	readPowerReport(t, app, tencentPowerPath, "stale")
	execFreshness(t, db, "UPDATE cmp_inventory_scopes SET credential_revision=1 WHERE scope_id=$1", scopeID)
}

func verifyPowerAccountFence(t *testing.T, db *sql.DB, handler http.Handler) {
	t.Helper()
	const reportPath = targetPowerPath + "?account=hw&region=cn-test"
	scheduleResponse(t, handler, "PUT", reportPath, freshnessToken, `"0"`,
		`{"state":"running","max_age_seconds":900,"ownership_revision":"1"}`, 200)
	scheduleResponse(t, handler, "PATCH", "/v1/tenants/lab/projects/compute/cloud-accounts/hw", freshnessToken, `"1"`,
		`{"action":"rotate","credential_ref":"fixture/next-hw"}`, 200)
	pending := readPowerReport(t, handler, reportPath, "scope_changed")
	if pending.Observation.Availability != "access_unavailable" || pending.OwnershipRevision != 2 {
		t.Fatalf("rotation retained a current observation: %+v", pending)
	}
	identities := identity.NewStore(db)
	binding, err := identities.CloudAccountBinding(t.Context(), "lab", "hw")
	if err != nil {
		t.Fatal(err)
	}
	if err := identities.VerifyCloudAccount(t.Context(), "lab", "hw", binding, "fixture-hw"); err != nil {
		t.Fatal(err)
	}
	recovered := readPowerReport(t, handler, reportPath, "scope_changed")
	if recovered.Observation.Availability != "stale" || recovered.Observation.State != "" {
		t.Fatalf("old credential scope exposed a fresh status after re-verification: %+v", recovered)
	}
}

type desiredPowerDiscovery struct{}

func (desiredPowerDiscovery) Discover(context.Context, provider.Scope, string) (provider.Page, error) {
	return provider.Page{Objects: []provider.Object{{ID: "instance-a", Name: "example", Status: "RUNNING"}}}, nil
}

func verifyPowerAuditRollback(t *testing.T, db *sql.DB, app http.Handler) {
	t.Helper()
	execFreshness(t, db, `ALTER TABLE cmp_project_audit ADD CONSTRAINT block_desired_power_for_test
		CHECK (action<>'set-instance-desired-power') NOT VALID`)
	scheduleResponse(t, app, "PUT", tencentPowerPath, freshnessToken, `"1"`,
		`{"state":"running","max_age_seconds":900,"ownership_revision":"1"}`, 503)
	execFreshness(t, db, "ALTER TABLE cmp_project_audit DROP CONSTRAINT block_desired_power_for_test")
	var events, jobs int
	err := db.QueryRowContext(t.Context(), `SELECT
		(SELECT count(*) FROM cmp_project_audit WHERE action='set-instance-desired-power'),
		(SELECT count(*) FROM cmp_instance_operations)`).Scan(&events, &jobs)
	if err != nil || events != 1 || jobs != 0 {
		t.Fatalf("expectation mutation or no-op audit created unexpected effects: audit=%d jobs=%d err=%v", events, jobs, err)
	}
	if report := readPowerReport(t, app, tencentPowerPath, "unknown_power"); report.Spec.State != "stopped" || report.Spec.Revision != 1 {
		t.Fatalf("audit rollback lost expected config: %+v", report.Spec)
	}
}

func verifyPowerOwnership(t *testing.T, app http.Handler) {
	t.Helper()
	transfer := `{"account":"tc","region":"ap-test","kind":"instance","asset_id":"instance-a","target_project":"%s"}`
	const source = "/v1/tenants/lab/projects/compute/assets/ownership"
	const destination = "/v1/tenants/lab/projects/shared/assets/ownership"
	scheduleResponse(t, app, "PATCH", source, freshnessToken, `"1"`, fmt.Sprintf(transfer, "shared"), 200)
	scheduleResponse(t, app, "GET", tencentPowerPath, freshnessToken, "", "", 403)
	scheduleResponse(t, app, "GET", strings.Replace(tencentPowerPath, "/lab/", "/foreign/", 1), freshnessToken, "", "", 403)
	if report := readPowerReport(t, app, strings.Replace(tencentPowerPath, "/compute/", "/shared/", 1), "unconfigured"); report.Spec.Revision != 0 {
		t.Fatalf("old expectation followed its resource to a new project: %+v", report.Spec)
	}
	scheduleResponse(t, app, "PATCH", destination, freshnessToken, `"2"`, fmt.Sprintf(transfer, "compute"), 200)
	previous := readPowerReport(t, app, tencentPowerPath, "scope_changed")
	if previous.OwnershipRevision != 3 || previous.Spec.Revision != 1 {
		t.Fatalf("scope revision not fenced: %+v", previous)
	}
	scheduleResponse(t, app, "PUT", tencentPowerPath, freshnessToken, `"1"`, `{"state":"stopped","max_age_seconds":900,"ownership_revision":"1"}`, 412)
	scheduleResponse(t, app, "PUT", tencentPowerPath, freshnessToken, `"1"`, `{"state":"stopped","max_age_seconds":900,"ownership_revision":"3"}`, 200)
}

func verifyPowerCLIAndContract(t *testing.T, handler http.Handler) {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	run := func(args []string, body, want string) {
		t.Helper()
		var output bytes.Buffer
		err := commands.RunDesiredPowerClient(t.Context(), args, server.URL, freshnessToken, strings.NewReader(body), &output, server.Client().Transport)
		if err != nil || !strings.Contains(output.String(), want) {
			t.Fatalf("desired power CLI: %v %s", err, output.String())
		}
	}
	run([]string{"desired-power", "lab", "compute", "tc", "ap-test", "instance-a"}, "", `"assessment":"awaiting_observation"`)
	run([]string{"desired-power-set", "lab", "compute", "tc", "ap-test", "instance-a", "2"},
		`{"state":"unset","max_age_seconds":900,"ownership_revision":"3"}`, `"assessment":"unconfigured"`)
	spec := freshnessRequest(t, handler, "/openapi.json", "")
	var document openapi.Document
	if err := json.Unmarshal(spec.Body.Bytes(), &document); err != nil {
		t.Fatal(err)
	}
	path := document.Paths["/v1/tenants/{tenant}/projects/{project}/assets/instances/{asset}/desired-power"]
	if path.Get == nil || path.Put == nil || path.Put.OperationID != "setInstanceDesiredPower" ||
		path.Put.RequestBody == nil || path.Put.Responses["412"].Description == "" || len(path.Put.Security) != 2 {
		t.Fatalf("invalid desired power OpenAPI: %+v", path)
	}
}

func readPowerReport(t *testing.T, handler http.Handler, path, assessment string) inventory.InstancePowerReport {
	t.Helper()
	response := scheduleResponse(t, handler, "GET", path, freshnessToken, "", "", 200)
	var envelope struct {
		Data inventory.InstancePowerReport `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	report := envelope.Data
	if report.Assessment != assessment {
		t.Fatalf("unexpected power assessment for %s: %+v, expected %s", path, report, assessment)
	}
	return report
}
