package cloudtest

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/controller"
)

const (
	dataAlertAdmin   = "fixture-bucket-data-alert-admin-token"
	dataAlertPath    = "/v1/tenants/lab/projects/compute/alerts"
	replicationAlert = "bucket_replication_not_active"
	lifecycleAlert   = "bucket_lifecycle_expiration_configured"
	retentionAlert   = "bucket_retention_incomplete"
)

func TestAcceptanceBucketDataProtectionAlerts(t *testing.T) {
	db, api := prepareFreshnessReport(t)
	seedBucketDataAlerts(t, db)
	store := alerts.NewStore(db).WithProjectEvaluation(alertservice.EvaluateProjectAlerts)
	due := func(project string) {
		t.Helper()
		execFreshness(t, db, `UPDATE cmp_project_alert_checks SET next_at=statement_timestamp()+
			CASE WHEN (tenant_id,project_id)=('lab',$1) THEN interval '-1 second' ELSE interval '1 hour' END`, project)
	}
	evaluate := func(project string) {
		t.Helper()
		due(project)
		if worked, err := store.EvaluateNext(t.Context()); err != nil || !worked {
			t.Fatalf("object data protection evaluation: worked=%t err=%v", worked, err)
		}
	}
	list := func(project, rule, status string) []alerts.Alert {
		t.Helper()
		path := strings.Replace(dataAlertPath, "/compute/", "/"+project+"/", 1) + "?rule=" + rule + "&status=" + status
		var page alerts.Page
		testsupport.DecodeProjectData(t, scheduleResponse(t, api, http.MethodGet, path, freshnessToken, "", "", http.StatusOK), &page)
		return page.Items
	}

	replication := createDataAlertSchedule(t, api, "tc", controller.BucketReplicationScheduleKind, false)
	lifecycle := createDataAlertSchedule(t, api, "ali", controller.BucketLifecycleScheduleKind, true)
	retention := createDataAlertSchedule(t, api, "hw", controller.BucketRetentionScheduleKind, true)
	evaluate("compute")
	assertBucketAlertAccounts(t, list("compute", replicationAlert, "all"))
	assertBucketAlertAccounts(t, list("compute", lifecycleAlert, "active"), "ali")
	assertBucketAlertAccounts(t, list("compute", retentionAlert, "active"), "hw")
	verifyDataAlertScheduleUpdates(t, api, replication)

	execFreshness(t, db, `ALTER TABLE cmp_operation_event_outbox ADD CONSTRAINT fixture_data_alert_notification
		CHECK (event_type<>'project.alert.opened') NOT VALID`)
	due("compute")
	if worked, err := store.EvaluateNext(t.Context()); worked || err == nil || len(list("compute", replicationAlert, "all")) != 0 {
		t.Fatal("outbox failure did not roll back the newly enabled replication alert")
	}
	execFreshness(t, db, `ALTER TABLE cmp_operation_event_outbox DROP CONSTRAINT fixture_data_alert_notification`)
	runConcurrentProjectEvaluators(t, store)
	opened := list("compute", replicationAlert, "active")
	assertBucketAlertAccounts(t, opened, "tc")
	if opened[0].SourceStatus != "replication_not_active" {
		t.Fatalf("unexpected replication source status: %+v", opened[0])
	}
	evaluate("shared")
	for _, rule := range []string{replicationAlert, lifecycleAlert, retentionAlert} {
		assertBucketAlertAccounts(t, list("shared", rule, "all"))
	}
	assertBucketDataAlertCLI(t, api)

	execFreshness(t, db, `UPDATE cmp_bucket_replication SET state='active', observed_at=now()
		WHERE external_id LIKE 'bkt-cos@%';
		UPDATE cmp_bucket_replication SET state='active',observed_at=now()-interval '2 days' WHERE external_id LIKE 'safe-cos@%';
		UPDATE cmp_cloud_accounts SET credential_revision=2 WHERE (tenant_id,account_id)=('lab','ali');
		UPDATE cmp_inventory_scopes SET credential_revision=2 WHERE (tenant_id,account_id,kind)=('lab','ali','object-bucket');
		DELETE FROM cmp_bucket_retention WHERE external_id LIKE 'bkt-obs@%'`)
	evaluate("compute")
	assertBucketAlertAccounts(t, list("compute", replicationAlert, "active"), "tc")
	assertBucketAlertAccounts(t, list("compute", lifecycleAlert, "active"), "ali")
	assertBucketAlertAccounts(t, list("compute", retentionAlert, "active"), "hw")

	execFreshness(t, db, `UPDATE cmp_bucket_replication SET observed_at=now() WHERE external_id LIKE 'safe-cos@%'`)
	updateDataAlertSchedule(t, api, "ali", lifecycle, dataAlertAdmin, `{"interval_seconds":600,"enabled":true,"alert_on_finding":false}`, http.StatusOK)
	updateDataAlertSchedule(t, api, "hw", retention, dataAlertAdmin, `{"interval_seconds":600,"enabled":false}`, http.StatusOK)
	evaluate("compute")
	for rule, reason := range map[string]string{replicationAlert: "aligned", lifecycleAlert: "monitoring_ended", retentionAlert: "monitoring_ended"} {
		resolved := list("compute", rule, "resolved")
		if len(resolved) != 1 || resolved[0].ResolutionReason != reason {
			t.Fatalf("resolution for %s: %+v", rule, resolved)
		}
	}
	assertDataAlertNotifications(t, db)
	execFreshness(t, db, `UPDATE cmp_bucket_replication SET state='transitioning',observed_at=now() WHERE external_id LIKE 'safe-cos@%'`)
	evaluate("compute")
	reopened := list("compute", replicationAlert, "active")
	if len(reopened) != 1 || reopened[0].ID == opened[0].ID {
		t.Fatalf("replication recurrence did not produce a new alert: %+v", reopened)
	}
}

