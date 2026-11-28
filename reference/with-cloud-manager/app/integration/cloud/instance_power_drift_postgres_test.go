package cloudtest

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/internal/inventory"
)

const powerDriftPath = "/v1/tenants/lab/projects/compute/assets/instances/power-drift"

func TestAcceptanceInstancePowerDrift(t *testing.T) {
	db, handler := prepareFreshnessReport(t)
	seedPowerDrift(t, db)
	all := readPowerDrift(t, handler, powerDriftPath)
	if len(all.Items) != 4 || all.Next != "" {
		t.Fatalf("expected four distinct instance references: %+v", all)
	}
	for _, item := range all.Items {
		path := strings.Replace(targetPowerPath, "instance-a", item.ID, 1)
		match := readPowerReport(t, handler, path+"?"+url.Values{"account": {item.Account}, "region": {item.Region}}.Encode(), "drifted")
		if item.DesiredState != match.Spec.State || item.ObservedState != match.Observation.State ||
			item.Source != match.Observation.Source || !item.ObservedAt.Equal(match.Observation.At) {
			t.Fatalf("detail and list disagree: item=%+v report=%+v", item, match)
		}
	}
	for _, path := range []string{
		strings.Replace(powerDriftPath, "/lab/", "/foreign/", 1),
		strings.Replace(powerDriftPath, "/compute/", "/denied/", 1),
	} {
		scheduleResponse(t, handler, http.MethodGet, path, freshnessToken, "", "", http.StatusForbidden)
	}
	scheduleResponse(t, handler, http.MethodGet, powerDriftPath, "", "", "", http.StatusUnauthorized)
	shared := strings.Replace(powerDriftPath, "/compute/", "/shared/", 1)
	if found := readPowerDrift(t, handler, shared); len(found.Items) != 0 {
		t.Fatalf("account sharing exposed a different project's expectation: %+v", found)
	}
	checkPowerDriftPagination(t, handler)
	checkPowerDriftEvidence(t, db, handler)
	checkPowerDriftClient(t, handler)
}

func seedPowerDrift(t *testing.T, db *sql.DB) {
	t.Helper()
	execFreshness(t, db, `INSERT INTO cmp_inventory_scopes (tenant_id,account_id,region,kind,credential_revision,lease_until,running,completed_at)
		VALUES ('lab','tc','ap-test','instance',1,now(),false,now()),('lab','ali','cn-test','instance',1,now(),false,now());
		INSERT INTO cmp_inventory_objects (scope_id,external_id,name,status,seen_generation,power_observation_source,observed_at)
		SELECT s.scope_id,fixture.id,fixture.id,fixture.native,s.generation,fixture.source,now()
		FROM cmp_inventory_scopes s JOIN (VALUES ('tc','shared-id','RUNNING','inventory_snapshot'),
			('tc','second','RUNNING','inventory_snapshot'), ('tc','awaiting','RUNNING','inventory_snapshot'),
			('tc','aligned','STOPPED','inventory_snapshot'),
			('ali','shared-id','Stopped','operation_readback'),('hw','shared-id','ACTIVE','inventory_snapshot'))
			AS fixture(account,id,native,source) ON fixture.account=s.account_id
		WHERE s.tenant_id='lab' AND s.kind='instance';
		INSERT INTO cmp_instance_desired_power (tenant_id,project_id,scope_id,external_id,state,max_age_seconds,
			ownership_revision,ownership_source,modified_at)
		SELECT 'lab','compute',s.scope_id,o.external_id,CASE s.account_id WHEN 'ali' THEN 'running' ELSE 'stopped' END,
			900,1,'account',CASE o.external_id WHEN 'awaiting' THEN o.observed_at+interval '1 second' ELSE o.observed_at END
		FROM cmp_inventory_scopes s JOIN cmp_inventory_objects o USING (scope_id)
		WHERE s.tenant_id='lab' AND s.kind='instance';`)
}

func checkPowerDriftPagination(t *testing.T, handler http.Handler) {
	t.Helper()
	filtered := powerDriftPath + "?account=tc&region=ap-test&limit=1"
	first := readPowerDrift(t, handler, filtered)
	if len(first.Items) != 1 || first.Items[0].Account != "tc" || first.Next == "" {
		t.Fatalf("unexpected first page: %+v", first)
	}
	second := readPowerDrift(t, handler, filtered+"&cursor="+url.QueryEscape(first.Next))
	if len(second.Items) != 1 || second.Items[0].Account != "tc" || second.Items[0].ID == first.Items[0].ID || second.Next != "" {
		t.Fatalf("unexpected second page: %+v", second)
	}
	for _, invalid := range []string{"cursor=not-a-position", "limit=201", "account=tc&account=ali", "kind=instance",
		"account=ali&region=ap-test&cursor=" + url.QueryEscape(first.Next)} {
		scheduleResponse(t, handler, http.MethodGet, powerDriftPath+"?"+invalid, freshnessToken, "", "", http.StatusBadRequest)
	}
}

