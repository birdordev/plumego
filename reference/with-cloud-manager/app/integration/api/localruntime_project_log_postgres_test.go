package apitest

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceNativeProjectLogs(t *testing.T) {
	db := dbtest.Open(t)
	actors := seedDiagnostics(t, db)
	app, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Prepare(); err != nil {
		t.Fatal(err)
	}
	send := diagnosticSender(t, app, actors)
	send(http.MethodPost, diagnosticsConnectorList, "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	send(http.MethodPost, diagnosticsConnectorList, "admin", `{"id":"other","agent":"agent2"}`, 201, nil)
	const logs = diagnosticsSite + "/native-projects/site-app/logs"
	const claimPath = diagnosticsSite + "/native-project-log-claim"
	const results = diagnosticsSite + "/native-project-log-results/"
	fragment, rev1, rev2 := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
	report := func(seq int64, revision string) {
		t.Helper()
		resources := []localruntime.Resource{{ID: "native-project/site-app", Kind: "native-project", Name: "site-app", State: "running",
			Project: &delivery.ProjectObservation{Name: "site-app", State: "running", CurrentVersion: "v1", LogRevision: revision,
				Versions: []delivery.ProjectReleaseVersion{{Version: "v1", Runtime: "go", FragmentSHA256: fragment}}}}}
		send(http.MethodPut, diagnosticsSite+"/observation", "agent",
			workspaceJSON(t, localruntime.Report{Sequence: seq, Resources: &resources}), 200, nil)
	}
	report(1, "")
	send(http.MethodPost, logs, "admin", "", 409, nil)
	report(2, rev1)
	send(http.MethodPost, logs, "viewer", "", 403, nil)
	send(http.MethodPost, claimPath, "agent2", "", 403, nil)
	submit := func(revision string) localruntime.ProjectLog {
		t.Helper()
		var job localruntime.ProjectLog
		send(http.MethodPost, logs, "admin", "", 201, &job)
		if job.Name != "site-app" || job.Status != "pending" || job.Version != "v1" || job.Revision != revision {
			t.Fatalf("request did not bind the current project: %+v", job)
		}
		return job
	}
	claim := func(job localruntime.ProjectLog) string {
		t.Helper()
		var reply struct {
			Work  *localruntime.ProjectLog
			Lease string
		}
		send(http.MethodPost, claimPath, "agent", "", 200, &reply)
		if reply.Work == nil || reply.Work.ID != job.ID || reply.Work.Revision != job.Revision || reply.Lease == "" {
			t.Fatalf("wrong claim: %+v", reply)
		}
		return reply.Lease
	}
	stale := submit(rev1)
	lease := claim(stale)
	lines := []provider.DiagnosticLine{{Time: time.Now().UTC(), Level: "error", Code: "connection_refused"}}
	receipt := func(lease, status string, lines []provider.DiagnosticLine) string {
		return workspaceJSON(t, map[string]any{"lease": lease, "status": status, "lines": lines})
	}
	report(3, rev2)
	send(http.MethodPut, results+stale.ID, "agent", receipt(lease, "ready", lines), 409, nil)
	send(http.MethodPut, results+stale.ID, "agent", receipt(lease, "unavailable", nil), 200, nil)
	job := submit(rev2)
	lease = claim(job)
	send(http.MethodPut, results+job.ID, "agent2", receipt(lease, "ready", lines), 403, nil)
	send(http.MethodPut, results+job.ID, "agent", receipt(strings.Repeat("x", 20), "ready", lines), 409, nil)
	diagnosticExec(t, db, "UPDATE cmp_local_project_logs SET lease_until=statement_timestamp()-interval '1 second' WHERE id=$1", job.ID)
	send(http.MethodPut, results+job.ID, "agent", receipt(lease, "ready", lines), 409, nil)
	newLease := claim(job)
	if lease == newLease {
		t.Fatal("reclaim reused the expired lease")
	}
	lease = newLease
	send(http.MethodPut, results+job.ID, "agent", receipt(lease, "ready", lines), 200, nil)
	send(http.MethodPut, results+job.ID, "agent", receipt(lease, "ready", lines), 200, nil)
	send(http.MethodGet, logs+"/"+job.ID, "viewer", "", 403, nil)
	diagnosticExec(t, db, "UPDATE cmp_memberships SET role='admin' WHERE tenant_id='tenant' AND project_id='project' AND principal_id='reviewer'")
	send(http.MethodGet, logs+"/"+job.ID, "reviewer", "", 404, nil)
	send(http.MethodGet, diagnosticsSite+"/native-projects/another/logs/"+job.ID, "admin", "", 404, nil)
	send(http.MethodGet, diagnosticsConnectorList+"/other/native-projects/site-app/logs/"+job.ID, "admin", "", 404, nil)
	var ready localruntime.ProjectLog
	send(http.MethodGet, logs+"/"+job.ID, "admin", "", 200, &ready)
	if ready.Status != "ready" || len(ready.Result) != 1 || ready.Result[0].Code != lines[0].Code {
		t.Fatalf("wrong diagnostic projection: %+v", ready)
	}
	pending := submit(rev2)
	diagnosticExec(t, db, "UPDATE cmp_memberships SET revision=revision+1 WHERE tenant_id='tenant' AND project_id='project' AND principal_id='admin'")
	send(http.MethodGet, logs+"/"+pending.ID, "admin", "", 404, nil)
	var idle struct{ Work *localruntime.ProjectLog }
	send(http.MethodPost, claimPath, "agent", "", 200, &idle)
	if idle.Work != nil {
		t.Fatal("request with a revoked membership revision was dispatched")
	}
	diagnosticExec(t, db, "UPDATE cmp_local_project_logs SET expires_at=statement_timestamp()-interval '1 second'")
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := localruntime.PruneProjectLogs(t.Context(), tx, "tenant", "project"); err != nil {
		t.Error(err)
		if rollbackErr := tx.Rollback(); rollbackErr != nil {
			t.Error(rollbackErr)
		}
		t.FailNow()
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM cmp_local_project_logs").Scan(&count); err != nil || count != 0 {
		t.Fatalf("expired diagnostic results were retained: %d %v", count, err)
	}
}