func seedBucketDataAlerts(t *testing.T, db *sql.DB) {
	t.Helper()
	seedBucketAlertEvidence(t, db)
	execFreshness(t, db, `UPDATE cmp_inventory_schedules SET enabled=false;
		INSERT INTO cmp_principals(tenant_id,principal_id,kind,issuer,subject)
			VALUES ('lab','data-alert-admin','service','fixture','bucket-data-alerts');
		INSERT INTO cmp_memberships(tenant_id,project_id,principal_id,role) VALUES ('lab','compute','data-alert-admin','admin');
		INSERT INTO cmp_bucket_replication(scope_id,external_id,credential_revision,location,state,refresh_started_at,observed_at)
			SELECT scope_id,external_id,1,object_bucket->>'location','inactive',now(),now() FROM cmp_inventory_objects WHERE object_bucket IS NOT NULL;
		INSERT INTO cmp_bucket_lifecycle(scope_id,external_id,credential_revision,location,state,refresh_started_at,observed_at)
			SELECT scope_id,external_id,1,object_bucket->>'location',
				'{"status":"active","enabled_rules":1,"current_expiration_rules":0,"previous_expiration_rules":1}',now(),now()
			FROM cmp_inventory_objects WHERE object_bucket IS NOT NULL;
		INSERT INTO cmp_bucket_retention(scope_id,external_id,credential_revision,location,state,refresh_started_at,observed_at)
			SELECT scope_id,external_id,1,object_bucket->>'location','{"state":"bucket_in_progress","period":5,"unit":"days"}',now(),now()
			FROM cmp_inventory_objects WHERE object_bucket IS NOT NULL`)
	digest := sha256.Sum256([]byte(dataAlertAdmin))
	execFreshness(t, db, `INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,'lab','data-alert-admin',now()+interval '10 minutes')`, digest[:])
}

func dataAlertSchedulesPath(account string) string {
	return "/v1/tenants/lab/projects/compute/cloud-accounts/" + account + "/inventory-schedules"
}

