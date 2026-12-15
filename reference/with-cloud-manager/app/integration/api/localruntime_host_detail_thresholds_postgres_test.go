package apitest

import (
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/dbtest"
)

func TestAcceptanceLinuxHostDetailThresholds(t *testing.T) {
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
	const catalog = project + "/alert-rule-sources/linux-hosts"
	const rules = diagnosticsSite + "/host-threshold-rules"
	const filtered = project + "/alerts?rule=linux_host_detail_threshold&status=all"
	const host = "linux/host-detail"
	const high = `{"disks":{"disk1":{"read_bytes_per_second":60,"write_bytes_per_second":40,"busy_bps":9000}},
		"interfaces":{"net1":{"receive_drops_per_second":6,"transmit_drops_per_second":4,"receive_errors_per_second":1,"transmit_errors_per_second":3}},
		"filesystems":{"mount1":{"used_inodes":9,"total_inodes":10},"without-inodes":{"used_inodes":0,"total_inodes":0}},
		"swap":{"used_bytes":9,"total_bytes":10}}`
	const low = `{"disks":{"disk1":{"read_bytes_per_second":0,"write_bytes_per_second":0,"busy_bps":0}},
		"interfaces":{"net1":{"receive_drops_per_second":0,"transmit_drops_per_second":0,"receive_errors_per_second":0,"transmit_errors_per_second":0}},
		"filesystems":{"mount1":{"used_inodes":0,"total_inodes":10}},
		"swap":{"used_bytes":0,"total_bytes":10}}`
	const partial = `{"disks":{"disk1":{"read_bytes_per_second":0,"write_bytes_per_second":0},"disk2":null},
		"interfaces":{"net1":null},
		"filesystems":{"mount1":null,"without-inodes":{"used_inodes":0,"total_inodes":0}},
		"swap":{"used_bytes":0,"total_bytes":0}}`

	send("POST", diagnosticsConnectorList, "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	seed := func(resource, recent, earlier string) {
		t.Helper()
		err := dbutil.WithTransaction(t.Context(), db, nil, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(t.Context(), `DELETE FROM cmp_local_host_samples WHERE connector_id='site'`); err != nil {
				return err
			}
			_, err := tx.ExecContext(t.Context(), `INSERT INTO cmp_local_host_samples
				(tenant_id,project_id,connector_id,resource_id,minute,measured_at,cpu_milli,memory_bytes,details)
				SELECT 'tenant','project','site',$1,m,m,0,0,details
				FROM (VALUES (1,$2::jsonb),(2,$3::jsonb)) s(n,details)
				CROSS JOIN LATERAL (SELECT date_trunc('minute',transaction_timestamp())-s.n*interval '1 minute' AS m) clock`,
				resource, recent, earlier)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	input := func(revision int, threshold int64, enabled bool) string {
		return fmt.Sprintf(`{"resource":%q,"after":%d,"enabled":%t,"window_minutes":2,"threshold":%d}`, host, revision, enabled, threshold)
	}
	seed(host, high, low)
	send("PUT", project+"/alert-notification-groups/host-io", "admin", `{"after":0,"enabled":true,"rules":["linux_host_detail_threshold"]}`, 200, nil)
	send("PUT", project+"/alert-notification-groups/unrelated", "admin", `{"after":0,"enabled":true,"rules":["operation_delayed"]}`, 200, nil)
	diagnosticExec(t, db, `INSERT INTO cmp_operation_event_sinks (sink_id,tenant_id,project_id,endpoint_hash,include_alerts,alert_group_id)
		VALUES ('detail-test','tenant','project',decode(repeat('2211',16),'hex'),true,'host-io'),
		('unrelated-test','tenant','project',decode(repeat('2212',16),'hex'),true,'unrelated')`)
	send("PUT", rules+"/disk_io_bps", "viewer", input(0, 100, true), http.StatusForbidden, nil)
	send("PUT", rules+"/disk_io_bps", "admin", input(0, 9_007_199_254_740_992, true), 400, nil)
	send("PUT", rules+"/disk_busy_bp", "admin", input(0, 10001, true), 400, nil)
	send("PUT", rules+"/network_errors_ps", "admin", input(0, 0, true), 400, nil)
	send("PUT", rules+"/inode_bp", "admin", input(0, 10001, true), 400, nil)
	send("PUT", rules+"/swap_bp", "admin", input(0, 0, true), 400, nil)
	for metric, value := range map[string]int64{"disk_io_bps": 100, "network_drops_ps": 10, "inode_bp": 9000, "swap_bp": 9000, "disk_busy_bp": 9000, "network_errors_ps": 4} {
		var result localruntime.HostThresholdRule
		send("PUT", rules+"/"+metric, "admin", input(0, value, true), 200, &result)
		if result.Metric != metric || result.Resource != host || result.Revision != 1 || result.Threshold != value {
			t.Fatalf("unexpected rule: %+v", result)
		}
	}
	send("PUT", rules+"/disk_io_bps", "admin", input(0, 100, true), 409, nil)
	var response struct {
		Items []localruntime.HostThresholdRule
	}
	send("GET", rules, "viewer", "", 200, &response)
	if len(response.Items) != 0 {
		t.Fatal("extended rules appeared in the original list")
	}
	send("GET", rules+"/details", "viewer", "", 200, &response)
	if len(response.Items) != 6 {
		t.Fatalf("missing extended rules: %+v", response)
	}
	send("GET", strings.Replace(rules, "/projects/project/", "/projects/restricted/", 1)+"/details", "viewer", "", 403, nil)
	var sources struct {
		Items []struct {
			Configured       int `json:"configured"`
			DetailConfigured int `json:"detail_configured"`
			DetailEnabled    int `json:"detail_enabled"`
		}
	}
	send("GET", catalog, "admin", "", 200, &sources)
	if len(sources.Items) != 1 || sources.Items[0].Configured != 0 || sources.Items[0].DetailConfigured != 6 || sources.Items[0].DetailEnabled != 6 {
		t.Fatalf("wrong catalog counts: %+v", sources)
	}

	check := func(open, aligned, ended int) {
		t.Helper()
		var page alerts.Page
		send("GET", filtered, "viewer", "", 200, &page)
		count := map[string]int{}
		for _, item := range page.Items {
			if item.SubjectID != "site/"+host+"/"+item.SourceStatus {
				t.Fatalf("wrong alert subject: %+v", item)
			}
			if item.Status == "open" {
				count["open"]++
			} else {
				count[item.ResolutionReason]++
			}
		}
		if count["open"] != open || count["aligned"] != aligned || count["monitoring_ended"] != ended || len(page.Items) != open+aligned+ended {
			t.Fatalf("unexpected alert counts: %v (want %d open, %d aligned and %d ended)", count, open, aligned, ended)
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

	evaluate(0, 0, 0)
	seed(host, high, high)
	evaluate(6, 0, 0)
	evaluate(6, 0, 0)
	var timeline localruntime.DiagnosticTimelinePage
	send("GET", diagnosticsRoute+"?source=alert", "viewer", "", 200, &timeline)
	if !diagnosticContains(timeline, "alert", "opened", "") || !strings.Contains(workspaceJSON(t, timeline), "linux_host_detail_threshold") {
		t.Fatalf("extended alert missing in the timeline: %+v", timeline)
	}
	seed(host, partial, low)
	evaluate(6, 0, 0)
	seed(host, low, low)
	if path := os.Getenv("CMP_TEST_LEGACY_HOST_THRESHOLD_SQL"); path != "" {
		query, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		diagnosticExec(t, db, string(query), "tenant", "project")
		check(6, 0, 0)
	}
	if path := os.Getenv("CMP_TEST_PRE_IO_HOST_THRESHOLD_SQL"); path != "" {
		query, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		diagnosticExec(t, db, string(query), "tenant", "project")
		check(2, 4, 0)
	}
	evaluate(0, 6, 0)
	seed(host, high, high)
	evaluate(6, 6, 0)
	send("PUT", rules+"/disk_io_bps", "admin", input(1, 100, false), 200, nil)
	evaluate(5, 6, 1)
	seed("linux/replacement", high, high)
	evaluate(0, 6, 6)
	send("PUT", rules+"/swap_bp", "admin", input(1, 9000, true), 409, nil)
	var opened, resolved int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FILTER (WHERE event_type='project.alert.opened'),
		count(*) FILTER (WHERE event_type='project.alert.resolved') FROM cmp_operation_event_outbox
		WHERE sink_id='detail-test'`).Scan(&opened, &resolved); err != nil || opened != 12 || resolved != 12 {
		t.Fatalf("unexpected notification ledger: opened=%d resolved=%d err=%v", opened, resolved, err)
	}
	var unrelated int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_operation_event_outbox WHERE sink_id='unrelated-test'`).Scan(&unrelated); err != nil || unrelated != 0 {
		t.Fatalf("unrelated group received threshold notifications: count=%d err=%v", unrelated, err)
	}
}
