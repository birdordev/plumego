package apitest

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestNativeProjectGatewayCutoverApproval(t *testing.T) {
	path := os.Getenv("CMP_TEST_PROJECT_GATEWAY_PLAN")
	if path == "" {
		t.Skip("CMP_TEST_PROJECT_GATEWAY_PLAN is unset")
	}
	var plan localruntime.OperationPlan
	if err := delivery.DecodeFile(path, &plan); err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Target  json.RawMessage
		Origins []delivery.GatewayProjectOrigin `json:"project_origins"`
	}
	if err := json.Unmarshal([]byte(plan.Manifest), &manifest); err != nil || len(manifest.Origins) != 1 {
		t.Fatalf("invalid live project gateway plan: %v", err)
	}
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
	send := func(method, path, actor string, value any, status int, out any) {
		t.Helper()
		raw := ""
		if value != nil {
			raw = workspaceJSON(t, value)
		}
		req := httptest.NewRequest(method, path, strings.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+tokens[actor])
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		app.ServeHTTP(res, req)
		if res.Code != status {
			t.Fatalf("%s %s as %s: got %d want %d: %s", method, path, actor, res.Code, status, res.Body)
		}
		if out != nil {
			testsupport.DecodeProjectData(t, res, out)
		}
	}
	const id = "00000000-0000-4000-8000-000000000113"
	const preflight = editConnector + "/gateway-release-preflights"
	const claimPreflight = editConnector + "/gateway-release-preflight-claim"
	const op = editConnector + "/operations/" + id
	key := composeFixtureDigest(strings.Join([]string{"gateway-release", plan.Target, plan.Version}, "\x00"))
	targets := map[string]json.RawMessage{key: manifest.Target}
	send("POST", strings.TrimSuffix(editConnector, "/site"), "admin", localruntime.Registration{ID: "site", Agent: "agent"}, 201, nil)
	send("PUT", editConnector+"/observation", "agent", localruntime.Report{Sequence: 1}, 200, nil)
	send("POST", claimPreflight, "agent", targets, 200, nil)
	send("POST", preflight, "admin", map[string]string{"id": id, "profile": key, "generation": plan.ArtifactSHA256}, 201, nil)
	var preflightWork struct{ Lease string }
	send("POST", claimPreflight, "agent", targets, 200, &preflightWork)
	if preflightWork.Lease == "" {
		t.Fatal("missing gateway preflight lease")
	}
	receipt := map[string]any{"lease": preflightWork.Lease, "status": "ready", "plan": plan}
	tampered := plan
	revision := manifest.Origins[0].RevisionSHA256
	tampered.Manifest = strings.Replace(plan.Manifest, revision, composeFixtureDigest("different invocation"), 1)
	receipt["plan"] = tampered
	send("PUT", preflight+"/"+id+"/receipt", "agent", receipt, 400, nil)
	receipt["plan"] = plan
	send("PUT", preflight+"/"+id+"/receipt", "agent", receipt, 200, nil)
	send("POST", preflight+"/"+id+"/submit", "admin", map[string]string{"sha256": plan.SHA256}, 201, nil)
	review := localruntime.OperationReview{Action: "approve", SHA256: plan.SHA256}
	send("PUT", op+"/review", "admin", review, 403, nil)
	send("PUT", op+"/review", "reviewer", review, 200, nil)
	var work localruntime.OperationWork
	send("POST", editConnector+"/operation-claim?mode=target", "agent", nil, 200, &work)
	if work.Mode != "execute" || work.Operation == nil || work.Operation.ID != id || work.Lease == "" {
		t.Fatal("missing gateway execution lease")
	}
	lease := map[string]string{"lease": work.Lease, "sha256": plan.SHA256}
	reverted := map[string]string{"lease": work.Lease, "sha256": plan.SHA256, "status": "rejected", "state": "gateway_release_reverted"}
	send("PUT", op+"/receipt", "agent", reverted, 409, nil)
	send("POST", op+"/authorize", "agent", lease, 200, nil)
	diagnosticExec(t, db, `UPDATE cmp_local_operations SET claim_until=clock_timestamp()-interval '1 second'
		WHERE (tenant_id,project_id,connector_id,operation_id)=('tenant','project','site',$1)`, id)
	var observation localruntime.OperationWork
	send("POST", editConnector+"/operation-claim?mode=target", "agent", nil, 200, &observation)
	if observation.Mode != "observe" || observation.Operation == nil || observation.Operation.ID != id || observation.Lease == "" || observation.Lease == work.Lease {
		t.Fatal("missing replacement observation lease")
	}
	send("PUT", op+"/receipt", "agent", reverted, 409, nil)
	reverted["lease"] = observation.Lease
	send("POST", op+"/authorize", "agent", map[string]string{"lease": observation.Lease, "sha256": plan.SHA256}, 409, nil)
	var finished localruntime.Operation
	send("PUT", op+"/receipt", "agent", reverted, 200, &finished)
	if finished.Status != "rejected" || finished.Receipt == nil || finished.Receipt.State != reverted["state"] {
		t.Fatalf("unexpected cutover result: %+v", finished)
	}
	send("PUT", op+"/receipt", "agent", reverted, 200, nil)
}
