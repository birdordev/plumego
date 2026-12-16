package apitest

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/provider"
)

func TestAcceptancePodmanMonitor(t *testing.T) {
	t.Parallel()
	db := dbtest.Open(t)
	actors := seedDiagnostics(t, db)
	actors["outsider"] = strings.Repeat("foreign-fixture-", 3)
	hash := sha256.Sum256([]byte(actors["outsider"]))
	diagnosticExec(t, db, `INSERT INTO cmp_tenants VALUES ('foreign');
INSERT INTO cmp_projects VALUES ('foreign','project');
INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject) VALUES ('foreign','outsider','service','test','outsider');
INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role) VALUES ('foreign','project','outsider','admin')`)
	diagnosticExec(t, db, `INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at) VALUES ($1,'foreign','outsider',statement_timestamp()+interval '1 hour')`, hash[:])
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Prepare(); err != nil {
		t.Fatal(err)
	}
	send := diagnosticSender(t, api, actors)
	verifyNotifications := watchPodmanNotifications(t, db, send)
	send("POST", diagnosticsConnectorList, "admin", `{"id":"mac","agent":"agent"}`, 201, nil)
	assertRuntimeMonitor(t, db, send, "podman", "")
	verifyNotifications()
}

func assertContainerMonitor(t *testing.T, db *sql.DB, send func(string, string, string, string, int, any) string) {
	t.Helper()
	assertRuntimeMonitor(t, db, send, "docker", "dev")
}

func assertRuntimeMonitor(t *testing.T, db *sql.DB, send func(string, string, string, string, int, any) string, runtime, profile string) {
	t.Helper()
	const project = "/v1/tenants/tenant/projects/project"
	const base = project + "/local-connectors/mac/container-monitor"
	scope := base + "/colima"
	memory := int64(33554432)
	at := time.Now().UTC().Add(-10 * time.Second).Truncate(time.Microsecond)
	created := at.Add(-time.Minute)
	old := localruntime.MonitoredContainer{ID: strings.Repeat("a", 64), Name: "web", Project: "shop", Service: "web",
		State: "running", Health: "unhealthy", Created: created, Started: &created, Usage: &localruntime.ContainerSample{At: at, Memory: &memory}}
	docker := localruntime.MonitoredContainer{ID: strings.Repeat("b", 64), Name: "debug", State: "exited", Health: "none", Created: created}
	items := []localruntime.MonitoredContainer{old, docker}
	report := localruntime.ContainerReport{At: at, Identity: strings.Repeat("1", 64), Colima: profile, Containers: &items, Logs: true}
	post := func(path, actor string, value localruntime.ContainerReport, status int) {
		t.Helper()
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		send("PUT", path+"/observation", actor, string(raw), status, nil)
	}
	if runtime == "podman" {
		report.Runtime = runtime
	}
	post(scope, "viewer", report, 403)
	post(scope, "agent", report, 200)
	post(scope, "agent", report, 200)
	send("GET", scope+"/containers", "outsider", "", 403, nil)
	var sources localruntime.ContainerSourcePage
	send("GET", project+"/container-monitor/sources?connector=mac", "viewer", "", 200, &sources)
	if len(sources.Items) != 1 || sources.Items[0].Runtime != runtime || sources.Items[0].Colima != profile || sources.Items[0].Status != "current" {
		t.Fatalf("unexpected sources: %+v", sources)
	}
	var containers localruntime.ContainerPage
	send("GET", scope+"/containers?compose_project=_standalone", "viewer", "", 200, &containers)
	if containers.Total != 1 || len(containers.Items) != 1 || containers.Items[0].ID != docker.ID {
		t.Fatalf("wrong standalone filtering: %+v", containers)
	}
	send("GET", scope+"/containers?compose_project=shop", "viewer", "", 200, &containers)
	if containers.Total != 1 || containers.Measured != 1 || containers.Usage == nil || *containers.Usage.Memory != memory {
		t.Fatalf("wrong Compose usage: %+v", containers)
	}
	var history localruntime.ContainerSeries
	send("GET", scope+"/series?window=15m&uid="+old.ID, "viewer", "", 200, &history)
	if len(history.Points) != 1 || *history.Points[0].Memory != memory {
		t.Fatalf("wrong first container history: %+v", history)
	}
	assertContainerLog(t, send, scope, old.ID, at)

	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	controller := alerts.NewStore(db).WithProjectEvaluation(alertservice.EvaluateProjectAlerts)
	evaluate := func() []alerts.Alert {
		t.Helper()
		exec(`UPDATE cmp_project_alert_checks SET next_at=statement_timestamp()+CASE WHEN (tenant_id,project_id)=('tenant','project')
			THEN interval '-1 second' ELSE interval '1 hour' END`)
		if worked, err := controller.EvaluateNext(t.Context()); !worked || err != nil {
			t.Fatalf("container alert check worked=%v: %v", worked, err)
		}
		var page alerts.Page
		send("GET", project+"/alerts?rule="+runtime+"_container_unhealthy&status=all", "viewer", "", 200, &page)
		return page.Items
	}
	if len(evaluate()) != 0 {
		t.Fatal("new unhealthy container opened an alert")
	}
	exec(`UPDATE cmp_container_monitor_sources SET unhealthy_since=jsonb_build_object($1::text,statement_timestamp()-interval '130 seconds')
		WHERE engine='colima'`, old.ID)
	open := evaluate()
	if len(open) != 1 || open[0].SubjectID != "mac/colima/"+old.ID || open[0].Status != "open" {
		t.Fatalf("missing sustained container alert: %+v", open)
	}
	changed := report
	changed.Identity = strings.Repeat("2", 64)
	post(scope, "agent", changed, 409)
	changed = report
	changed.Runtime, changed.Namespace = "containerd", "default"
	if runtime == "podman" {
		changed.Runtime, changed.Namespace = "docker", ""
	}
	changed.At = report.At.Add(time.Second)
	post(scope, "agent", changed, 409)
	offline := report
	offline.At = report.At.Add(time.Second)
	offline.Containers = nil
	offline.Logs = false
	post(scope, "agent", offline, 200)
	post(scope, "agent", report, 409)
	containers = localruntime.ContainerPage{}
	send("GET", scope+"/containers", "viewer", "", 200, &containers)
	if containers.Source.Status != "unavailable" || containers.Total != 2 || containers.Usage != nil {
		t.Fatalf("outage replaced evidence or advertised usage: %+v", containers)
	}
	if current := evaluate(); len(current) != 1 || current[0].Status != "open" || current[0].ID != open[0].ID {
		t.Fatalf("outage resolved or recreated a container alert: %+v", current)
	}
	replacement := old
	replacement.ID = strings.Repeat("c", 64)
	replacement.Usage = nil
	next := report
	next.At = offline.At.Add(time.Second)
	nextItems := []localruntime.MonitoredContainer{replacement, docker}
	next.Containers = &nextItems
	post(scope, "agent", next, 200)
	send("GET", scope+"/containers/"+old.ID, "viewer", "", 404, nil)
	send("GET", scope+"/containers/"+replacement.ID, "viewer", "", 200, nil)
	send("GET", scope+"/series?uid="+replacement.ID, "viewer", "", 200, &history)
	if len(history.Points) != 0 {
		t.Fatalf("replacement inherited old history: %+v", history)
	}
	var events []localruntime.ContainerEvent
	send("GET", scope+"/containers/"+old.ID+"/events", "viewer", "", 200, &events)
	if len(events) != 2 || events[0].Code != "removed" || events[1].Code != "discovered" {
		t.Fatalf("missing immutable lifecycle: %+v", events)
	}
	if closed := evaluate(); len(closed) != 1 || closed[0].ID != open[0].ID || closed[0].ResolutionReason != "aligned" {
		t.Fatalf("UID replacement did not close its predecessor's alert: %+v", closed)
	}
	other := report
	other.Colima = ""
	other.Identity = strings.Repeat("3", 64)
	post(base+"/linux", "agent", other, 200)
	send("GET", base+"/linux/containers/"+replacement.ID, "viewer", "", 404, nil)
}

