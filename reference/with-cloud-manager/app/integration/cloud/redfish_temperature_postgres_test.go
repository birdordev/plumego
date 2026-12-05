package cloudtest

import (
	"bytes"
	"encoding/csv"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/inventory"
)

func TestAcceptanceRedfishTemperatureAlerts(t *testing.T) {
	const rule = alerts.BareMetalTemperatureHealthRule
	db, api := prepareFreshnessReport(t)
	execFreshness(t, db, `INSERT INTO cmp_cloud_accounts (tenant_id,account_id,project_id,provider,remote_identity,credential_ref,mode)
		VALUES ('lab','rack','compute','redfish',$1,'private/rack-chassis','read_only')`, "redfish:"+powerBMC+":lab")
	execFreshness(t, db, `INSERT INTO cmp_cloud_account_grants (tenant_id,account_id,project_id) VALUES ('lab','rack','shared');
		INSERT INTO cmp_inventory_schedules (tenant_id,account_id,region,kind,interval_seconds)
		VALUES ('lab','rack','lab','bare-metal',300)`)
	scan := redfishChassisAlertFixture(t, db, true)
	deliveries := startRedfishAlertReceiver(t, db, privateChassisSerial, rule)
	store := alerts.NewStore(db).WithProjectEvaluation(alertservice.EvaluateProjectAlerts)
	evaluate := func(project string) {
		t.Helper()
		dueHardwareAlert(t, db, project)
		if worked, err := store.EvaluateNext(t.Context()); !worked || err != nil {
			t.Fatalf("evaluate temperature alerts: worked=%t, err=%v", worked, err)
		}
	}
	observe := func(health ...string) {
		t.Helper()
		scan(chassisAlertObservation{temperatures: health}, 1)
		evaluate("compute")
	}
	list := func(project, state string) []alerts.Alert {
		t.Helper()
		response := scheduleResponse(t, api, http.MethodGet, hardwareAlertRoot+project+"/alerts?rule="+rule+"&status="+state,
			freshnessToken, "", "", http.StatusOK)
		var page alerts.Page
		testsupport.DecodeProjectData(t, response, &page)
		if bytes.Contains(response.Body.Bytes(), []byte(privateChassisSerial)) {
			t.Fatal("alert exposed the sensor identifier")
		}
		return page.Items
	}
	active := func(severity string) alerts.Alert {
		t.Helper()
		items := list("compute", "active")
		if len(items) != 1 || items[0].SourceStatus != severity || items[0].AssetID != powerSystem {
			t.Fatalf("want one %s temperature alert, got %+v", severity, items)
		}
		return items[0]
	}

	observe("OK")
	if len(list("compute", "all")) != 0 {
		t.Fatal("a high Celsius reading alone triggered an alert")
	}
	observe("Warning")
	warning := active("warning")
	checkRedfishChassisAlertCLI(t, api, warning)
	evaluate("compute")
	evaluate("shared")
	if active("warning").ID != warning.ID || len(list("shared", "all")) != 0 {
		t.Fatal("repeated evaluation duplicated the alert or a shared project received it")
	}
	observe("Critical")
	critical := active("critical")
	if !hasAlertResolution(list("compute", "resolved"), warning.ID, "severity_changed") {
		t.Fatal("warning did not close when the sensor became critical")
	}
	checkRedfishTemperatureAssets(t, api)
	for _, next := range [][]string{{"Warning", "unclassified"}, {"OK", "unclassified"}, {"OK", ""}, nil} {
		observe(next...)
		if active("critical").ID != critical.ID {
			t.Fatalf("the alert changed despite incomplete evidence: %v", next)
		}
	}
	scan(chassisAlertObservation{temperatures: []string{"OK"}, shared: true}, 1)
	evaluate("compute")
	if active("critical").ID != critical.ID {
		t.Fatal("a shared chassis allowed premature recovery")
	}
	observe("OK")
	if len(list("compute", "active")) != 0 || !hasAlertResolution(list("compute", "resolved"), critical.ID, "aligned") {
		t.Fatal("complete healthy evidence did not resolve the temperature alert")
	}
	observe("Warning")
	warning = active("warning")
	scan(chassisAlertObservation{temperatures: []string{}}, 1)
	evaluate("compute")
	closed := list("compute", "resolved")
	if len(list("compute", "active")) != 0 || !hasAlertResolution(closed, warning.ID, "monitoring_ended") || len(closed) != 3 {
		t.Fatal("an explicitly empty sensor inventory did not end monitoring")
	}
	verifyRedfishAlertDeliveries(t, db, deliveries, closed, rule)
}

