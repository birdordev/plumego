package cloudtest

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/internal/alerts"
)

const bucketBlockAlert = "bucket_public_access_block_incomplete"

func readBucketBlockRemediationAlert(t *testing.T, db *sql.DB, api http.Handler, status string) alerts.Alert {
	t.Helper()
	bucketSweepSQL(t, db, `UPDATE cmp_project_alert_checks SET next_at=statement_timestamp() +
		CASE WHEN (tenant_id,project_id)=('tenant','project') THEN interval '-1 second' ELSE interval '1 hour' END`)
	store := alerts.NewStore(db).WithProjectEvaluation(alertservice.EvaluateProjectAlerts)
	if worked, err := store.EvaluateNext(t.Context()); err != nil || !worked {
		t.Fatalf("evaluate bucket remediation alert: worked=%t err=%v", worked, err)
	}
	var page alerts.Page
	path := "/v1/tenants/tenant/projects/project/alerts?rule=" + bucketBlockAlert + "&status=" + status
	testsupport.DecodeProjectData(t, scheduleResponse(t, api, http.MethodGet, path, bucketVersionActor, "", "", http.StatusOK), &page)
	if len(page.Items) != 1 {
		t.Fatalf("expected one %s remediation alert, got %+v", status, page.Items)
	}
	return page.Items[0]
}