func assertContainerLog(t *testing.T, send func(string, string, string, string, int, any) string, scope, uid string, at time.Time) {
	t.Helper()
	path := scope + "/containers/" + uid + "/logs"
	claim := scope + "/logs/claim"
	send("POST", path, "viewer", "{}", 403, nil)
	send("POST", claim, "viewer", "", 403, nil)
	var job localruntime.ContainerLog
	send("POST", path, "admin", "{}", 201, &job)
	var work struct {
		Work  *localruntime.ContainerLog `json:"work"`
		Lease string                     `json:"lease"`
	}
	send("POST", claim, "agent", "", 200, &work)
	if work.Work == nil || work.Work.ID != job.ID || work.Work.UID != uid || work.Lease == "" {
		t.Fatalf("incorrect diagnostic claim: %+v", work)
	}
	receipt := localruntime.ContainerLogReceipt{Lease: "other-lease", Status: "ready",
		Lines: []provider.DiagnosticLine{{Time: at, Level: "error", Code: "out_of_memory"}}}
	resultPath := scope + "/logs/results/" + job.ID
	publish := func(status int) {
		t.Helper()
		raw, err := json.Marshal(receipt)
		if err != nil {
			t.Fatal(err)
		}
		send("PUT", resultPath, "agent", string(raw), status, nil)
	}
	publish(409)
	receipt.Lease = work.Lease
	publish(200)
	publish(200)
	send("GET", path+"/"+job.ID, "viewer", "", 403, nil)
	send("GET", path+"/"+job.ID, "admin", "", 200, &job)
	if len(job.Result) != 1 || job.Result[0].Code != "out_of_memory" {
		t.Fatalf("unexpected diagnostic result: %+v", job)
	}
}
