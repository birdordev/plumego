package apitest

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestAcceptancePostgresCatalogPages(t *testing.T) {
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
	send("POST", diagnosticsConnectorList, "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	send("POST", diagnosticsConnectorList, "admin", `{"id":"other","agent":"agent2"}`, 201, nil)

	base := diagnosticsSite + "/postgres-catalog"
	publish := func(sequence int64, generation string) {
		t.Helper()
		items := []localruntime.Resource{{ID: "postgres-instance/main", Name: "main", Kind: "postgres-instance", State: "running",
			PostgresInventory: &localruntime.PostgresInventory{Status: "observed", Generation: generation, CheckedAt: time.Now().UTC(),
				Instance: &localruntime.PostgresInstanceInventory{Version: 180004, Databases: []localruntime.PostgresDatabase{}}}}}
		send("PUT", diagnosticsSite+"/observation", "agent", workspaceJSON(t, localruntime.Report{Sequence: sequence, Resources: &items}), 200, nil)
	}
	publish(1, strings.Repeat("a", 64))
	type read struct {
		ID     string
		Status string
		Page   *struct {
			Databases []localruntime.PostgresDatabase
			More      bool
		}
	}
	request := func(input map[string]string, actor string, status int) read {
		t.Helper()
		var job read
		if status == 201 {
			send("POST", base+"/reads", actor, workspaceJSON(t, input), status, &job)
		} else {
			send("POST", base+"/reads", actor, workspaceJSON(t, input), status, nil)
		}
		return job
	}
	type claim struct {
		Work *struct{ ID, Lease, Filter, After string }
	}
	pop := func() claim {
		t.Helper()
		var job claim
		send("POST", base+"/claim", "agent", "", 200, &job)
		if job.Work == nil {
			t.Fatal("connector did not claim requested page")
		}
		return job
	}
	receipt := func(job claim, rows []localruntime.PostgresDatabase, more bool, status int) {
		t.Helper()
		body := workspaceJSON(t, map[string]any{"lease": job.Work.Lease, "status": "ready",
			"page": map[string]any{"databases": rows, "more": more}})
		send("PUT", base+"/receipts/"+job.Work.ID, "agent", body, status, nil)
	}

	first := request(map[string]string{"instance": "main", "filter": "db_"}, "viewer", 201)
	send("GET", base+"/reads/"+first.ID, "admin", "", 404, nil)
	send("GET", strings.Replace(base, "/projects/project/", "/projects/restricted/", 1)+"/reads/"+first.ID, "viewer", "", 403, nil)
	send("POST", base+"/claim", "agent2", "", 403, nil)
	job := pop()
	if job.Work.ID != first.ID || job.Work.After != "" || job.Work.Filter != "db_" {
		t.Fatalf("wrong first claim: %+v", job.Work)
	}
	diagnosticExec(t, db, `UPDATE cmp_local_postgres_catalog_reads SET lease_until=statement_timestamp()-interval '1 second' WHERE id=$1`, first.ID)
	nextLease := pop()
	if nextLease.Work.Lease == job.Work.Lease {
		t.Fatal("task reused expired lease")
	}
	var rows []localruntime.PostgresDatabase
	for i := range 50 {
		rows = append(rows, localruntime.PostgresDatabase{OID: uint32(i + 1), Name: fmt.Sprintf("db_%02d", i),
			Owner: "owner", AcceptsConnections: true, ConnectionLimit: -1})
	}
	receipt(job, rows, true, 409)
	receipt(nextLease, rows, true, 200)
	receipt(nextLease, rows, true, 200)
	send("GET", base+"/reads/"+first.ID, "viewer", "", 200, &first)
	if first.Page == nil || len(first.Page.Databases) != 50 || !first.Page.More {
		t.Fatalf("first page lost its pagination metadata: %+v", first)
	}
	request(map[string]string{"instance": "main", "filter": "other", "previous": first.ID}, "viewer", 409)
	request(map[string]string{"instance": "main", "filter": "db_", "previous": first.ID}, "admin", 409)
	second := request(map[string]string{"instance": "main", "filter": "db_", "previous": first.ID}, "viewer", 201)
	secondLease := pop()
	if secondLease.Work.ID != second.ID || secondLease.Work.After != "db_49" {
		t.Fatalf("wrong continuation: %+v", secondLease.Work)
	}
	receipt(secondLease, rows[49:], false, 400)
	receipt(secondLease, []localruntime.PostgresDatabase{{OID: 51, Name: "db_50", Owner: "owner"}}, false, 200)
	request(map[string]string{"instance": "main", "filter": "db_", "previous": second.ID}, "viewer", 409)
	publish(2, strings.Repeat("b", 64))
	send("GET", base+"/reads/"+first.ID, "viewer", "", 404, nil)
	request(map[string]string{"instance": "main", "filter": "db_", "previous": first.ID}, "viewer", 409)
	waiting := request(map[string]string{"instance": "main"}, "viewer", 201)
	old := pop()
	publish(3, strings.Repeat("c", 64))
	receipt(old, rows[:1], false, 409)
	send("GET", base+"/reads/"+waiting.ID, "viewer", "", 404, nil)
	waiting = request(map[string]string{"instance": "main"}, "viewer", 201)
	reassigned := pop()
	diagnosticExec(t, db, `UPDATE cmp_memberships SET revision=revision+1 WHERE principal_id='viewer'`)
	receipt(reassigned, rows[:1], false, 409)
	send("GET", base+"/reads/"+waiting.ID, "viewer", "", 404, nil)
}
