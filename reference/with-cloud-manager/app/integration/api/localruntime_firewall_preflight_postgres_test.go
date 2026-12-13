package apitest

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestFirewallBrowserApprovalAndFinalReceipt(t *testing.T) {
	db := dbtest.Open(t)
	if err := cloudapp.MigrateCloudManagerSchema(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	tokens := seedWorkspaceEditActors(t, db)
	app, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Prepare(); err != nil {
		t.Fatal(err)
	}
	send := func(method, path, actor string, body any, want int, out any) {
		t.Helper()
		req := httptest.NewRequest(method, path, nil)
		if body != nil {
			req = httptest.NewRequest(method, path, strings.NewReader(workspaceJSON(t, body)))
		}
		req.Header.Set("Authorization", "Bearer "+tokens[actor])
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s %s as %s returned %d, want %d: %s", method, path, actor, rec.Code, want, rec.Body)
		}
		if out != nil {
			testsupport.DecodeProjectData(t, rec, out)
		}
	}
	plan := firewallApprovalFixture(t)
	key := composeFixtureDigest("firewall\x00" + plan.Target + "\x00" + plan.Version)
	var manifest struct{ Target json.RawMessage }
	if err := json.Unmarshal([]byte(plan.Manifest), &manifest); err != nil {
		t.Fatal(err)
	}
	var target struct{ Generation string }
	if err := json.Unmarshal(manifest.Target, &target); err != nil {
		t.Fatal(err)
	}
	targets := map[string]json.RawMessage{key: manifest.Target}
	empty := map[string]string{}
	const preflight = editConnector + "/firewall-preflights"
	const claimURL = editConnector + "/firewall-preflight-claim"
	const operations = editConnector + "/operations"
	const leasePath = editConnector + "/operation-claim?mode=target"
	send("POST", strings.TrimSuffix(editConnector, "/site"), "admin", localruntime.Registration{ID: "site", Agent: "agent"}, 201, nil)
	send("PUT", editConnector+"/observation", "agent", localruntime.Report{Sequence: 1}, 200, nil)
	send("GET", editConnector+"/firewall-targets", "viewer", nil, 403, nil)
	for _, tc := range []struct{ id, state, status string }{
		{"00000000-0000-4000-8000-000000000041", "firewall_confirmed", "succeeded"},
		{"00000000-0000-4000-8000-000000000042", "firewall_reverted", "rejected"},
	} {
		item := preflight + "/" + tc.id
		op := operations + "/" + tc.id
		input := map[string]string{"id": tc.id, "profile": key, "generation": target.Generation}
		send("POST", claimURL, "agent", targets, 200, nil)
		send("POST", preflight, "admin", input, 201, nil)
		var claim struct {
			Work  map[string]string
			Lease string
		}
		send("POST", claimURL, "agent", targets, 200, &claim)
		if claim.Work["id"] != tc.id || claim.Lease == "" {
			t.Fatal("missing preflight lease")
		}
		send("PUT", item+"/receipt", "agent", map[string]any{"lease": claim.Lease, "status": "ready", "plan": plan}, 200, nil)
		send("POST", operations, "admin", localruntime.OperationInput{ID: tc.id, Plan: plan}, 400, nil)
		send("POST", item+"/submit", "admin", map[string]string{"sha256": plan.SHA256}, 201, nil)
		review := localruntime.OperationReview{Action: "approve", SHA256: plan.SHA256}
		send("PUT", op+"/review", "admin", review, 403, nil)
		send("POST", claimURL, "agent", empty, 200, nil)
		send("PUT", op+"/review", "reviewer", review, 409, nil)
		send("POST", claimURL, "agent", targets, 200, nil)
		send("PUT", op+"/review", "reviewer", review, 200, nil)
		var work localruntime.OperationWork
		send("POST", leasePath, "agent", nil, 200, &work)
		if work.Mode != "execute" || work.Operation == nil || work.Operation.ID != tc.id || work.Lease == "" {
			t.Fatal("writer did not receive the approved plan")
		}
		lease := map[string]string{"lease": work.Lease, "sha256": plan.SHA256}
		guarded := map[string]string{"lease": work.Lease, "sha256": plan.SHA256, "status": "uncertain", "state": "guarded"}
		send("PUT", op+"/receipt", "agent", guarded, 409, nil)
		send("POST", claimURL, "agent", empty, 200, nil)
		send("POST", op+"/authorize", "agent", lease, 409, nil)
		send("POST", claimURL, "agent", targets, 200, nil)
		send("POST", op+"/authorize", "agent", lease, 200, nil)
		send("PUT", op+"/receipt", "agent", map[string]string{"lease": work.Lease, "sha256": plan.SHA256,
			"status": "succeeded", "state": "guarded"}, 409, nil)
		var interim localruntime.Operation
		send("PUT", op+"/receipt", "agent", guarded, 200, &interim)
		if interim.Status != "uncertain" || interim.Receipt == nil || interim.Receipt.State != "guarded" {
			t.Fatalf("application was reported as terminal: %+v", interim)
		}
		send("PUT", op+"/receipt", "agent", guarded, 200, nil)
		if _, err := db.ExecContext(t.Context(), `UPDATE cmp_local_operations SET observe_after=clock_timestamp()-interval '1 second' WHERE operation_id=$1`, tc.id); err != nil {
			t.Fatal(err)
		}
		send("POST", claimURL, "agent", empty, 200, nil)
		var observe localruntime.OperationWork
		send("POST", leasePath, "agent", nil, 200, &observe)
		if observe.Mode != "observe" || observe.Operation == nil || observe.Operation.ID != tc.id || observe.Lease == work.Lease {
			t.Fatal("pending guard did not receive an independent readback lease")
		}
		settle := map[string]string{"lease": work.Lease, "sha256": plan.SHA256, "status": tc.status, "state": tc.state}
		send("PUT", op+"/receipt", "agent", settle, 409, nil)
		settle["lease"] = observe.Lease
		var final localruntime.Operation
		send("PUT", op+"/receipt", "agent", settle, 200, &final)
		if final.Status != tc.status || final.Receipt == nil || final.Receipt.State != tc.state {
			t.Fatalf("unexpected terminal receipt: %+v", final)
		}
	}
}

func firewallApprovalFixture(t *testing.T) localruntime.OperationPlan {
	t.Helper()
	if path := os.Getenv("CMP_TEST_FIREWALL_BROWSER_PLAN_FILE"); path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var plan localruntime.OperationPlan
		if err := json.Unmarshal(raw, &plan); err != nil {
			t.Fatal(err)
		}
		return plan
	}
	plan := localruntime.OperationPlan{Kind: "site-firewall", Target: "edge", Version: "v1", Action: "apply",
		ArtifactSHA256: strings.Repeat("a", 64), BaselineSHA256: strings.Repeat("b", 64)}
	plan.Manifest = `{"target":{"name":"edge","version":"v1","generation":"` + strings.Repeat("c", 64) + `"},"intent_sha256":"` +
		strings.Repeat("d", 64) + `","summary":{"host_sha256":"` + strings.Repeat("e", 64) +
		`","current_rules":0,"protected_tcp":[18881],"block":[{"source":"198.18.42.2/32","protocol":"tcp","port":18882}],"rollback_seconds":30}}`
	plan.SHA256 = composeFixtureDigest(strings.Join([]string{"firewall-console-v1", plan.Target, plan.Version,
		plan.Action, plan.ArtifactSHA256, plan.BaselineSHA256, plan.Manifest}, "\x00"))
	return plan
}
