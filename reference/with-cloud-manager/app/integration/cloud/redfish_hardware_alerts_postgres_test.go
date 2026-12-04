package cloudtest

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/provider/redfish"
)

const hardwareAlertRule = "bare_metal_health"
const hardwareAlertRoot = "/v1/tenants/lab/projects/"

func TestAcceptanceRedfishHardwareAlerts(t *testing.T) {
	db, api := prepareFreshnessReport(t)
	execFreshness(t, db, `INSERT INTO cmp_cloud_accounts (tenant_id,account_id,project_id,provider,remote_identity,credential_ref,mode)
		VALUES ('lab','rack','compute','redfish',$1,'private/rack-alert','read_only')`, "redfish:"+powerBMC+":lab")
	execFreshness(t, db, `UPDATE cmp_memberships SET role='admin' WHERE tenant_id='lab' AND principal_id='viewer';
		INSERT INTO cmp_cloud_account_grants (tenant_id,account_id,project_id) VALUES ('lab','rack','shared');
		INSERT INTO cmp_inventory_schedules (tenant_id,account_id,region,kind,interval_seconds)
		VALUES ('lab','rack','lab','bare-metal',300);
		INSERT INTO cmp_operation_event_sinks (sink_id,tenant_id,project_id,endpoint_hash,include_alerts) VALUES
			('rack-owner','lab','compute',decode(repeat('31',32),'hex'),true),
			('rack-shared','lab','shared',decode(repeat('32',32),'hex'),true),
			('rack-optout','lab','compute',decode(repeat('33',32),'hex'),false)`)
	observe := redfishHardwareAlertFixture(t, db)
	evaluator := alerts.NewStore(db).WithProjectEvaluation(alertservice.EvaluateProjectAlerts)
	evaluate := func(project string) {
		t.Helper()
		dueHardwareAlert(t, db, project)
		if worked, err := evaluator.EvaluateNext(t.Context()); err != nil || !worked {
			t.Fatalf("evaluate hardware alarms: worked=%t error=%v", worked, err)
		}
	}
	list := func(project, state string) []alerts.Alert {
		t.Helper()
		var page alerts.Page
		res := scheduleResponse(t, api, http.MethodGet, hardwareAlertRoot+project+"/alerts?rule="+hardwareAlertRule+"&status="+state,
			freshnessToken, "", "", http.StatusOK)
		testsupport.DecodeProjectData(t, res, &page)
		if strings.Contains(res.Body.String(), "private/rack-alert") || res.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("hardware alarm response disclosed private data or permitted caching")
		}
		return page.Items
	}
	active := func(project, severity string) alerts.Alert {
		t.Helper()
		items := list(project, "active")
		if len(items) != 1 || items[0].AssetID != powerSystem || items[0].SourceStatus != severity ||
			items[0].ResourceKind != "bare-metal" || items[0].Account != "rack" || items[0].Region != "lab" {
			t.Fatalf("unexpected active alerts for %s: %+v", project, items)
		}
		return items[0]
	}

	observe("Warning", 1)
	// 只处理盘点完整提交后的证据。
	execFreshness(t, db, `UPDATE cmp_bare_metal_scan_proofs SET completed_at=NULL WHERE scope_id IN
		(SELECT scope_id FROM cmp_inventory_scopes WHERE tenant_id='lab' AND account_id='rack')`)
	evaluate("compute")
	if got := list("compute", "all"); len(got) != 0 {
		t.Fatalf("incomplete scan opened a hardware alert: %+v", got)
	}
	observe("Warning", 1)
	execFreshness(t, db, `ALTER TABLE cmp_operation_event_outbox ADD CONSTRAINT fixture_reject_hardware_alert
		CHECK (convert_from(body,'UTF8')::jsonb->>'rule'<>'bare_metal_health') NOT VALID`)
	dueHardwareAlert(t, db, "compute")
	if worked, err := evaluator.EvaluateNext(t.Context()); err == nil || worked || len(list("compute", "all")) != 0 {
		t.Fatal("notification error did not roll back alert opening")
	}
	execFreshness(t, db, `ALTER TABLE cmp_operation_event_outbox DROP CONSTRAINT fixture_reject_hardware_alert`)
	runConcurrentProjectEvaluators(t, evaluator)
	warning := active("compute", "warning")
	scheduleResponse(t, api, http.MethodPost, hardwareAlertRoot+"compute/alerts/"+warning.ID+"/acknowledgement", freshnessToken, `"1"`, "", http.StatusOK)
	evaluate("shared")
	if got := list("shared", "all"); len(got) != 0 {
		t.Fatalf("a shared account exposed the owner's alert: %+v", got)
	}
	foreign := strings.Replace(hardwareAlertRoot+"compute/alerts?rule="+hardwareAlertRule, "/lab/", "/foreign/", 1)
	scheduleResponse(t, api, http.MethodGet, foreign, freshnessToken, "", "", http.StatusForbidden)

	observe("Critical", 1)
	execFreshness(t, db, `ALTER TABLE cmp_operation_event_outbox ADD CONSTRAINT fixture_reject_hardware_alert
		CHECK (event_type<>'project.alert.resolved' OR convert_from(body,'UTF8')::jsonb->>'rule'<>'bare_metal_health') NOT VALID`)
	dueHardwareAlert(t, db, "compute")
	if worked, err := evaluator.EvaluateNext(t.Context()); err == nil || worked || active("compute", "warning").ID != warning.ID ||
		len(list("compute", "resolved")) != 0 {
		t.Fatal("notification error did not roll back the severity change")
	}
	execFreshness(t, db, `ALTER TABLE cmp_operation_event_outbox DROP CONSTRAINT fixture_reject_hardware_alert`)
	evaluate("compute")
	critical := active("compute", "critical")
	if critical.ID == warning.ID || critical.Status != "open" {
		t.Fatalf("severity change inherited the previous acknowledgement: %+v", critical)
	}
	if closed := list("compute", "resolved"); len(closed) != 1 || closed[0].ID != warning.ID || closed[0].ResolutionReason != "severity_changed" {
		t.Fatalf("old severity was not closed: %+v", closed)
	}
	observe("", 1)
	evaluate("compute")
	if active("compute", "critical").ID != critical.ID {
		t.Fatal("unsupported hardware health erased an active incident")
	}
	observe("OK", 1)
	execFreshness(t, db, `UPDATE cmp_inventory_schedules SET scheduled_at=clock_timestamp()
		WHERE (tenant_id,account_id,kind)=('lab','rack','bare-metal')`)
	evaluate("compute")
	if active("compute", "critical").ID != critical.ID {
		t.Fatal("health from before plan reactivation resolved the incident")
	}
	observe("OK", 1)
	execFreshness(t, db, `UPDATE cmp_cloud_accounts SET credential_revision=2 WHERE (tenant_id,account_id)=('lab','rack')`)
	evaluate("compute")
	if active("compute", "critical").ID != critical.ID {
		t.Fatal("old credentials resolved the incident")
	}
	observe("OK", 2)
	evaluate("compute")
	if current, closed := list("compute", "active"), list("compute", "resolved"); len(current) != 0 || len(closed) != 2 ||
		!hasHardwareAlertResolution(closed, critical.ID, "aligned") {
		t.Fatalf("current OK health did not resolve the alert: %+v %+v", current, closed)
	}
	observe("Critical", 2)
	evaluate("compute")
	beforeTransfer := active("compute", "critical")
	scheduleResponse(t, api, http.MethodPatch, hardwareAlertRoot+"compute/assets/ownership", freshnessToken, `"2"`,
		`{"account":"rack","region":"lab","kind":"bare-metal","asset_id":"`+powerSystem+`","target_project":"shared"}`, http.StatusOK)
	evaluate("compute")
	evaluate("shared")
	afterTransfer := active("shared", "critical")
	if len(list("compute", "active")) != 0 || !hasHardwareAlertResolution(list("compute", "resolved"), beforeTransfer.ID, "monitoring_ended") ||
		afterTransfer.ID == beforeTransfer.ID {
		t.Fatal("hardware alert did not follow the approved asset owner")
	}
	scheduleResponse(t, api, http.MethodGet, hardwareAlertRoot+"compute/alerts/"+afterTransfer.ID, freshnessToken, "", "", http.StatusForbidden)
	checkRedfishHardwareAlertDelivery(t, db, api)
}

