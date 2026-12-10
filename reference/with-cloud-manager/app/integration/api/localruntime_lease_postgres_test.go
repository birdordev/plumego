package apitest

import (
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/localruntime"
)

func assertTargetOperationLeases(t *testing.T, db *sql.DB, send func(string, string, string, string, int, any) string) {
	t.Helper()
	const list = "/v1/tenants/tenant/projects/project/local-connectors"
	const target = list + "/lease-connector"
	const claim = target + "/operation-claim"
	const ops = target + "/operations"
	send("POST", list, "admin", `{"id":"lease-connector","agent":"lease-agent"}`, 201, nil)
	submit := func(id, kind, dest, action string) {
		t.Helper()
		plan := localruntime.OperationPlan{Kind: kind, Target: dest, Action: action, Version: "v1",
			SHA256: strings.Repeat("a", 64), ArtifactSHA256: strings.Repeat("b", 64)}
		switch kind {
		case "site-postgres-stream-restore":
			plan.BaselineSHA256 = strings.Repeat("c", 64)
		case "colima-profile":
			plan.Version = ""
		}
		input, err := json.Marshal(localruntime.OperationInput{ID: id, Plan: plan})
		if err != nil {
			t.Fatal(err)
		}
		send("POST", ops, "admin", string(input), 201, nil)
		send("PUT", ops+"/"+id+"/review", "reviewer", `{"action":"approve","sha256":"`+plan.SHA256+`"}`, 200, nil)
	}
	submit("east-restore", "site-postgres-stream-restore", "east", "restore")
	submit("east-web", "compose", "east", "start")
	submit("west-web", "compose", "west", "start")
	submit("vm-exclusive", "colima-profile", "staging", "start")
	fetch := func(mode, operation string) localruntime.OperationWork {
		t.Helper()
		var result localruntime.OperationWork
		send("POST", claim+"?mode=target", "lease-agent", "", 200, &result)
		if result.Mode != mode || (operation != "" && (result.Operation == nil || result.Operation.ID != operation || len(result.Lease) != 26)) ||
			(operation == "" && (result.Operation != nil || result.Lease != "")) {
			t.Fatalf("unexpected target claim, mode=%s expected operation=%s", result.Mode, operation)
		}
		return result
	}
	east := fetch("execute", "east-restore")
	west := fetch("execute", "west-web")
	fetch("idle", "")
	// 同目标发布被恢复锁住，独立项目可以进入执行。
	var serial localruntime.OperationWork
	send("POST", claim, "lease-agent", "", 200, &serial)
	if serial.Mode != "idle" {
		t.Fatal("legacy agent acquired an operation while a target lease was active")
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	authPayload := func(work localruntime.OperationWork, lease string) string {
		return `{"sha256":"` + work.Operation.Plan.SHA256 + `","lease":"` + lease + `"}`
	}
	eastURL := ops + "/east-restore"
	send("POST", eastURL+"/authorize", "lease-agent", authPayload(east, west.Lease), 409, nil)
	send("POST", eastURL+"/renew", "lease-agent", authPayload(east, ""), 400, nil)
	send("POST", ops+"/west-web/renew", "lease-agent", authPayload(west, west.Lease), 409, nil)
	var dispatched localruntime.Operation
	send("POST", eastURL+"/authorize", "lease-agent", authPayload(east, east.Lease), 200, &dispatched)
	if dispatched.WriteAuthorizedAt == nil || dispatched.RunUntil == nil || dispatched.ClaimUntil == nil {
		t.Fatal("authorized dispatch did not persist its timestamps")
	}
	if body := send("GET", eastURL, "viewer", "", 200, nil); strings.Contains(body, east.Lease) {
		t.Fatal("operation history disclosed a live lease")
	}
	exec(`UPDATE cmp_local_operations SET approved_until=clock_timestamp()-interval '1 second',
		claim_until=clock_timestamp()+interval '35 seconds' WHERE connector_id='lease-connector' AND operation_id='east-restore'`)
	var renewed localruntime.Operation
	send("POST", eastURL+"/renew", "lease-agent", authPayload(east, east.Lease), 200, &renewed)
	if renewed.ClaimUntil == nil || renewed.ClaimUntil.Before(time.Now().Add(2*time.Minute)) {
		t.Fatal("restore lease was not renewed past the shortened execution window")
	}
	send("POST", eastURL+"/authorize", "lease-agent", authPayload(east, east.Lease), 409, nil)
	exec(`UPDATE cmp_memberships SET active=false WHERE principal_id='reviewer'`)
	send("POST", eastURL+"/renew", "lease-agent", authPayload(east, east.Lease), 403, nil)
	exec(`UPDATE cmp_memberships SET active=true WHERE principal_id='reviewer'`)
	exec(`UPDATE cmp_local_operations SET claim_until=clock_timestamp()-interval '1 second'
		WHERE connector_id='lease-connector' AND operation_id='east-restore'`)
	send("POST", eastURL+"/renew", "lease-agent", authPayload(east, east.Lease), 409, nil)
	receipt := func(work localruntime.OperationWork, state string) string {
		return `{"sha256":"` + work.Operation.Plan.SHA256 + `","lease":"` + work.Lease + `","status":"succeeded","state":"` + state + `"}`
	}
	submit("north-web", "compose", "north", "start")
	observed := fetch("observe", "east-restore")
	send("POST", eastURL+"/authorize", "lease-agent", authPayload(observed, observed.Lease), 409, nil)
	send("PUT", eastURL+"/receipt", "lease-agent", receipt(east, "restored"), 409, nil)

	north := fetch("execute", "north-web")
	send("PUT", ops+"/north-web/receipt", "lease-agent", receipt(north, "running"), 200, nil)
	send("PUT", eastURL+"/receipt", "lease-agent", receipt(observed, "restored"), 200, nil)
	next := fetch("execute", "east-web")
	send("PUT", ops+"/east-web/receipt", "lease-agent", receipt(next, "running"), 200, nil)
	send("PUT", ops+"/west-web/receipt", "lease-agent", receipt(west, "running"), 200, nil)
	vm := fetch("execute", "vm-exclusive")
	send("DELETE", target, "admin", "", 200, nil)
	send("POST", ops+"/vm-exclusive/authorize", "lease-agent", authPayload(vm, vm.Lease), 403, nil)
}
