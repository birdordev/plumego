package apitest

import (
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestAcceptanceLinuxHostServiceControl(t *testing.T) {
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
	const host = "linux-host:12345678-abcd-4321-8000-000000000001"
	const unit = "plumego-site-fixture.service"
	const operations = diagnosticsSite + "/operations"
	send("POST", diagnosticsConnectorList, "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	plan := localruntime.OperationPlan{Kind: "site-systemd", Resource: host, Source: unit,
		Target: "fixture", Version: "v1", Action: "start", SHA256: strings.Repeat("1", 64),
		ArtifactSHA256: strings.Repeat("2", 64), BaselineSHA256: strings.Repeat("3", 64)}
	startup := ""
	sendSnapshot := func(sequence int64, plan *localruntime.OperationPlan) {
		t.Helper()
		details := localruntime.HostDetails{}
		if plan != nil {
			details.ServiceControls = []localruntime.HostServiceControl{{
				ServiceState: delivery.ServiceState{Name: plan.Target, Unit: unit, Version: plan.Version, Active: "inactive",
					Detail: "dead", Startup: startup},
				Plans: []localruntime.OperationPlan{*plan},
			}}
		}
		resources := []localruntime.Resource{{Kind: "linux-host", Name: "fixture", ID: host, State: "running",
			Host: &details, Utilization: &localruntime.Utilization{Source: "linux-proc", MeasuredAt: time.Now().UTC(), WindowMS: 350}}}
		send("PUT", diagnosticsSite+"/observation", "agent",
			workspaceJSON(t, localruntime.Report{Sequence: sequence, Resources: &resources}), 200, nil)
	}
	submit := func(id, actor string, candidate localruntime.OperationPlan, status int) {
		t.Helper()
		send("POST", operations, actor, workspaceJSON(t, localruntime.OperationInput{ID: id, Plan: candidate}), status, nil)
	}
	review := func(id, actor, sha string, status int) {
		t.Helper()
		send("PUT", operations+"/"+id+"/review", actor,
			workspaceJSON(t, localruntime.OperationReview{Action: "approve", SHA256: sha}), status, nil)
	}
	claim := func(target bool) localruntime.OperationWork {
		t.Helper()
		path := diagnosticsSite + "/operation-claim"
		if target {
			path += "?mode=target"
		}
		var work localruntime.OperationWork
		send("POST", path, "agent", "", 200, &work)
		return work
	}

	sendSnapshot(1, &plan)
	submit("unprivileged", "viewer", plan, 403)
	forged := plan
	forged.BaselineSHA256 = strings.Repeat("d", 64)
	submit("forged", "admin", forged, 409)
	diagnosticExec(t, db, `UPDATE cmp_local_connectors SET observed_at=statement_timestamp()-interval '2 minutes' WHERE connector_id='site'`)
	submit("stale", "admin", plan, 409)
	sendSnapshot(2, &plan)
	submit("withdrawn", "admin", plan, 201)
	sendSnapshot(3, nil)
	review("withdrawn", "reviewer", plan.SHA256, 409)
	sendSnapshot(4, &plan)
	submit("service-start", "admin", plan, 201)
	review("service-start", "admin", plan.SHA256, 403)
	review("service-start", "reviewer", plan.SHA256, 200)
	if work := claim(false); work.Mode != "idle" {
		t.Fatalf("legacy claim accepted browser operation: %+v", work)
	}
	work := claim(true)
	if work.Mode != "execute" || work.Operation == nil || work.Operation.ID != "service-start" || work.Lease == "" {
		t.Fatalf("wrong approval claimed: %+v", work)
	}
	lease := func(value string) string {
		return workspaceJSON(t, map[string]string{"sha256": plan.SHA256, "lease": value})
	}
	path := operations + "/service-start"
	send("PUT", path+"/receipt", "agent", workspaceJSON(t, map[string]string{
		"sha256": plan.SHA256, "lease": work.Lease, "status": "succeeded", "state": "running",
	}), 409, nil)
	sendSnapshot(5, nil)
	send("POST", path+"/authorize", "agent", lease(work.Lease), 409, nil)
	diagnosticExec(t, db, `UPDATE cmp_local_operations SET claim_until=statement_timestamp()-interval '1 second'
		WHERE operation_id='service-start'`)
	work = claim(true)
	if work.Mode != "observe" || work.Operation == nil || work.Operation.ID != "service-start" || work.Operation.WriteAuthorizedAt != nil {
		t.Fatalf("lost write authorization was not picked up for reconciliation: %+v", work)
	}
	send("PUT", path+"/receipt", "agent", workspaceJSON(t, map[string]string{
		"sha256": plan.SHA256, "lease": work.Lease, "status": "rejected", "state": "service_not_dispatched",
	}), 200, nil)

	sendSnapshot(6, &plan)
	submit("service-start-again", "admin", plan, 201)
	review("service-start-again", "reviewer", plan.SHA256, 200)
	work = claim(true)
	if work.Mode != "execute" || work.Operation == nil || work.Operation.ID != "service-start-again" {
		t.Fatalf("wrong second operation claimed: %+v", work)
	}
	path = operations + "/service-start-again"
	send("POST", path+"/authorize", "agent", lease(work.Lease), 200, nil)
	var completed localruntime.Operation
	send("PUT", path+"/receipt", "agent", workspaceJSON(t, map[string]string{
		"sha256": plan.SHA256, "lease": work.Lease, "status": "succeeded", "state": "running",
	}), 200, &completed)
	if completed.Status != "succeeded" || completed.WriteAuthorizedAt == nil || completed.Receipt == nil ||
		completed.Receipt.State != "running" {
		t.Fatalf("wrong settlement: %+v", completed)
	}
	startup = "disabled"
	boot := plan
	boot.Action = delivery.ServiceEnableAtBoot
	boot.SHA256 = strings.Repeat("e", 64)
	sendSnapshot(7, &boot)
	submit("enable-startup", "admin", boot, 201)
	review("enable-startup", "reviewer", boot.SHA256, 200)
	work = claim(true)
	if work.Mode != "execute" || work.Operation == nil || work.Operation.ID != "enable-startup" {
		t.Fatalf("unexpected startup operation: %+v", work)
	}
	path = operations + "/enable-startup"
	send("POST", path+"/authorize", "agent",
		workspaceJSON(t, map[string]string{"sha256": boot.SHA256, "lease": work.Lease}), 200, nil)
	settleBoot := func(state string, status int) {
		t.Helper()
		send("PUT", path+"/receipt", "agent", workspaceJSON(t, map[string]string{
			"sha256": boot.SHA256, "lease": work.Lease, "status": "succeeded", "state": state,
		}), status, nil)
	}
	settleBoot("running", 409)
	settleBoot(delivery.ServiceBootDisabled, 409)
	settleBoot(delivery.ServiceBootEnabled, 200)
	startup = "enabled"
	boot.Action = delivery.ServiceDisableAtBoot
	boot.SHA256 = strings.Repeat("f", 64)
	sendSnapshot(8, &boot)
	submit("disable-startup", "admin", boot, 201)
	review("disable-startup", "reviewer", boot.SHA256, 200)
	work = claim(true)
	if work.Mode != "execute" || work.Operation == nil || work.Operation.ID != "disable-startup" {
		t.Fatalf("unexpected startup operation: %+v", work)
	}
	path = operations + "/disable-startup"
	send("POST", path+"/authorize", "agent",
		workspaceJSON(t, map[string]string{"sha256": boot.SHA256, "lease": work.Lease}), 200, nil)
	settleBoot("stopped", 409)
	settleBoot(delivery.ServiceBootDisabled, 200)
}