func checkPowerDriftEvidence(t *testing.T, db *sql.DB, handler http.Handler) {
	t.Helper()
	ali := powerDriftPath + "?account=ali"
	for _, sql := range []string{
		"UPDATE cmp_inventory_objects SET status='Starting' WHERE status='Stopped'",
		"UPDATE cmp_inventory_objects SET status='Stopped',observed_at=now()-interval '1 hour' WHERE status='Starting'",
		"UPDATE cmp_inventory_objects SET observed_at=now(),missing_generation=2 WHERE status='Stopped'",
		"UPDATE cmp_inventory_objects SET missing_generation=NULL,removed_at=now() WHERE status='Stopped'",
		`UPDATE cmp_inventory_objects SET removed_at=NULL,seen_generation=seen_generation-1 WHERE status='Stopped'`,
	} {
		execFreshness(t, db, sql)
		if got := readPowerDrift(t, handler, ali); len(got.Items) != 0 {
			t.Fatalf("invalid observation reported as drift after %q: %+v", sql, got)
		}
	}
	execFreshness(t, db, `UPDATE cmp_inventory_objects SET seen_generation=seen_generation+1 WHERE status='Stopped';
		UPDATE cmp_inventory_scopes SET credential_revision=2 WHERE (tenant_id,account_id,kind)=('lab','ali','instance')`)
	if got := readPowerDrift(t, handler, ali); len(got.Items) != 0 {
		t.Fatalf("outdated credential observation reported as drift: %+v", got)
	}
	execFreshness(t, db, `UPDATE cmp_memberships SET role='admin' WHERE tenant_id='lab' AND principal_id='viewer'`)
	transfer := `{"account":"tc","region":"ap-test","kind":"instance","asset_id":"second","target_project":"shared"}`
	scheduleResponse(t, handler, http.MethodPatch, "/v1/tenants/lab/projects/compute/assets/ownership", freshnessToken, `"1"`, transfer, http.StatusOK)
	compute := readPowerDrift(t, handler, powerDriftPath+"?account=tc")
	sharedPath := strings.Replace(powerDriftPath, "/compute/", "/shared/", 1)
	shared := readPowerDrift(t, handler, sharedPath)
	if len(compute.Items) != 1 || compute.Items[0].ID != "shared-id" || len(shared.Items) != 0 {
		t.Fatalf("old expectation visible after transfer: compute=%+v shared=%+v", compute, shared)
	}
	sharedInstance := strings.Replace(strings.Replace(tencentPowerPath, "/compute/", "/shared/", 1), "instance-a/", "second/", 1)
	input := `{"state":"stopped","max_age_seconds":900,"ownership_revision":"2"}`
	scheduleResponse(t, handler, http.MethodPut, sharedInstance, freshnessToken, `"0"`, input, http.StatusOK)
	execFreshness(t, db, `UPDATE cmp_inventory_objects SET observed_at=now() WHERE external_id='second'`)
	if got := readPowerDrift(t, handler, sharedPath); len(got.Items) != 1 {
		t.Fatalf("current owner could not see its confirmed drift: %+v", got)
	}
	execFreshness(t, db, `DELETE FROM cmp_cloud_account_grants WHERE (tenant_id,account_id,project_id)=('lab','tc','shared')`)
	readPowerReport(t, handler, sharedInstance, "access_unavailable")
	if got := readPowerDrift(t, handler, sharedPath); len(got.Items) != 0 {
		t.Fatalf("revoked account access exposed drift: %+v", got)
	}
}

func checkPowerDriftClient(t *testing.T, handler http.Handler) {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	var output bytes.Buffer
	args := []string{"power-drift", "lab", "compute", "--account", "hw", "--limit", "1"}
	err := commands.RunAssetsClient(t.Context(), args, server.URL, freshnessToken, &output, server.Client().Transport)
	if err != nil || !strings.Contains(output.String(), `"provider":"huawei-ecs"`) {
		t.Fatalf("drift CLI: %v %s", err, output.String())
	}
	spec := freshnessRequest(t, handler, "/openapi.json", "")
	var document openapi.Document
	if err := json.Unmarshal(spec.Body.Bytes(), &document); err != nil {
		t.Fatal(err)
	}
	op := document.Paths["/v1/tenants/{tenant}/projects/{project}/assets/instances/power-drift"].Get
	if op == nil || op.OperationID != "listInstancePowerDrift" || len(op.Security) != 2 ||
		op.Responses["200"].Content["application/json"].Schema.Properties["data"].Properties["items"].Items == nil {
		t.Fatalf("invalid power drift OpenAPI: %+v", op)
	}
}

func readPowerDrift(t *testing.T, handler http.Handler, path string) inventory.InstancePowerDriftPage {
	t.Helper()
	response := scheduleResponse(t, handler, http.MethodGet, path, freshnessToken, "", "", http.StatusOK)
	var envelope struct {
		Data inventory.InstancePowerDriftPage `json:"data"`
	}
	if response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("power drift response is cacheable: %v", response.Header())
	}
	if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	return envelope.Data
}
