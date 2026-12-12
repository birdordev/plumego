package apitest

import (
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"with-cloud-manager/app/podmonitor"
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/provider"
)

func assertPodMonitorScopes(t *testing.T, db *sql.DB, send func(string, string, string, string, int, any) string) {
	t.Helper()
	const base = "/v1/tenants/tenant/projects/project/pod-monitor"
	const byNamespace = base + "/clusters/verified-cluster/namespaces/app"
	const binding = `{"cluster":"verified-cluster","namespace":"app","site":"dev","connector":"mac"}`
	send("POST", base+"/scopes", "viewer", binding, 403, nil)
	send("POST", base+"/scopes", "admin", binding, 201, nil)
	send("POST", byNamespace+"/reports", "viewer", `{"id":"first"}`, 403, nil)
	var generation podmonitor.Cursor
	send("POST", byNamespace+"/reports", "agent", `{"id":"first"}`, 200, &generation)
	if generation.Generation != 1 || generation.NextPart != 0 {
		t.Fatalf("invalid first generation: %+v", generation)
	}
	createdAt := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
	post := func(generation, part int, version, uid string, complete bool, code int) {
		t.Helper()
		pods := []json.RawMessage{}
		if uid != "" {
			pods = append(pods, json.RawMessage(`{"uid":"`+uid+`","name":"web","phase":"Running","ready":false,"deleting":false,
				"created_at":"`+createdAt+`","containers":[{"name":"web","ready":false,"state":"waiting",
				"reason":"CrashLoopBackOff","restarts":3}]}`))
		}
		data, err := json.Marshal(map[string]any{"generation": generation, "part": part, "resource_version": version, "complete": complete, "pods": pods})
		if err != nil {
			t.Fatal(err)
		}
		send("PUT", byNamespace+"/reports", "agent", string(data), code, nil)
	}
	post(1, 0, "100", "old-uid", true, 200)
	post(1, 0, "100", "old-uid", true, 200)
	evaluator := alerts.NewStore(db).WithProjectEvaluation(alertservice.EvaluateProjectAlerts)
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), query); err != nil {
			t.Fatal(err)
		}
	}
	evaluate := func() []alerts.Alert {
		t.Helper()
		exec(`UPDATE cmp_project_alert_checks SET next_at=statement_timestamp()+CASE WHEN (tenant_id,project_id)=('tenant','project')
			THEN interval '-1 second' ELSE interval '1 hour' END`)
		if worked, err := evaluator.EvaluateNext(t.Context()); !worked || err != nil {
			t.Fatalf("evaluate Pod alerts: worked=%v err=%v", worked, err)
		}
		var page alerts.Page
		send("GET", "/v1/tenants/tenant/projects/project/alerts?rule=kubernetes_pod_unhealthy&status=all", "viewer", "", 200, &page)
		return page.Items
	}
	if len(evaluate()) != 0 {
		t.Fatal("a recent Pod failure triggered an alert")
	}
	exec(`UPDATE cmp_pod_monitor_pods SET state_since=statement_timestamp()-interval '130 seconds' WHERE uid='old-uid'`)
	opened := evaluate()
	if len(opened) != 1 || opened[0].SubjectID != "verified-cluster/app/old-uid" || opened[0].Status != "open" {
		t.Fatalf("invalid sustained Pod alert: %+v", opened)
	}
	exec(`UPDATE cmp_pod_monitor_scopes SET observed_at=statement_timestamp()-interval '4 minutes'`)
	if stale := evaluate(); len(stale) != 1 || stale[0].ID != opened[0].ID || stale[0].Status != "open" {
		t.Fatalf("stale evidence changed the alert: %+v", stale)
	}
	send("PUT", byNamespace+"/delta", "agent", `{"generation":1,"previous":"100","resource_version":"100","pods":[],"removed":[]}`, 200, nil)
	var page podmonitor.Page
	send("GET", byNamespace+"/pods?state=unhealthy", "viewer", "", 200, &page)
	if len(page.Items) != 1 || page.Items[0].UID != "old-uid" || page.Items[0].State != "unhealthy" {
		t.Fatalf("missing unready pod: %+v", page)
	}
	send("GET", byNamespace+"/pods/old-uid", "outsider", "", 403, nil)
	send("GET", base+"/clusters/verified-cluster/namespaces/other/pods", "viewer", "", 404, nil)
	at := time.Now().UTC().Truncate(time.Microsecond)
	metrics := podmonitor.MetricsReport{At: at, Complete: true, Samples: []podmonitor.Metric{
		{Name: "web", Container: "web", Sampled: at.Add(-30 * time.Second), WindowMS: 10000, CPU: 300, Memory: 32 << 20},
	}}
	body, err := json.Marshal(metrics)
	if err != nil {
		t.Fatal(err)
	}
	send("PUT", byNamespace+"/usage", "agent", string(body), 200, nil)
	var overview podmonitor.Overview
	send("GET", byNamespace+"/overview", "viewer", "", 200, &overview)
	if overview.Unhealthy != 1 || overview.Measured != 1 || overview.Usage == nil || overview.Usage.CPU != 300 {
		t.Fatalf("incorrect usage or coverage: %+v", overview)
	}
	var series podmonitor.Series
	send("GET", byNamespace+"/series?window=1h", "viewer", "", 200, &series)
	if len(series.Points) != 1 || series.Points[0].Memory != 32<<20 {
		t.Fatalf("missing usage trend: %+v", series)
	}
	var measured podmonitor.Detail
	send("GET", byNamespace+"/pods/old-uid", "viewer", "", 200, &measured)
	if measured.Pod.Usage == nil || measured.Pod.Usage.CPU != 300 {
		t.Fatal("pod details have no scoped sample")
	}

	event := podmonitor.EventPage{Items: []provider.PodEvent{{UID: "event-one", PodUID: "old-uid", PodName: "web",
		Reason: "BackOff", Type: "Warning", Count: 2, At: at}}}
	encoded, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	send("PUT", byNamespace+"/events", "agent", string(encoded), 200, nil)
	var timeline podmonitor.EventPage
	send("GET", byNamespace+"/pods/old-uid/events", "viewer", "", 200, &timeline)
	if len(timeline.Items) != 1 || timeline.Items[0].Reason != "BackOff" {
		t.Fatalf("unexpected pod timeline: %+v", timeline)
	}

	logs := byNamespace + "/pods/old-uid/logs"
	send("POST", byNamespace+"/logs/claim", "agent", "", 200, nil)
	send("POST", logs, "viewer", `{"container":"web"}`, 403, nil)
	var logRequest podmonitor.LogResult
	send("POST", logs, "admin", `{"container":"web","previous":true}`, 201, &logRequest)
	var queue podmonitor.LogQueue
	send("POST", byNamespace+"/logs/claim", "agent", "", 200, &queue)
	if queue.Work == nil || queue.Work.ID != logRequest.ID || !queue.Work.Previous {
		t.Fatalf("wrong log scope: %+v", queue)
	}
	receipt, err := json.Marshal(podmonitor.LogReceipt{Status: "ready", Lines: []provider.DiagnosticLine{{Time: at, Level: "error", Code: "out_of_memory"}}})
	if err != nil {
		t.Fatal(err)
	}
	send("PUT", byNamespace+"/logs/results/"+logRequest.ID, "agent", string(receipt), 200, nil)
	send("PUT", byNamespace+"/logs/results/"+logRequest.ID, "agent", string(receipt), 200, nil)
	send("GET", logs+"/"+logRequest.ID, "viewer", "", 403, nil)
	send("GET", logs+"/"+logRequest.ID, "admin", "", 200, &logRequest)
	if len(logRequest.Result) != 1 || logRequest.Result[0].Code != "out_of_memory" {
		t.Fatalf("wrong log projection: %+v", logRequest)
	}

	send("POST", byNamespace+"/reports", "agent", `{"id":"second"}`, 200, &generation)
	post(2, 0, "101", "new-uid", false, 200)
	post(2, 1, "102", "", true, 409)
	send("GET", byNamespace+"/pods/old-uid", "viewer", "", 200, nil)
	send("GET", byNamespace+"/pods/new-uid", "viewer", "", 404, nil)
	post(2, 1, "101", "", true, 200)
	send("GET", byNamespace+"/pods/old-uid", "viewer", "", 404, nil)
	send("GET", byNamespace+"/pods/new-uid", "viewer", "", 200, nil)
	overview = podmonitor.Overview{}
	send("GET", byNamespace+"/overview", "viewer", "", 200, &overview)
	if overview.Total != 1 || overview.Measured != 0 || overview.Usage != nil {
		t.Fatalf("replacement retained cached metrics from a previous Pod UID: %+v", overview)
	}
	if aligned := evaluate(); len(aligned) != 1 || aligned[0].ID != opened[0].ID || aligned[0].ResolutionReason != "aligned" {
		t.Fatalf("replacement did not close the old Pod alert: %+v", aligned)
	}
	send("GET", byNamespace+"/pods?uid=old-uid", "viewer", "", 200, &page)
	if len(page.Items) != 0 {
		t.Fatalf("old Pod UID matched its replacement: %+v", page)
	}
	post(1, 0, "100", "old-uid", true, 409)
	const delta = `{"generation":2,"previous":"101","resource_version":"103","pods":[],"removed":["new-uid"]}`
	send("PUT", byNamespace+"/delta", "viewer", delta, 403, nil)
	send("PUT", byNamespace+"/delta", "agent", delta, 200, nil)
	send("PUT", byNamespace+"/delta", "agent", delta, 200, nil)
	send("GET", byNamespace+"/pods/new-uid", "viewer", "", 404, nil)
	send("GET", byNamespace+"/overview", "viewer", "", 200, &overview)
	if overview.Total != 0 || overview.Unhealthy != 0 {
		t.Fatalf("removed Pod remained in counts: %+v", overview)
	}
	send("PUT", byNamespace+"/delta", "agent", `{"generation":2,"previous":"101","resource_version":"104","pods":[],"removed":[]}`, 409, nil)

}