func redfishHardwareAlertFixture(t *testing.T, db *sql.DB) func(string, int64) {
	t.Helper()
	var health atomic.Pointer[string]
	rest := &redfishPowerFixture{}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != powerSystemPath {
			rest.serve(t, w, r)
			return
		}
		if user, password, ok := r.BasicAuth(); r.Method != http.MethodGet || !ok || user != "reader" || password != "fake-password" {
			t.Error("unexpected hardware health request")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		rest.respond(t, w, map[string]any{"@odata.id": powerSystemPath, "UUID": powerSystem, "Name": "Test rack server",
			"PowerState": "Off", "SystemType": "Physical", "Status": map[string]string{"HealthRollup": *health.Load()}})
	}))
	t.Cleanup(server.Close)
	path := filepath.Join(t.TempDir(), "redfish.json")
	return func(status string, revision int64) {
		t.Helper()
		health.Store(&status)
		saveWorkloadProfile(t, path, cloud.RedfishProfile{Ref: "private/rack-alert", CredentialRevision: revision, Config: redfish.Config{
			Endpoint: server.URL, Site: "lab", UUID: powerBMC, User: "reader", Password: "fake-password",
			CAPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})),
		}})
		if err := cloud.RunRedfish(t.Context(), db, []string{"scan-redfish", "lab", "rack", "lab", "bare-metal"}, path, nil); err != nil {
			t.Fatal(err)
		}
	}
}

