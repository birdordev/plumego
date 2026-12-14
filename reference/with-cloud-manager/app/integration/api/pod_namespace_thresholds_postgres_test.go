package apitest

import (
	"database/sql"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/podmonitor"
	"with-cloud-manager/app/routers"
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/kubernetes"
)

func TestAcceptancePodNamespaceThresholds(t *testing.T) {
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
	const cluster = project + "/pod-monitor/clusters/cluster"
	const scope = cluster + "/namespaces/app"
	const rules = scope + "/threshold-rules"
	const family = "kubernetes_pod_namespace_threshold"
	const filtered = project + "/alerts?rule=" + family + "&status=all"
	const input = `{"after":0,"enabled":true,"minimum_pods":2,"duration_minutes":1}`

	send("POST", diagnosticsConnectorList, "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	send("POST", project+"/pod-monitor/scopes", "admin", `{"cluster":"cluster","namespace":"app","site":"dev","connector":"site"}`, 201, nil)
	send("PUT", rules+"/unhealthy", "viewer", input, 403, nil)
	send("PUT", rules+"/unhealthy", "agent", input, 403, nil)
	send("PUT", rules+"/unhealthy", "admin", strings.Replace(input, `"minimum_pods":2`, `"minimum_pods":10001`, 1), 400, nil)
	send("PUT", rules+"/unknown", "admin", input, 400, nil)
	send("PUT", cluster+"/namespaces/other/threshold-rules/unhealthy", "admin", input, 404, nil)
	send("GET", strings.Replace(rules, "/projects/project/", "/projects/restricted/", 1), "viewer", "", 403, nil)
	var saved podmonitor.ThresholdRule
	send("PUT", rules+"/unhealthy", "admin", input, 200, &saved)
	if saved.Condition != "unhealthy" || saved.MinimumPods != 2 || saved.Revision != 1 || !saved.Enabled {
		t.Fatalf("unexpected threshold rule: %+v", saved)
	}
	send("PUT", rules+"/unhealthy", "admin", input, 409, nil)
	send("PUT", rules+"/pending", "admin", strings.Replace(input, `"minimum_pods":2`, `"minimum_pods":1`, 1), 200, nil)
	var list struct{ Items []podmonitor.ThresholdRule }
	send("GET", rules, "viewer", "", 200, &list)
	if len(list.Items) != 2 || list.Items[0].Condition != "pending" || list.Items[1] != saved {
		t.Fatalf("unexpected threshold rules: %+v", list)
	}
	diagnosticExec(t, db, `INSERT INTO cmp_operation_event_sinks (sink_id,tenant_id,project_id,endpoint_hash,include_alerts)
		VALUES ('pod-threshold','tenant','project',decode(repeat('4433',16),'hex'),true)`)

	var cursor podmonitor.Cursor
	send("POST", scope+"/reports", "agent", `{"id":"initial"}`, 200, &cursor)
	created := time.Now().UTC().Add(-time.Hour)
	pod := func(id, phase string, ready bool) provider.MonitoredPod {
		return provider.MonitoredPod{UID: id, Name: id, Phase: phase, Ready: ready, CreatedAt: created,
			Containers: []provider.MonitoredContainer{{Name: "worker", State: "running", Ready: ready}}}
	}
	report := func(part int, complete bool, pods ...provider.MonitoredPod) {
		t.Helper()
		body := workspaceJSON(t, podmonitor.Batch{Generation: cursor.Generation, Part: part, Version: "101",
			Complete: complete, Pods: pods})
		send("PUT", scope+"/reports", "agent", body, 200, nil)
	}
	delta := func(previous, version string, changed ...provider.MonitoredPod) {
		t.Helper()
		send("PUT", scope+"/delta", "agent", workspaceJSON(t, podmonitor.Delta{Generation: cursor.Generation,
			Previous: previous, Version: version, Pods: changed, Removed: []string{}}), 200, nil)
	}
	evaluate := func(open, aligned, ended int) {
		t.Helper()
		if err := dbutil.WithTransaction(t.Context(), db, nil, func(tx *sql.Tx) error {
			return alertservice.EvaluateProjectAlerts(t.Context(), tx, "tenant", "project")
		}); err != nil {
			t.Fatal(err)
		}
		var page alerts.Page
		send("GET", filtered, "viewer", "", 200, &page)
		count := map[string]int{}
		for _, item := range page.Items {
			if item.SubjectID != "cluster/app/"+item.SourceStatus {
				t.Fatalf("wrong threshold alert: %+v", item)
			}
			if item.Status == "open" {
				count["open"]++
			} else {
				count[item.ResolutionReason]++
			}
		}
		if count["open"] != open || count["aligned"] != aligned || count["monitoring_ended"] != ended || len(page.Items) != open+aligned+ended {
			t.Fatalf("unmatched alert counts %v (want %d/%d/%d)", count, open, aligned, ended)
		}
	}
	age := func(only string) {
		t.Helper()
		diagnosticExec(t, db, `UPDATE cmp_pod_monitor_scopes
			SET threshold_observed_since=statement_timestamp()-interval '70 seconds' WHERE namespace='app'`)
		diagnosticExec(t, db, `UPDATE cmp_pod_monitor_pods SET state_since=statement_timestamp()-interval '70 seconds'
			WHERE namespace='app' AND ($1='' OR uid=$1)`, only)
	}
	report(0, false, pod("web-a", "Running", false), pod("web-b", "Running", false))
	evaluate(0, 0, 0)
	pending := pod("worker", "Pending", false)
	if path := os.Getenv("CMP_LIVE_POD_THRESHOLD_PROFILE"); path != "" {
		pending = readNativePendingPod(t, path)
	}
	report(1, true, pending)
	evaluate(0, 0, 0)
	age(pending.UID)
	evaluate(1, 0, 0)
	age("")
	evaluate(2, 0, 0)
	evaluate(2, 0, 0)
	var timeline localruntime.DiagnosticTimelinePage
	send("GET", diagnosticsRoute+"?source=alert", "viewer", "", 200, &timeline)
	if !strings.Contains(workspaceJSON(t, timeline), family) {
		t.Fatal("namespace threshold alerts missing from site timeline")
	}
	delta("101", "102", pod("web-a", "Unknown", false))
	evaluate(2, 0, 0)
	diagnosticExec(t, db, `UPDATE cmp_pod_monitor_scopes SET observed_at=statement_timestamp()-interval '4 minutes' WHERE namespace='app'`)
	evaluate(2, 0, 0)
	delta("102", "103", pod("web-a", "Running", true))
	evaluate(1, 1, 0)
	delta("103", "104", pod("web-a", "Running", false))
	diagnosticExec(t, db, `UPDATE cmp_pod_monitor_pods SET state_since=statement_timestamp()-interval '70 seconds' WHERE namespace='app'`)
	evaluate(1, 1, 0)
	age("")
	evaluate(2, 1, 0)
	send("PUT", rules+"/unhealthy", "admin", `{"after":1,"enabled":false,"minimum_pods":2,"duration_minutes":1}`, 200, nil)
	evaluate(1, 1, 1)
	diagnosticExec(t, db, `UPDATE cmp_local_connectors SET revoked_at=statement_timestamp() WHERE connector_id='site'`)
	evaluate(0, 1, 2)
	send("PUT", rules+"/pending", "admin", input, 409, nil)
	var opened, resolved int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FILTER (WHERE o.event_type='project.alert.opened'),
		count(*) FILTER (WHERE o.event_type='project.alert.resolved')
		FROM cmp_operation_event_outbox o JOIN cmp_project_alerts a USING (alert_id)
		WHERE o.sink_id='pod-threshold' AND a.rule=$1`, family).Scan(&opened, &resolved); err != nil || opened != 3 || resolved != 3 {
		t.Fatalf("unexpected notification ledger: opened=%d resolved=%d err=%v", opened, resolved, err)
	}
}

func readNativePendingPod(t *testing.T, path string) provider.MonitoredPod {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var config kubernetes.Config
	if err := json.Unmarshal(raw, &config); err != nil {
		t.Fatal(err)
	}
	client, err := kubernetes.NewClient(config)
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	page, err := client.ReadPodBaseline(t.Context(), "app")
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].Name != "fixture" || page.Items[0].State() != "pending" {
		t.Fatal("isolated cluster did not report the expected pending Pod")
	}
	return page.Items[0]
}
