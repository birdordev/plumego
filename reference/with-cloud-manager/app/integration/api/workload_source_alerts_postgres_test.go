package apitest

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/podmonitor"
	"with-cloud-manager/app/routers"
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/dbtest"
)

func TestAcceptanceWorkloadSourceAlerts(t *testing.T) {
	db, ctx := dbtest.Open(t), t.Context()
	actors := seedDiagnostics(t, db)
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Prepare(); err != nil {
		t.Fatal(err)
	}
	send := diagnosticSender(t, api, actors)
	send("POST", diagnosticsConnectorList, "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	send("POST", diagnosticsConnectorList, "admin", `{"id":"other","agent":"agent2"}`, 201, nil)

	const root = "/v1/tenants/tenant/projects/project"
	const podRoot = root + "/pod-monitor"
	const namespace = podRoot + "/clusters/k3s/namespaces/app"
	const scope = namespace + "/reports"
	const podRule = "kubernetes_pod_source_stale"
	const engineRule = "container_source_unhealthy"
	for _, namespace := range []string{"app", "pending"} {
		send("POST", podRoot+"/scopes", "admin", fmt.Sprintf(`{"cluster":"k3s","namespace":%q,"site":"rack","connector":"site"}`, namespace), 201, nil)
	}
	publishPods := func(version int) {
		t.Helper()
		var cursor podmonitor.Cursor
		send("POST", scope, "agent", fmt.Sprintf(`{"id":"report-%d"}`, version), 200, &cursor)
		send("PUT", scope, "agent", fmt.Sprintf(`{"generation":%d,"part":0,"resource_version":%q,"complete":true,"pods":[]}`,
			cursor.Generation, fmt.Sprint(version)), 200, nil)
	}
	publishEngine := func(engine string, at time.Time, available bool) {
		t.Helper()
		report := localruntime.ContainerReport{At: at, Identity: strings.Repeat("1", 64), Colima: "dev"}
		if engine == "ctr" {
			report.Runtime, report.Namespace = "containerd", "default"
		}
		if available {
			report.Containers = &[]localruntime.MonitoredContainer{}
		}
		body, err := json.Marshal(report)
		if err != nil {
			t.Fatal(err)
		}
		send("PUT", diagnosticsSite+"/container-monitor/"+engine+"/observation", "agent", string(body), 200, nil)
	}
	beat := func(sequence int) {
		t.Helper()
		send("PUT", diagnosticsSite+"/observation", "agent", fmt.Sprintf(`{"sequence":%d}`, sequence), 200, nil)
	}

	controller := alerts.NewStore(db).WithProjectEvaluation(alertservice.EvaluateProjectAlerts)
	type expectation struct{ subject, source, status, resolution string }
	evaluate := func(rule string, want ...expectation) {
		t.Helper()
		diagnosticExec(t, db, `UPDATE cmp_project_alert_checks SET next_at=statement_timestamp()+CASE WHEN project_id='project'
			THEN interval '-1 second' ELSE interval '1 hour' END WHERE tenant_id='tenant'`)
		if worked, err := controller.EvaluateNext(ctx); err != nil || !worked {
			t.Fatalf("alert evaluation worked=%t err=%v", worked, err)
		}
		var page alerts.Page
		send("GET", root+"/alerts?status=all&rule="+rule, "viewer", "", 200, &page)
		if len(page.Items) != len(want) {
			t.Fatalf("%s got %+v, want %+v", rule, page.Items, want)
		}
		expected := make(map[expectation]int)
		for _, item := range want {
			expected[item]++
		}
		for _, item := range page.Items {
			key := expectation{item.SubjectID, item.SourceStatus, item.Status, item.ResolutionReason}
			if expected[key] == 0 {
				t.Fatalf("unexpected workload source alert: %+v", item)
			}
			expected[key]--
		}
	}
	diagnosticExec(t, db, `INSERT INTO cmp_operation_event_sinks (sink_id,tenant_id,project_id,endpoint_hash,include_alerts)
		VALUES ('workload-source-test','tenant','project',decode(repeat('1122',16),'hex'),true)`)
	beat(1)
	at := time.Now().UTC().Truncate(time.Microsecond).Add(-20 * time.Second)
	publishPods(100)
	publishEngine("docker", at, true)
	publishEngine("ctr", at, false)
	evaluate(podRule)
	evaluate(engineRule)
	diagnosticExec(t, db, `UPDATE cmp_pod_monitor_scopes SET observed_at=statement_timestamp()-interval '4 minutes'
		WHERE cluster_id='k3s' AND namespace='app';
		UPDATE cmp_container_monitor_sources SET last_attempt=statement_timestamp()-interval '100 seconds' WHERE engine='docker';
		UPDATE cmp_container_monitor_sources SET unavailable_since=statement_timestamp()-interval '100 seconds' WHERE engine='ctr';
		UPDATE cmp_local_connectors SET last_seen_at=statement_timestamp()-interval '105 seconds' WHERE connector_id='site'`)
	publishEngine("ctr", at.Add(time.Second), false)
	evaluate(engineRule)
	evaluate(podRule)
	beat(2)
	pod := expectation{"site/k3s/app", "stale", "open", ""}
	docker := expectation{"site/docker", "stale", "open", ""}
	ctr := expectation{"site/ctr", "unavailable", "open", ""}
	evaluate(podRule, pod)
	evaluate(engineRule, docker, ctr)
	evaluate(engineRule, docker, ctr)

	diagnosticExec(t, db, `UPDATE cmp_container_monitor_sources SET last_attempt=statement_timestamp()-interval '100 seconds' WHERE engine='ctr'`)
	evaluate(engineRule, docker, ctr)
	send("PUT", namespace+"/delta", "agent", `{"generation":1,"previous":"100","resource_version":"100","pods":[],"removed":[]}`, 200, nil)
	publishEngine("docker", at.Add(2*time.Second), true)
	publishEngine("ctr", at.Add(2*time.Second), true)
	pod.status, pod.resolution = "resolved", "aligned"
	docker.status, docker.resolution = "resolved", "aligned"
	ctr.status, ctr.resolution = "resolved", "aligned"
	evaluate(podRule, pod)
	evaluate(engineRule, docker, ctr)
	publishEngine("ctr", at.Add(3*time.Second), false)
	evaluate(engineRule, docker, ctr)
	diagnosticExec(t, db, `UPDATE cmp_container_monitor_sources SET last_attempt=statement_timestamp()-interval '100 seconds',
		unavailable_since=statement_timestamp()-interval '100 seconds' WHERE engine='ctr'`)
	ctrDown := expectation{"site/ctr", "stale", "open", ""}
	evaluate(engineRule, docker, ctr, ctrDown)
	send("DELETE", diagnosticsSite, "admin", "", 200, nil)
	ctrDown.status, ctrDown.resolution = "resolved", "monitoring_ended"
	evaluate(engineRule, docker, ctr, ctrDown)

	var history localruntime.DiagnosticTimelinePage
	send("GET", diagnosticsRoute+"?source=alert", "viewer", "", 200, &history)
	transitions := 0
	for _, event := range history.Items {
		if event.Context == podRule || event.Context == engineRule {
			transitions++
		}
	}
	if transitions != 8 {
		t.Fatalf("expected eight workload source transitions: %+v", history.Items)
	}
	send("GET", diagnosticsConnectorList+"/other/diagnostics?source=alert", "viewer", "", 200, &history)
	if len(history.Items) != 0 {
		t.Fatalf("source alert escaped its connector: %+v", history.Items)
	}
	var opened, resolved int
	if err := db.QueryRowContext(ctx, `SELECT
		count(*) FILTER (WHERE event_type='project.alert.opened'),
		count(*) FILTER (WHERE event_type='project.alert.resolved')
		FROM cmp_operation_event_outbox o JOIN cmp_project_alerts a USING(alert_id)
		WHERE o.sink_id='workload-source-test' AND a.rule IN ('kubernetes_pod_source_stale','container_source_unhealthy')`).Scan(&opened, &resolved); err != nil ||
		opened != 4 || resolved != 4 {
		t.Fatalf("unexpected source deliveries: opened=%d resolved=%d err=%v", opened, resolved, err)
	}
}
