package cloudtest

import (
	"bytes"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/internal/alerts"
)

const powerAlertRule = "instance_power_drift"
const powerAlertBase = "/v1/tenants/lab/projects/compute/alerts"

func TestAcceptanceInstancePowerDriftAlerts(t *testing.T) {
	db, handler := prepareFreshnessReport(t)
	seedPowerDrift(t, db)
	execFreshness(t, db, `INSERT INTO cmp_operation_event_sinks (sink_id,tenant_id,project_id,endpoint_hash,include_alerts) VALUES
		('power-owner','lab','compute',decode(repeat('41',32),'hex'),true),
		('power-shared','lab','shared',decode(repeat('42',32),'hex'),true),
		('power-optout','lab','compute',decode(repeat('43',32),'hex'),false)`)
	evaluator := alerts.NewStore(db).WithProjectEvaluation(alertservice.EvaluateProjectAlerts)
	duePowerAlerts(t, db, "compute")
	rejectPowerEvent(t, db, "project.alert.opened")
	if _, err := evaluator.EvaluateNext(t.Context()); err == nil {
		t.Fatal("opened notification failure did not roll back")
	}
	readPowerAlerts(t, handler, powerAlertBase, "all", 0)
	expectPowerAlertEvents(t, db, 0, 0, 0, 0)
	execFreshness(t, db, "ALTER TABLE cmp_operation_event_outbox DROP CONSTRAINT fixture_power_notification")

	runConcurrentProjectEvaluators(t, evaluator)
	opened := readPowerAlerts(t, handler, powerAlertBase, "active", 4)
	if len(opened) != 4 {
		t.Fatalf("duplicate subject alerts: %+v", opened)
	}
	expectPowerAlertEvents(t, db, 4, 0, 0, 4)
	current := opened["tc/shared-id"]
	if current.ID == "" || current.Status != "open" || current.Revision != 1 {
		t.Fatalf("missing opened alert: %+v", current)
	}
	detail := powerAlertBase + "/" + current.ID
	confirm := detail + "/acknowledgement"
	scheduleResponse(t, handler, http.MethodPost, confirm, freshnessToken, `"1"`, "", http.StatusForbidden)
	execFreshness(t, db, `UPDATE cmp_memberships SET role='admin' WHERE tenant_id='lab' AND principal_id='viewer'`)
	scheduleResponse(t, handler, http.MethodPost, confirm, freshnessToken, `"1"`, "", http.StatusOK)
	scheduleResponse(t, handler, http.MethodPost, confirm, freshnessToken, `"1"`, "", http.StatusPreconditionFailed)
	execFreshness(t, db, `UPDATE cmp_inventory_objects SET observed_at=now()-interval '1 hour' WHERE (external_id,status)=('shared-id','RUNNING');
		UPDATE cmp_inventory_objects SET status='Starting' WHERE status='Stopped';
		UPDATE cmp_cloud_accounts SET mode='suspended' WHERE (tenant_id,account_id)=('lab','hw')`)
	evaluatePowerAlerts(t, db, evaluator, "compute")
	unchanged := readPowerAlerts(t, handler, powerAlertBase, "active", 4)
	if unchanged["tc/shared-id"].ID != current.ID || unchanged["tc/shared-id"].Status != "acknowledged" {
		t.Fatalf("stale or transitioning observation replaced an alert: %+v", unchanged)
	}
	expectPowerAlertEvents(t, db, 4, 0, 0, 5)
	checkPowerAlertClosure(t, db, handler, evaluator, current)
	checkPowerAlertClient(t, handler, detail)
}

func duePowerAlerts(t *testing.T, db *sql.DB, project string) {
	t.Helper()
	execFreshness(t, db, `UPDATE cmp_project_alert_checks SET next_at=statement_timestamp() +
		CASE WHEN (tenant_id,project_id)=('lab',$1) THEN interval '-1 second' ELSE interval '1 hour' END`, project)
}

func evaluatePowerAlerts(t *testing.T, db *sql.DB, evaluator alerts.Store, project string) {
	t.Helper()
	duePowerAlerts(t, db, project)
	if worked, err := evaluator.EvaluateNext(t.Context()); err != nil || !worked {
		t.Fatalf("expected one project alert evaluation: worked=%t err=%v", worked, err)
	}
}

func rejectPowerEvent(t *testing.T, db *sql.DB, event string) {
	t.Helper()
	query := map[string]string{
		"project.alert.opened":   "event_type<>'project.alert.opened'",
		"project.alert.resolved": "event_type<>'project.alert.resolved'",
	}[event]
	if query == "" {
		t.Fatal("unknown alert test event")
	}
	execFreshness(t, db, `ALTER TABLE cmp_operation_event_outbox ADD CONSTRAINT fixture_power_notification
		CHECK (`+query+` OR convert_from(body,'UTF8')::jsonb->>'rule'<>'instance_power_drift') NOT VALID`)
}

