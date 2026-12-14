package apitest

import (
	"crypto/sha256"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestAcceptanceLinuxHostProcessTermination(t *testing.T) {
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
	const operations = diagnosticsSite + "/operations"
	const host = "linux-host:12345678-abcd-4321-8000-000000000001"
	planFor := func(ticks int64) localruntime.OperationPlan {
		p := localruntime.OperationPlan{Kind: "site-process", Action: "terminate", Target: "worker", Resource: host,
			Version: "405", Size: ticks, Generation: strings.Repeat("a", 64), ArtifactSHA256: strings.Repeat("b", 64)}
		p.SHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join([]string{p.Kind, p.Resource, p.Action, p.Target, p.Version,
			strconv.FormatInt(p.Size, 10), p.Generation, p.ArtifactSHA256}, "\x00"))))
		return p
	}
	publish := func(sequence int64, plan localruntime.OperationPlan) {
		t.Helper()
		resources := []localruntime.Resource{{ID: host, Kind: "linux-host", Name: "fixture", State: "running",
			Host: &localruntime.HostDetails{Processes: &localruntime.HostProcessSnapshot{State: "complete",
				Items: []localruntime.HostProcess{{PID: 405, StartTicks: plan.Size, Name: "worker", State: "S", Threads: 2, Termination: &plan}}}},
			Utilization: &localruntime.Utilization{Source: "linux-proc", MeasuredAt: time.Now().UTC(), WindowMS: 350},
		}}
		send("PUT", diagnosticsSite+"/observation", "agent",
			workspaceJSON(t, localruntime.Report{Sequence: sequence, Resources: &resources}), 200, nil)
	}
	send("POST", diagnosticsConnectorList, "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	plan := planFor(18)
	publish(1, plan)
	submit := func(id, actor string, plan localruntime.OperationPlan, code int) {
		t.Helper()
		send("POST", operations, actor, workspaceJSON(t, localruntime.OperationInput{ID: id, Plan: plan}), code, nil)
	}
	review := func(id, actor, sha string, code int) {
		t.Helper()
		send("PUT", operations+"/"+id+"/review", actor,
			workspaceJSON(t, localruntime.OperationReview{Action: "approve", SHA256: sha}), code, nil)
	}
	submit("viewer", "viewer", plan, 403)
	submit("reused", "admin", planFor(17), 409)
	submit("first", "admin", plan, 201)
	review("first", "admin", plan.SHA256, 403)
	review("first", "reviewer", plan.SHA256, 200)
	var work localruntime.OperationWork
	send("POST", diagnosticsSite+"/operation-claim", "agent", "", 200, &work)
	if work.Mode != "idle" {
		t.Fatal("non-leased worker could claim process termination")
	}
	send("POST", diagnosticsSite+"/operation-claim?mode=target", "agent", "", 200, &work)
	if work.Mode != "execute" || work.Operation == nil || work.Operation.ID != "first" || work.Lease == "" {
		t.Fatalf("invalid claimed operation: %+v", work)
	}
	path := operations + "/first"
	auth := func(code int) {
		t.Helper()
		send("POST", path+"/authorize", "agent", workspaceJSON(t, map[string]string{
			"sha256": plan.SHA256, "lease": work.Lease,
		}), code, nil)
	}
	receipt := func(status, state string, code int) {
		t.Helper()
		send("PUT", path+"/receipt", "agent", workspaceJSON(t, map[string]string{
			"sha256": plan.SHA256, "lease": work.Lease, "status": status, "state": state,
		}), code, nil)
	}
	receipt("succeeded", "process_terminated", 409)
	next := planFor(19)
	publish(2, next)
	auth(409)
	diagnosticExec(t, db, `UPDATE cmp_local_operations SET claim_until=statement_timestamp()-interval '1 second'
		WHERE operation_id='first'`)
	send("POST", diagnosticsSite+"/operation-claim?mode=target", "agent", "", 200, &work)
	if work.Mode != "observe" || work.Operation == nil || work.Operation.WriteAuthorizedAt != nil {
		t.Fatalf("wrong reconciliation: %+v", work)
	}
	receipt("rejected", "process_not_dispatched", 200)
	plan = next
	submit("second", "admin", plan, 201)
	review("second", "reviewer", plan.SHA256, 200)
	send("POST", diagnosticsSite+"/operation-claim?mode=target", "agent", "", 200, &work)
	if work.Mode != "execute" || work.Operation == nil || work.Operation.ID != "second" {
		t.Fatalf("wrong approved process claim: %+v", work)
	}
	path = operations + "/second"
	auth(200)
	receipt("succeeded", "stopped", 409)
	receipt("succeeded", "process_terminated", 200)
}
