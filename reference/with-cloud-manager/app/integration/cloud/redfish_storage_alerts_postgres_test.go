package cloudtest

import (
	"database/sql"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	"with-cloud-manager/app/integration/testsupport"
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/provider/redfish"
)

const redfishStorageAlertRule = "bare_metal_storage_health"

func TestAcceptanceRedfishStorageAlerts(t *testing.T) {
	db, api := prepareFreshnessReport(t)
	execFreshness(t, db, `INSERT INTO cmp_cloud_accounts (tenant_id,account_id,project_id,provider,remote_identity,credential_ref,mode)
		VALUES ('lab','rack','compute','redfish',$1,'private/rack-storage','read_only')`, "redfish:"+powerBMC+":lab")
	execFreshness(t, db, `INSERT INTO cmp_cloud_account_grants (tenant_id,account_id,project_id) VALUES ('lab','rack','shared');
		INSERT INTO cmp_inventory_schedules (tenant_id,account_id,region,kind,interval_seconds)
		VALUES ('lab','rack','lab','bare-metal',300)`)
	observe := redfishStorageAlertFixture(t, db)
	store := alerts.NewStore(db).WithProjectEvaluation(alertservice.EvaluateProjectAlerts)
	received := startRedfishAlertReceiver(t, db, "fixture-private-drive-serial", redfishStorageAlertRule)
	evaluate := func(project string) {
		t.Helper()
		dueHardwareAlert(t, db, project)
		if worked, err := store.EvaluateNext(t.Context()); !worked || err != nil {
			t.Fatalf("evaluate storage alarms: worked=%t error=%v", worked, err)
		}
	}
	list := func(project, state string) []alerts.Alert {
		t.Helper()
		url := hardwareAlertRoot + project + "/alerts?rule=" + redfishStorageAlertRule + "&status=" + state
		var page alerts.Page
		testsupport.DecodeProjectData(t, scheduleResponse(t, api, http.MethodGet, url, freshnessToken, "", "", http.StatusOK), &page)
		return page.Items
	}
	active := func(severity string) alerts.Alert {
		t.Helper()
		items := list("compute", "active")
		if len(items) != 1 || items[0].SourceStatus != severity || items[0].AssetID != powerSystem ||
			items[0].ResourceKind != "bare-metal" || items[0].Account != "rack" {
			t.Fatalf("expected one %s drive alert for the rack server: %+v", severity, items)
		}
		return items[0]
	}
	observe("Warning", "", 1)
	evaluate("compute")
	var count int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_project_alerts
		WHERE (tenant_id,project_id,asset_id,rule)=('lab','compute',$1,$2) AND resolved_at IS NULL`,
		powerSystem, redfishStorageAlertRule).Scan(&count); err != nil || count != 1 {
		t.Fatalf("known drive warning must open an independent alert with incomplete health: count=%d error=%v", count, err)
	}
	warning := active("warning")
	evaluate("shared")
	if len(list("shared", "all")) != 0 {
		t.Fatal("shared cloud account exposed the asset owner's drive alert")
	}
	observe("Critical", "", 1)
	execFreshness(t, db, `ALTER TABLE cmp_operation_event_outbox ADD CONSTRAINT fixture_reject_storage_escalation
		CHECK (event_type<>'project.alert.resolved' OR convert_from(body,'UTF8')::jsonb->>'rule'<>'bare_metal_storage_health') NOT VALID`)
	dueHardwareAlert(t, db, "compute")
	if worked, err := store.EvaluateNext(t.Context()); worked || err == nil || active("warning").ID != warning.ID ||
		len(list("compute", "resolved")) != 0 {
		t.Fatal("notification failure did not roll back the drive severity change")
	}
	execFreshness(t, db, `ALTER TABLE cmp_operation_event_outbox DROP CONSTRAINT fixture_reject_storage_escalation`)
	evaluate("compute")
	critical := active("critical")
	if critical.ID == warning.ID || !hasAlertResolution(list("compute", "resolved"), warning.ID, "severity_changed") {
		t.Fatal("known critical evidence did not replace the warning")
	}
	observe("Warning", "", 1)
	evaluate("compute")
	if active("critical").ID != critical.ID {
		t.Fatal("unknown drive health downgraded the critical alert")
	}
	observe("Warning", "OK", 1)
	evaluate("compute")
	downgraded := active("warning")
	if downgraded.ID == warning.ID || !hasAlertResolution(list("compute", "resolved"), critical.ID, "severity_changed") {
		t.Fatal("complete warning evidence did not open a new warning")
	}

	observe("OK", "", 1)
	evaluate("compute")
	if active("warning").ID != downgraded.ID {
		t.Fatal("partial health cleared a warning")
	}
	observe("OK", "OK", 1)
	execFreshness(t, db, `UPDATE cmp_cloud_accounts SET credential_revision=2 WHERE (tenant_id,account_id)=('lab','rack')`)
	evaluate("compute")
	if active("warning").ID != downgraded.ID {
		t.Fatal("an old credential revision cleared a drive warning")
	}
	observe("OK", "OK", 2)
	evaluate("compute")
	if len(list("compute", "active")) != 0 || !hasAlertResolution(list("compute", "resolved"), downgraded.ID, "aligned") {
		t.Fatal("current healthy drives did not resolve the warning")
	}
	observe("Critical", "OK", 2)
	evaluate("compute")
	current := active("critical")
	observe("Absent", "Absent", 2)
	evaluate("compute")
	if len(list("compute", "active")) != 0 || !hasAlertResolution(list("compute", "resolved"), current.ID, "monitoring_ended") {
		t.Fatal("a confirmed empty drive collection did not end monitoring")
	}
	observe("Critical", "OK", 2)
	evaluate("compute")
	current = active("critical")
	execFreshness(t, db, `UPDATE cmp_inventory_schedules SET enabled=false WHERE (tenant_id,account_id,kind)=('lab','rack','bare-metal')`)
	evaluate("compute")
	if len(list("compute", "active")) != 0 || !hasAlertResolution(list("compute", "resolved"), current.ID, "monitoring_ended") {
		t.Fatal("stopping the inventory plan did not end monitoring")
	}
	closed := list("compute", "resolved")
	if len(closed) != 5 {
		t.Fatalf("预期 5 个物理盘告警周期，实际 %d 个", len(closed))
	}
	verifyRedfishAlertDeliveries(t, db, received, closed, redfishStorageAlertRule)
}

func redfishStorageAlertFixture(t *testing.T, db *sql.DB) func(string, string, int64) {
	t.Helper()
	const storage = powerSystemPath + "/Storage"
	const subsystem = storage + "/controller"
	const first = subsystem + "/Drives/first"
	const second = subsystem + "/Drives/second"
	var health atomic.Pointer[[2]string]
	fixture := &redfishPowerFixture{}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != powerSystemPath && r.URL.Path != storage && r.URL.Path != subsystem && r.URL.Path != first && r.URL.Path != second {
			fixture.serve(t, w, r)
			return
		}
		if user, password, ok := r.BasicAuth(); r.Method != http.MethodGet || !ok || user != "reader" || password != "fake-password" {
			t.Error("unexpected Redfish storage health request")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case powerSystemPath:
			fixture.respond(t, w, map[string]any{"@odata.id": powerSystemPath, "UUID": powerSystem, "Name": "Storage server",
				"PowerState": "Off", "SystemType": "Physical", "Status": map[string]string{"HealthRollup": "OK"},
				"Storage": map[string]string{"@odata.id": storage}})
		case storage:
			fixture.respond(t, w, map[string]any{"@odata.id": storage, "@odata.type": "#StorageCollection.StorageCollection",
				"Members@odata.count": 1, "Members": []map[string]string{{"@odata.id": subsystem}}})
		case subsystem:
			fixture.respond(t, w, map[string]any{"@odata.id": subsystem, "@odata.type": "#Storage.v1_23_0.Storage",
				"Drives": []map[string]string{{"@odata.id": first}, {"@odata.id": second}}})
		default:
			item := 0
			if r.URL.Path == second {
				item = 1
			}
			status := map[string]string{"State": "Enabled"}
			if value := health.Load()[item]; value == "Absent" {
				status["State"] = value
			} else if value != "" {
				status["Health"] = value
			}
			fixture.respond(t, w, map[string]any{"@odata.id": r.URL.Path, "@odata.type": "#Drive.v1_22_0.Drive",
				"CapacityBytes": 1024, "SerialNumber": "fixture-private-drive-serial", "Status": status})
		}
	}))
	t.Cleanup(server.Close)
	path := filepath.Join(t.TempDir(), "redfish.json")
	return func(firstHealth, secondHealth string, revision int64) {
		t.Helper()
		health.Store(&[2]string{firstHealth, secondHealth})
		saveWorkloadProfile(t, path, cloud.RedfishProfile{Ref: "private/rack-storage", CredentialRevision: revision, Config: redfish.Config{
			Endpoint: server.URL, Site: "lab", UUID: powerBMC, User: "reader", Password: "fake-password", InventoryStorage: true,
			CAPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})),
		}})
		if err := cloud.RunRedfish(t.Context(), db, []string{"scan-redfish", "lab", "rack", "lab", "bare-metal"}, path, nil); err != nil {
			t.Fatal(err)
		}
	}
}