func checkRedfishTemperatureAssets(t *testing.T, api http.Handler) {
	t.Helper()
	const project = hardwareAlertRoot + "compute"
	const filter = "?kind=bare-metal&account=rack"
	list := scheduleResponse(t, api, http.MethodGet, project+"/assets"+filter, freshnessToken, "", "", http.StatusOK)
	var assets inventory.Assets
	testsupport.DecodeProjectData(t, list, &assets)
	if len(assets.Items) != 1 || assets.Items[0].ID != powerSystem || bytes.Contains(list.Body.Bytes(), []byte(privateChassisSerial)) {
		t.Fatal("asset list did not return exactly one redacted Redfish asset")
	}
	if assets.Items[0].BareMetal == nil || assets.Items[0].BareMetal.ChassisHealth == nil {
		t.Fatal("asset list did not publish chassis coverage")
	}
	temperature := assets.Items[0].BareMetal.ChassisHealth.TemperatureSensors
	if temperature == nil || temperature.Critical != 1 || temperature.Measured != 1 || temperature.MaxCelsius == nil || *temperature.MaxCelsius != 87 {
		t.Fatalf("unexpected published temperature: %+v", temperature)
	}
	history := scheduleResponse(t, api, http.MethodGet, project+"/assets/changes"+filter, freshnessToken, "", "", http.StatusOK)
	var changes inventory.Changes
	testsupport.DecodeProjectData(t, history, &changes)
	if !slices.ContainsFunc(changes.Items, func(change inventory.Change) bool {
		before, after := change.PreviousBareMetal, change.BareMetal
		return before != nil && before.ChassisHealth != nil && before.ChassisHealth.TemperatureSensors != nil &&
			before.ChassisHealth.TemperatureSensors.Warning == 1 && after != nil && after.ChassisHealth != nil &&
			after.ChassisHealth.TemperatureSensors != nil && after.ChassisHealth.TemperatureSensors.Critical == 1
	}) || bytes.Contains(history.Body.Bytes(), []byte(privateChassisSerial)) {
		t.Fatal("temperature transition was absent from redacted asset history")
	}
	for _, route := range []string{"/assets/export", "/assets/export-large"} {
		response := scheduleResponse(t, api, http.MethodGet, project+route+filter+"&include_chassis_temperature=true", freshnessToken, "", "", http.StatusOK)
		checkRedfishTemperatureCSV(t, response.Body.String())
		response = scheduleResponse(t, api, http.MethodGet, project+route+filter+"&include_chassis_health=true", freshnessToken, "", "", http.StatusOK)
		if strings.Contains(response.Body.String(), "temperature_count") {
			t.Fatal("existing chassis CSV options emitted new temperature columns")
		}
		scheduleResponse(t, api, http.MethodGet, project+route+"?kind=instance&include_chassis_temperature=true",
			freshnessToken, "", "", http.StatusBadRequest)
	}
	server := httptest.NewTLSServer(api)
	defer server.Close()
	var output bytes.Buffer
	args := []string{"export", "lab", "compute", "--kind", "bare-metal", "--include-chassis-temperature"}
	if err := commands.RunAssetsClient(t.Context(), args, server.URL, freshnessToken, &output, server.Client().Transport); err != nil {
		t.Fatal(err)
	}
	checkRedfishTemperatureCSV(t, output.String())
}

func checkRedfishTemperatureCSV(t *testing.T, body string) {
	t.Helper()
	rows, err := csv.NewReader(strings.NewReader(body)).ReadAll()
	if err != nil || len(rows) != 2 || strings.Contains(body, privateChassisSerial) {
		t.Fatalf("expected one redacted CSV record, err=%v", err)
	}
	for name, want := range map[string]string{"temperature_count": "1", "temperature_critical": "1", "temperature_measured": "1", "temperature_max_celsius": "87"} {
		if i := slices.Index(rows[0], name); i < 0 || rows[1][i] != want {
			t.Fatalf("CSV lacks %s=%s", name, want)
		}
	}
}