func dueHardwareAlert(t *testing.T, db *sql.DB, project string) {
	t.Helper()
	execFreshness(t, db, `UPDATE cmp_project_alert_checks SET next_at=statement_timestamp() +
		CASE WHEN (tenant_id,project_id)=('lab',$1) THEN interval '-1 second' ELSE interval '1 hour' END`, project)
}

func hasHardwareAlertResolution(items []alerts.Alert, id, reason string) bool {
	for _, item := range items {
		if item.ID == id && item.ResolutionReason == reason {
			return true
		}
	}
	return false
}

func checkRedfishHardwareAlertDelivery(t *testing.T, db *sql.DB, api http.Handler) {
	t.Helper()
	var opened, resolved, invalid, audit int
	err := db.QueryRowContext(t.Context(), `WITH published AS (
		SELECT sink_id,event_type,convert_from(body,'UTF8')::jsonb AS body FROM cmp_operation_event_outbox
	), notices AS (SELECT * FROM published WHERE body->>'rule'='bare_metal_health')
	SELECT count(*) FILTER (WHERE event_type='project.alert.opened'),count(*) FILTER (WHERE event_type='project.alert.resolved'),
		count(*) FILTER (WHERE sink_id<>'rack-'||CASE body->>'project' WHEN 'compute' THEN 'owner' ELSE 'shared' END
			OR body->>'asset_id' IS DISTINCT FROM $1 OR body::text LIKE '%private/rack-alert%'),
		(SELECT count(*) FROM cmp_project_audit WHERE category='alert' AND outcome='bare_metal_health')
	FROM notices`, powerSystem).Scan(&opened, &resolved, &invalid, &audit)
	if err != nil || opened != 4 || resolved != 3 || invalid != 0 || audit != 8 {
		t.Fatalf("hardware alert records opened=%d resolved=%d invalid=%d audit=%d: %v", opened, resolved, invalid, audit, err)
	}
	server := httptest.NewTLSServer(api)
	defer server.Close()
	var output bytes.Buffer
	err = commands.RunAlertsClient(t.Context(), []string{"list", "lab", "shared", "--rule", hardwareAlertRule},
		server.URL, freshnessToken, &output, server.Client().Transport)
	var page alerts.Page
	if err != nil || json.Unmarshal(output.Bytes(), &page) != nil || len(page.Items) != 1 || page.Items[0].AssetID != powerSystem {
		t.Fatalf("hardware alert CLI failed: %s, %v", &output, err)
	}
}