func TestAcceptanceBucketPublicAccessBlockAlerts(t *testing.T) {
	db, app := prepareFreshnessReport(t)
	seedBucketAlertEvidence(t, db)
	execFreshness(t, db, `UPDATE cmp_inventory_schedules SET enabled=false;
		INSERT INTO cmp_cloud_account_grants (tenant_id,account_id,project_id) VALUES ('lab','ali','shared');
		INSERT INTO cmp_inventory_schedules (tenant_id,account_id,region,kind,interval_seconds,enabled)
			SELECT tenant_id,account_id,region,'object-bucket-public-access-block',3600,true
			FROM cmp_inventory_scopes WHERE kind='object-bucket';
		INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation,object_bucket)
			SELECT scope_id,'second-oss@2026-01-01T00:00:00Z','second-oss','observed',1,jsonb_build_object('location','cn-hangzhou')
			FROM cmp_inventory_scopes WHERE (tenant_id,account_id,kind)=('lab','ali','object-bucket');
		INSERT INTO cmp_bucket_public_access_block(scope_id,external_id,credential_revision,location,state,refresh_started_at,observed_at)
			SELECT scope_id,o.external_id,1,o.object_bucket->>'location',CASE WHEN s.account_id='hw' THEN 'partial' ELSE 'disabled' END,now(),now()
			FROM cmp_inventory_objects o JOIN cmp_inventory_scopes s USING (scope_id) WHERE s.kind='object-bucket'`)
	store := alerts.NewStore(db).WithProjectEvaluation(alertservice.EvaluateProjectAlerts)
	due := func(project string) {
		t.Helper()
		execFreshness(t, db, `UPDATE cmp_project_alert_checks SET next_at=statement_timestamp() +
			CASE WHEN (tenant_id,project_id)=('lab',$1) THEN interval '-1 second' ELSE interval '1 hour' END`, project)
	}
	evaluate := func(project string) {
		t.Helper()
		due(project)
		if worked, err := store.EvaluateNext(t.Context()); err != nil || !worked {
			t.Fatalf("bucket block evaluation: worked=%t error=%v", worked, err)
		}
	}
	alertPath := func(project string) string { return "/v1/tenants/lab/projects/" + project + "/alerts" }
	list := func(project, status string) []alerts.Alert {
		t.Helper()
		var page alerts.Page
		path := alertPath(project) + "?rule=" + bucketBlockAlert + "&status=" + status
		response := scheduleResponse(t, app, http.MethodGet, path, freshnessToken, "", "", http.StatusOK)
		testsupport.DecodeProjectData(t, response, &page)
		if strings.Contains(response.Body.String(), "fixture/private") || response.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("unsafe alert response")
		}
		return page.Items
	}
	execFreshness(t, db, `ALTER TABLE cmp_operation_event_outbox ADD CONSTRAINT fixture_block_alert_notification
		CHECK (event_type<>'project.alert.opened') NOT VALID`)
	due("compute")
	if worked, err := store.EvaluateNext(t.Context()); err == nil || worked || len(list("compute", "all")) != 0 {
		t.Fatal("notification failure did not roll back alert openings")
	}
	execFreshness(t, db, `ALTER TABLE cmp_operation_event_outbox DROP CONSTRAINT fixture_block_alert_notification`)
	runConcurrentProjectEvaluators(t, store)
	opened := list("compute", "active")
	assertBucketAlertAccounts(t, opened, "ali", "hw")
	byAccount := make(map[string]alerts.Alert)
	for _, alert := range opened {
		if alert.SourceStatus != "public_access_block_incomplete" || alert.Region != "global" || alert.ResolutionReason != "" {
			t.Fatalf("invalid bucket block alert projection: %+v", alert)
		}
		byAccount[alert.Account] = alert
	}
	evaluate("shared")
	assertBucketAlertAccounts(t, list("shared", "all"))
	wrongTenant := strings.Replace(alertPath("compute"), "/lab/", "/foreign/", 1)
	scheduleResponse(t, app, http.MethodGet, wrongTenant+"?rule="+bucketBlockAlert, freshnessToken, "", "", http.StatusForbidden)
	checkBucketBlockAlertCLI(t, app)

	// 过期、缺失或来自旧凭据的观测保留活动告警。
	execFreshness(t, db, `UPDATE cmp_bucket_public_access_block SET state='enabled',observed_at=now()-interval '2 days';
		DELETE FROM cmp_bucket_public_access_block WHERE external_id LIKE 'second-oss@%';
		UPDATE cmp_cloud_accounts SET credential_revision=2 WHERE (tenant_id,account_id)=('lab','hw');
		UPDATE cmp_inventory_scopes SET credential_revision=2 WHERE (tenant_id,account_id,kind)=('lab','hw','object-bucket')`)
	evaluate("compute")
	assertBucketAlertAccounts(t, list("compute", "active"), "ali", "hw")
	execFreshness(t, db, `UPDATE cmp_bucket_public_access_block SET observed_at=now() WHERE external_id LIKE 'bkt-oss@%';
		UPDATE cmp_inventory_schedules SET enabled=false WHERE (tenant_id,account_id,kind)=('lab','hw','object-bucket-public-access-block')`)
	evaluate("compute")
	assertBucketAlertAccounts(t, list("compute", "active"), "ali")
	execFreshness(t, db, `INSERT INTO cmp_bucket_public_access_block(scope_id,external_id,credential_revision,location,state,refresh_started_at,observed_at)
		SELECT scope_id,external_id,1,'cn-hangzhou','enabled',now(),now() FROM cmp_inventory_objects WHERE external_id LIKE 'second-oss@%'`)
	evaluate("compute")
	assertBucketAlertAccounts(t, list("compute", "active"))
	resolved := list("compute", "resolved")
	assertBucketAlertAccounts(t, resolved, "ali", "hw")
	for _, alert := range resolved {
		want := "aligned"
		if alert.Account == "hw" {
			want = "monitoring_ended"
		}
		if alert.ID != byAccount[alert.Account].ID || alert.ResolutionReason != want || alert.Revision != 2 {
			t.Fatalf("invalid bucket block resolution: %+v", alert)
		}
	}
	var transitions int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_operation_event_outbox
		WHERE sink_id='bucket-owner' AND event_type='project.alert.resolved'
		AND convert_from(body,'UTF8')::jsonb->>'rule'=$1 AND convert_from(body,'UTF8')::jsonb->>'resolution_reason' IN ('aligned','monitoring_ended')`,
		bucketBlockAlert).Scan(&transitions); err != nil || transitions != 2 {
		t.Fatalf("resolution notifications: count=%d err=%v", transitions, err)
	}
	execFreshness(t, db, `UPDATE cmp_bucket_public_access_block SET state='disabled' WHERE external_id LIKE 'second-oss@%'`)
	evaluate("compute")
	newAlert := list("compute", "active")
	assertBucketAlertAccounts(t, newAlert, "ali")
	if newAlert[0].ID == byAccount["ali"].ID {
		t.Fatal("recurrence reused the resolved alert")
	}
}

func checkBucketBlockAlertCLI(t *testing.T, handler http.Handler) {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	var output bytes.Buffer
	err := commands.RunAlertsClient(t.Context(), []string{"list", "lab", "compute", "--rule", bucketBlockAlert},
		server.URL, freshnessToken, &output, server.Client().Transport)
	var page alerts.Page
	if decodeErr := json.Unmarshal(output.Bytes(), &page); err != nil || decodeErr != nil {
		t.Fatalf("bucket block CLI failed: %v / %v", err, decodeErr)
	}
	assertBucketAlertAccounts(t, page.Items, "ali", "hw")
}