func checkPowerAlertClosure(t *testing.T, db *sql.DB, handler http.Handler, evaluator alerts.Store, initial alerts.Alert) {
	t.Helper()
	execFreshness(t, db, `UPDATE cmp_inventory_objects SET status='STOPPED',observed_at=now(),power_observation_source='operation_readback'
		WHERE (external_id,status)=('shared-id','RUNNING');
		UPDATE cmp_inventory_objects SET removed_at=now() WHERE status='Starting';
		UPDATE cmp_instance_desired_power SET state='unset' WHERE scope_id IN
			(SELECT scope_id FROM cmp_inventory_scopes WHERE (tenant_id,account_id,kind)=('lab','hw','instance'))`)
	transfer := `{"account":"tc","region":"ap-test","kind":"instance","asset_id":"second","target_project":"shared"}`
	scheduleResponse(t, handler, http.MethodPatch, "/v1/tenants/lab/projects/compute/assets/ownership", freshnessToken, `"1"`, transfer, http.StatusOK)
	duePowerAlerts(t, db, "compute")
	rejectPowerEvent(t, db, "project.alert.resolved")
	if _, err := evaluator.EvaluateNext(t.Context()); err == nil {
		t.Fatal("resolved notification failure did not roll back")
	}
	readPowerAlerts(t, handler, powerAlertBase, "active", 4)
	expectPowerAlertEvents(t, db, 4, 0, 0, 5)
	execFreshness(t, db, "ALTER TABLE cmp_operation_event_outbox DROP CONSTRAINT fixture_power_notification")
	runConcurrentProjectEvaluators(t, evaluator)
	closed := readPowerAlerts(t, handler, powerAlertBase, "resolved", 4)
	if got := closed["tc/shared-id"]; got.ID != initial.ID || got.Revision != 3 || got.ResolutionReason != "aligned" {
		t.Fatalf("fresh confirmation did not close the original alert: %+v", got)
	}
	for _, key := range []string{"tc/second", "ali/shared-id", "hw/shared-id"} {
		if got := closed[key]; got.ResolutionReason != "monitoring_ended" || got.Revision != 2 {
			t.Fatalf("ended monitoring was treated as a recovery: %+v", got)
		}
	}
	evaluatePowerAlerts(t, db, evaluator, "shared")
	readPowerAlerts(t, handler, strings.Replace(powerAlertBase, "/compute/", "/shared/", 1), "all", 0)
	evaluatePowerAlerts(t, db, evaluator, "compute")
	readPowerAlerts(t, handler, powerAlertBase, "active", 0)
	execFreshness(t, db, `UPDATE cmp_inventory_objects SET status='RUNNING',observed_at=now() WHERE (external_id,status)=('shared-id','STOPPED')`)
	evaluatePowerAlerts(t, db, evaluator, "compute")
	reopened := readPowerAlerts(t, handler, powerAlertBase, "active", 1)["tc/shared-id"]
	if reopened.ID == initial.ID || reopened.Revision != 1 {
		t.Fatalf("recurrent drift did not create a new alert: %+v", reopened)
	}
	expectPowerAlertEvents(t, db, 5, 1, 3, 10)
}

func expectPowerAlertEvents(t *testing.T, db *sql.DB, opened, aligned, ended, audit int) {
	t.Helper()
	var gotOpened, gotAligned, gotEnded, violations, gotAudit int
	err := db.QueryRowContext(t.Context(), `WITH events AS (
		SELECT sink_id,event_type,convert_from(body,'UTF8')::jsonb AS event FROM cmp_operation_event_outbox
	) SELECT count(*) FILTER (WHERE event_type='project.alert.opened' AND NOT (event ? 'resolution_reason')),
		count(*) FILTER (WHERE event_type='project.alert.resolved' AND event->>'resolution_reason'='aligned'),
		count(*) FILTER (WHERE event_type='project.alert.resolved' AND event->>'resolution_reason'='monitoring_ended'),
		count(*) FILTER (WHERE sink_id<>'power-owner' OR NOT (event ? 'asset_id')),
		(SELECT count(*) FROM cmp_project_audit WHERE category='alert' AND outcome=$1)
		FROM events WHERE event->>'rule'=$1`, powerAlertRule).Scan(&gotOpened, &gotAligned, &gotEnded, &violations, &gotAudit)
	if err != nil || gotOpened != opened || gotAligned != aligned || gotEnded != ended || violations != 0 || gotAudit != audit {
		t.Fatalf("alert events opened=%d aligned=%d ended=%d visibility=%d audit=%d: %v", gotOpened, gotAligned, gotEnded, violations, gotAudit, err)
	}
}

func readPowerAlerts(t *testing.T, handler http.Handler, base, status string, count int) map[string]alerts.Alert {
	t.Helper()
	response := freshnessRequest(t, handler, base+"?rule="+powerAlertRule+"&status="+status, freshnessToken)
	requireFreshnessStatus(t, response, http.StatusOK)
	var page alerts.Page
	testsupport.DecodeProjectData(t, response, &page)
	if len(page.Items) != count || strings.Contains(response.Body.String(), "fixture/private") {
		t.Fatalf("unexpected alerts: %+v", page)
	}
	items := make(map[string]alerts.Alert, count)
	for _, item := range page.Items {
		if item.AssetID == "" || item.Rule != powerAlertRule || item.SourceStatus != "drifted" {
			t.Fatalf("unexpected power alert: %+v", item)
		}
		items[item.Account+"/"+item.AssetID] = item
	}
	return items
}

func checkPowerAlertClient(t *testing.T, handler http.Handler, detail string) {
	t.Helper()
	foreign := strings.Replace(detail, "/lab/", "/foreign/", 1)
	requireFreshnessStatus(t, freshnessRequest(t, handler, foreign, freshnessToken), http.StatusForbidden)
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	var output bytes.Buffer
	args := []string{"get", "lab", "compute", strings.TrimPrefix(detail, powerAlertBase+"/")}
	err := commands.RunAlertsClient(t.Context(), args, server.URL, freshnessToken, &output, server.Client().Transport)
	if err != nil || !strings.Contains(output.String(), `"resolution_reason":"aligned"`) {
		t.Fatalf("power alert CLI: %v %s", err, output.String())
	}
}