func createDataAlertSchedule(t *testing.T, api http.Handler, account, kind string, optIn bool) controller.Schedule {
	t.Helper()
	input := fmt.Sprintf(`{"region":"global","kind":%q,"interval_seconds":600,"enabled":true`, kind)
	if optIn {
		input += `,"alert_on_finding":true`
	}
	item := decodeSchedule(t, scheduleResponse(t, api, http.MethodPost, dataAlertSchedulesPath(account), dataAlertAdmin, "", input+"}", http.StatusCreated))
	if item.AlertOnFinding != optIn {
		t.Fatalf("opt-in not persisted: %+v", item)
	}
	return item
}

func updateDataAlertSchedule(t *testing.T, api http.Handler, account string, item controller.Schedule, token, input string, status int) *httptest.ResponseRecorder {
	t.Helper()
	return scheduleResponse(t, api, http.MethodPatch, dataAlertSchedulesPath(account)+"/"+item.ID, token, fmt.Sprintf(`"%d"`, item.Revision), input, status)
}

func verifyDataAlertScheduleUpdates(t *testing.T, api http.Handler, replication controller.Schedule) {
	t.Helper()
	const optIn = `{"interval_seconds":600,"enabled":true,"alert_on_finding":true}`
	scheduleResponse(t, api, http.MethodPost, dataAlertSchedulesPath("tc"), dataAlertAdmin, "",
		`{"region":"global","kind":"object-bucket","interval_seconds":600,"enabled":true,"alert_on_finding":true}`, http.StatusBadRequest)
	updateDataAlertSchedule(t, api, "tc", replication, freshnessToken, optIn, http.StatusForbidden)
	item := decodeSchedule(t, updateDataAlertSchedule(t, api, "tc", replication, dataAlertAdmin, optIn, http.StatusOK))
	updateDataAlertSchedule(t, api, "tc", replication, dataAlertAdmin, optIn, http.StatusPreconditionFailed)
	updated := decodeSchedule(t, updateDataAlertSchedule(t, api, "tc", item, dataAlertAdmin, `{"interval_seconds":1200,"enabled":true}`, http.StatusOK))
	if !item.AlertOnFinding || item.Revision != replication.Revision+1 || !updated.AlertOnFinding || updated.Revision != item.Revision+1 {
		t.Fatalf("legacy schedule update did not preserve opt-in: %+v %+v", item, updated)
	}
}

func assertBucketDataAlertCLI(t *testing.T, api http.Handler) {
	t.Helper()
	server := httptest.NewTLSServer(api)
	t.Cleanup(server.Close)
	var output bytes.Buffer
	err := commands.RunAlertsClient(t.Context(), []string{"list", "lab", "compute", "--rule", retentionAlert}, server.URL, freshnessToken, &output, server.Client().Transport)
	var page alerts.Page
	if err != nil || json.Unmarshal(output.Bytes(), &page) != nil {
		t.Fatalf("bucket data alert CLI failed: %v %s", err, &output)
	}
	assertBucketAlertAccounts(t, page.Items, "hw")
}

func assertDataAlertNotifications(t *testing.T, db *sql.DB) {
	t.Helper()
	var opened, resolved, toggles int
	err := db.QueryRowContext(t.Context(), `SELECT
		count(*) FILTER(WHERE event_type='project.alert.opened'),
		count(*) FILTER(WHERE event_type='project.alert.resolved'),
		(SELECT count(*) FROM cmp_project_audit WHERE (tenant_id,project_id)=('lab','compute')
		 AND action IN ('inventory-schedule-alert-enable','inventory-schedule-alert-disable'))
		FROM cmp_operation_event_outbox WHERE sink_id='bucket-owner' AND convert_from(body,'UTF8')::jsonb->>'rule' IN ($1,$2,$3)`,
		replicationAlert, lifecycleAlert, retentionAlert).Scan(&opened, &resolved, &toggles)
	if err != nil || opened != 3 || resolved != 3 || toggles != 4 {
		t.Fatalf("alert notifications and audit: opened=%d resolved=%d toggles=%d err=%v", opened, resolved, toggles, err)
	}
}
