package apitest

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/dbtest"
)

const containerThresholdProject = "/v1/tenants/tenant/projects/project"
const containerThresholdAlerts = containerThresholdProject + "/alerts?rule=container_group_threshold&status=all"

func TestAcceptanceContainerGroupThresholds(t *testing.T) {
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
	const docker = diagnosticsSite + "/container-monitor/docker"
	const containerd = diagnosticsSite + "/container-monitor/containerd"
	writer := containerThresholdWriter(t, api, actors)
	send("POST", diagnosticsConnectorList, "admin", `{"id":"site","agent":"agent"}`, 201, nil)

	report := func(path, runtime string, containers *[]localruntime.MonitoredContainer) {
		t.Helper()
		observation := localruntime.ContainerReport{At: time.Now(), Identity: strings.Repeat("a", 64),
			Runtime: runtime, Containers: containers}
		if runtime == "containerd" {
			observation.Colima, observation.Namespace = "dev", "default"
		}
		send("PUT", path+"/observation", "agent", workspaceJSON(t, observation), 200, nil)
	}
	container := func(digit, name, group, state string, bad bool) localruntime.MonitoredContainer {
		item := localruntime.MonitoredContainer{ID: strings.Repeat(digit, 64), Name: name, Project: group, State: state,
			Health: "none", Created: time.Now().Add(-time.Hour)}
		if group != "" {
			item.Service = "web"
		}
		if bad {
			item.Health = "unhealthy"
		}
		return item
	}
	bad := []localruntime.MonitoredContainer{
		container("1", "app-web", "app", "running", true), container("2", "other-web", "other", "running", true),
	}
	report(docker, "docker", &bad)
	report(containerd, "containerd", &[]localruntime.MonitoredContainer{container("3", "standalone", "", "dead", false)})
	diagnosticExec(t, db, `INSERT INTO cmp_operation_event_sinks (sink_id,tenant_id,project_id,endpoint_hash,include_alerts)
		VALUES ('container-threshold','tenant','project',decode(repeat('7799',16),'hex'),true)`)

	const one = `{"enabled":true,"minimum_containers":1,"duration_minutes":1}`
	const two = `{"enabled":true,"minimum_containers":2,"duration_minutes":1}`
	rules := docker + "/threshold-rules"
	writer("PUT", rules+"/app", "viewer", "0", one, 403)
	writer("PUT", rules+"/app", "agent", "0", one, 403)
	writer("PUT", rules+"/app", "admin", "", one, 400)
	writer("PUT", rules+"/app", "admin", "0", `{"enabled":true,"minimum_containers":129,"duration_minutes":1}`, 400)
	send("GET", strings.Replace(rules, "/projects/project/", "/projects/restricted/", 1), "viewer", "", 403, nil)
	app := writer("PUT", rules+"/app", "admin", "0", two, 200)
	writer("PUT", rules+"/app", "admin", "0", one, 409)
	writer("PUT", rules+"/_all", "admin", "0", two, 200)
	writer("PUT", containerd+"/threshold-rules/_standalone", "admin", "0", one, 200)
	var list struct {
		Projects []string
		Items    []localruntime.ContainerThresholdRule
	}
	send("GET", rules, "viewer", "", 200, &list)
	if strings.Join(list.Projects, ",") != "app,other" || len(list.Items) != 2 {
		t.Fatalf("unexpected container group inventory: %+v", list)
	}

	check := func(open, aligned, ended int) {
		t.Helper()
		page := evaluateContainerThresholds(t, db, send)
		counts := map[string]int{}
		for _, item := range page.Items {
			if item.Status == "open" {
				counts["open"]++
				if item.SubjectID == "site/docker/app" {
					t.Fatal("different Compose projects were combined")
				}
			} else {
				counts[item.ResolutionReason]++
			}
		}
		if counts["open"] != open || counts["aligned"] != aligned || counts["monitoring_ended"] != ended || len(page.Items) != open+aligned+ended {
			t.Fatalf("unexpected threshold alerts: %+v (want %d/%d/%d)", page.Items, open, aligned, ended)
		}
	}
	check(0, 0, 0)
	ageContainerThresholds(t, db)
	check(2, 0, 0)
	check(2, 0, 0)
	report(containerd, "containerd", nil)
	check(2, 0, 0)
	report(containerd, "containerd", &[]localruntime.MonitoredContainer{container("3", "standalone", "", "running", false)})
	check(1, 1, 0)
	report(docker, "docker", &[]localruntime.MonitoredContainer{bad[0], container("2", "other-web", "other", "unknown", false)})
	check(1, 1, 0)
	report(docker, "docker", &[]localruntime.MonitoredContainer{bad[0], container("2", "other-web", "other", "running", false)})
	check(0, 2, 0)
	writer("DELETE", rules+"/app", "admin", app, "", 200)
	replacement := writer("PUT", rules+"/app", "admin", "0", one, 200)
	if replacement == app {
		t.Fatal("recreating a rule reused its revision")
	}
	writer("DELETE", rules+"/app", "admin", app, "", 409)
	ageContainerThresholds(t, db)
	page := evaluateContainerThresholds(t, db, send)
	if len(page.Items) != 3 || page.Items[0].SubjectID != "site/docker/app" || page.Items[0].Status != "open" {
		t.Fatalf("specific group did not open independently: %+v", page.Items)
	}
	writer("DELETE", rules+"/app", "admin", replacement, "", 200)
	check(0, 2, 1)
	check(0, 2, 1)
	var timeline localruntime.DiagnosticTimelinePage
	send("GET", diagnosticsRoute+"?source=alert", "viewer", "", 200, &timeline)
	if !strings.Contains(workspaceJSON(t, timeline), "container_group_threshold") {
		t.Fatal("threshold alert missing on the connector timeline")
	}
	var opened, resolved int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FILTER (WHERE o.event_type='project.alert.opened'),
		count(*) FILTER (WHERE o.event_type='project.alert.resolved') FROM cmp_operation_event_outbox o
		JOIN cmp_project_alerts a USING (alert_id) WHERE o.sink_id='container-threshold' AND a.rule='container_group_threshold'`).
		Scan(&opened, &resolved); err != nil || opened != 3 || resolved != 3 {
		t.Fatalf("unexpected notification counts %d/%d: %v", opened, resolved, err)
	}
	diagnosticExec(t, db, `UPDATE cmp_local_connectors SET revoked_at=statement_timestamp() WHERE connector_id='site'`)
	writer("PUT", rules+"/app", "admin", "0", one, 409)
}

func containerThresholdWriter(t *testing.T, handler http.Handler, actors map[string]string) func(string, string, string, string, string, int) string {
	t.Helper()
	return func(method, path, actor, revision, body string, status int) string {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+actors[actor])
		if revision != "" {
			r.Header.Set("If-Match", `"`+revision+`"`)
		}
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s got %d, want %d: %s", method, path, w.Code, status, w.Body)
		}
		if method != "PUT" || status != 200 {
			return ""
		}
		var rule struct{ Revision string }
		testsupport.DecodeProjectData(t, w, &rule)
		if rule.Revision == "" {
			t.Fatal("rule response omitted the revision")
		}
		return rule.Revision
	}
}

func ageContainerThresholds(t *testing.T, db *sql.DB) {
	t.Helper()
	diagnosticExec(t, db, `UPDATE cmp_container_monitor_sources s SET unhealthy_since=COALESCE((
		SELECT jsonb_object_agg(k,s.observed_at-interval '70 seconds') FROM jsonb_object_keys(s.unhealthy_since) k
	), '{}'::jsonb) WHERE connector_id='site'`)
}

func evaluateContainerThresholds(t *testing.T, db *sql.DB, send diagnosticSend) alerts.Page {
	t.Helper()
	if err := dbutil.WithTransaction(t.Context(), db, nil, func(tx *sql.Tx) error {
		return alertservice.EvaluateProjectAlerts(t.Context(), tx, "tenant", "project")
	}); err != nil {
		t.Fatal(err)
	}
	var page alerts.Page
	send("GET", containerThresholdAlerts, "viewer", "", 200, &page)
	return page
}
