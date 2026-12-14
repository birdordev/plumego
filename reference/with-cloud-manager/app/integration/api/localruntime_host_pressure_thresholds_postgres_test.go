package apitest

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/dbtest"
)

func TestAcceptanceLinuxHostPressureThresholds(t *testing.T) {
	t.Parallel()
	db := dbtest.Open(t)
	actors := seedDiagnostics(t, db)
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Prepare(); err != nil {
		t.Fatal(err)
	}
	send := diagnosticSender(t, api, actors)
	const project = "/v1/tenants/tenant/projects/project"
	const rules = diagnosticsSite + "/host-threshold-rules"
	const host = "linux-host:site"
	const family = "linux_host_pressure_threshold"
	const cpu = "pressure_cpu_some_10s"
	const memory = "pressure_memory_full_60s"
	const ioWait = "pressure_io_full_300s"
	const high = `{"pressure":{
		"cpu":{"some":{"ten_second_bps":1234,"sixty_second_bps":0,"three_hundred_second_bps":0}},
		"memory":{"full":{"ten_second_bps":0,"sixty_second_bps":1234,"three_hundred_second_bps":0}},
		"io":{"full":{"ten_second_bps":0,"sixty_second_bps":0,"three_hundred_second_bps":1234}}
	}}`
	const zero = `{"pressure":{
		"cpu":{"some":{"ten_second_bps":0,"sixty_second_bps":0,"three_hundred_second_bps":0}},
		"memory":{"full":{"ten_second_bps":0,"sixty_second_bps":0,"three_hundred_second_bps":0}},
		"io":{"full":{"ten_second_bps":0,"sixty_second_bps":0,"three_hundred_second_bps":0}}
	}}`
	send("POST", diagnosticsConnectorList, "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	initialHostDetails := high
	if path := os.Getenv("CMP_TEST_LINUX_HOST_PRESSURE_INPUT"); path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		initialHostDetails = string(raw)
	}
	body, err := json.Marshal(localruntime.Report{Sequence: 1, Resources: &[]localruntime.Resource{{
		ID: host, Kind: "linux-host", Name: "site", State: "running",
		Host:        decodePressureFixture(t, initialHostDetails),
		Utilization: &localruntime.Utilization{Source: "linux-proc", MeasuredAt: time.Now().UTC(), WindowMS: 1000, CPUMilli: 10},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	send("PUT", diagnosticsSite+"/observation", "agent", string(body), 200, nil)
	input := func(revision, threshold int, enabled bool) string {
		return fmt.Sprintf(`{"resource":%q,"after":%d,"enabled":%t,"window_minutes":2,"threshold":%d}`,
			host, revision, enabled, threshold)
	}
	send("PUT", rules+"/"+cpu, "viewer", input(0, 1234, true), 403, nil)
	send("PUT", rules+"/pressure_cpu_full_10s", "admin", input(0, 1234, true), 400, nil)
	send("PUT", rules+"/pressure_io_full_5s", "admin", input(0, 1234, true), 400, nil)
	send("PUT", rules+"/"+cpu, "admin", input(0, 10001, true), 400, nil)
	for _, metric := range []string{cpu, memory, ioWait} {
		var rule localruntime.HostThresholdRule
		send("PUT", rules+"/"+metric, "admin", input(0, 1234, true), 200, &rule)
		if rule.Metric != metric || rule.Resource != host || rule.Revision != 1 || rule.Threshold != 1234 {
			t.Fatalf("unexpected saved threshold: %+v", rule)
		}
	}
	send("PUT", rules+"/"+cpu, "admin", input(0, 1234, true), 409, nil)
	var list struct {
		Items []localruntime.HostThresholdRule
	}
	send("GET", rules+"/pressure", "viewer", "", 200, &list)
	if len(list.Items) != 3 {
		t.Fatalf("missing pressure rules: %+v", list.Items)
	}
	send("GET", rules+"/details", "viewer", "", 200, &list)
	if len(list.Items) != 0 {
		t.Fatal("pressure rules appeared in the previous list")
	}
	send("GET", strings.Replace(rules, "/projects/project/", "/projects/restricted/", 1)+"/pressure", "viewer", "", 403, nil)
	var catalog struct {
		Items []struct {
			PressureConfigured int `json:"pressure_configured"`
			PressureEnabled    int `json:"pressure_enabled"`
			DetailConfigured   int `json:"detail_configured"`
		}
	}
	send("GET", project+"/alert-rule-sources/linux-hosts", "admin", "", 200, &catalog)
	if len(catalog.Items) != 1 || catalog.Items[0].PressureConfigured != 3 || catalog.Items[0].PressureEnabled != 3 ||
		catalog.Items[0].DetailConfigured != 0 {
		t.Fatalf("wrong catalog: %+v", catalog.Items)
	}
	seed := func(resource, earlier, later string) {
		t.Helper()
		diagnosticExec(t, db, `DELETE FROM cmp_local_host_samples WHERE connector_id='site'`)
		diagnosticExec(t, db, `INSERT INTO cmp_local_host_samples
			(tenant_id,project_id,connector_id,resource_id,minute,measured_at,cpu_milli,memory_bytes,details)
			SELECT 'tenant','project','site',$1,m,m,0,0,details
			FROM (VALUES (2,$2::jsonb),(1,$3::jsonb)) s(age,details)
			CROSS JOIN LATERAL (SELECT date_trunc('minute',statement_timestamp())-age*interval '1 minute' AS m) clock`,
			resource, earlier, later)
	}
	send("PUT", project+"/alert-notification-groups/psi-on-call", "admin",
		`{"after":0,"enabled":true,"rules":["linux_host_pressure_threshold"]}`, 200, nil)
	diagnosticExec(t, db, `INSERT INTO cmp_operation_event_sinks (sink_id,tenant_id,project_id,endpoint_hash,include_alerts,alert_group_id)
		VALUES ('psi-test','tenant','project',decode(repeat('3221',16),'hex'),true,'psi-on-call')`)
	check := func(open, aligned, ended int) {
		t.Helper()
		var page alerts.Page
		send("GET", project+"/alerts?status=all&rule="+family, "viewer", "", 200, &page)
		count := map[string]int{}
		for _, alert := range page.Items {
			if alert.SubjectID != "site/"+host+"/"+alert.SourceStatus {
				t.Fatalf("wrong PSI alert identity: %+v", alert)
			}
			if alert.Status == "open" {
				count["open"]++
			} else {
				count[alert.ResolutionReason]++
			}
		}
		if count["open"] != open || count["aligned"] != aligned || count["monitoring_ended"] != ended ||
			len(page.Items) != open+aligned+ended {
			t.Fatalf("unexpected alerts: %v, want %d open %d recovered %d ended", count, open, aligned, ended)
		}
	}
	evaluate := func(open, aligned, ended int) {
		t.Helper()
		if err := dbutil.WithTransaction(t.Context(), db, nil, func(tx *sql.Tx) error {
			return alertservice.EvaluateProjectAlerts(t.Context(), tx, "tenant", "project")
		}); err != nil {
			t.Fatal(err)
		}
		check(open, aligned, ended)
	}
	seed(host, high, "{}")
	evaluate(0, 0, 0)
	seed(host, high, high)
	evaluate(3, 0, 0)
	evaluate(3, 0, 0)
	var timeline localruntime.DiagnosticTimelinePage
	send("GET", diagnosticsRoute+"?source=alert", "viewer", "", 200, &timeline)
	if !diagnosticContains(timeline, "alert", "opened", "") || !strings.Contains(workspaceJSON(t, timeline), family) {
		t.Fatalf("PSI alerts missing from the diagnostic timeline: %+v", timeline.Items)
	}
	seed(host, zero, "{}")
	evaluate(3, 0, 0)
	seed(host, zero, zero)
	if path := os.Getenv("CMP_TEST_LEGACY_HOST_THRESHOLD_SQL"); path != "" {
		old, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		diagnosticExec(t, db, string(old), "tenant", "project")
		check(3, 0, 0)
	}
	evaluate(0, 3, 0)
	seed(host, high, high)
	evaluate(3, 3, 0)
	send("PUT", rules+"/"+cpu, "admin", input(1, 1234, false), 200, nil)
	evaluate(2, 3, 1)
	seed("linux-host:replacement", high, high)
	evaluate(0, 3, 3)
	var opened, resolved int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FILTER (WHERE event_type='project.alert.opened'),
		count(*) FILTER (WHERE event_type='project.alert.resolved') FROM cmp_operation_event_outbox WHERE sink_id='psi-test'`).
		Scan(&opened, &resolved); err != nil || opened != 6 || resolved != 6 {
		t.Fatalf("unexpected notification ledger: open=%d resolved=%d err=%v", opened, resolved, err)
	}
}

func decodePressureFixture(t *testing.T, raw string) *localruntime.HostDetails {
	t.Helper()
	var details localruntime.HostDetails
	if err := json.Unmarshal([]byte(raw), &details); err != nil {
		t.Fatal(err)
	}
	return &details
}
