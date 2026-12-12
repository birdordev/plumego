package apitest

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http/httptest"
	"strings"
	"testing"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestPodmanPreflightLeaseAndProjectBoundary(t *testing.T) {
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
	send := func(method, url, actor string, body any, status int, out any) {
		t.Helper()
		req := httptest.NewRequest(method, url, strings.NewReader(workspaceJSON(t, body)))
		if body == nil {
			req = httptest.NewRequest(method, url, nil)
		}
		req.Header.Set("Authorization", "Bearer "+tokens[actor])
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s as %s: status %d want %d: %s", method, url, actor, w.Code, status, w.Body)
		}
		if out != nil {
			testsupport.DecodeProjectData(t, w, out)
		}
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	const claimURL = editConnector + "/podman-preflight-claim"
	const preflights = editConnector + "/podman-preflights"
	send("POST", strings.TrimSuffix(editConnector, "/site"), "admin", localruntime.Registration{ID: "site", Agent: "agent"}, 201, nil)
	send("PUT", editConnector+"/observation", "agent", localruntime.Report{Sequence: 1}, 200, nil)

	generation := strings.Repeat("1", 64)
	targets := localruntime.PodmanTargets{"lab": {Generation: generation, Volumes: []string{"data"}}}
	input := localruntime.PodmanPreflightInput{ID: "00000000-0000-4000-8000-000000000001", Profile: "lab",
		Generation: generation, Action: "create-volume", Resource: "data"}
	send("POST", preflights, "admin", input, 409, nil)
	send("POST", claimURL, "agent", targets, 200, nil)
	wrong := input
	wrong.Resource = "not-registered"
	send("POST", preflights, "admin", wrong, 409, nil)
	send("POST", preflights, "admin", input, 201, nil)
	send("GET", preflights+"/"+input.ID, "reviewer", nil, 403, nil)
	type claim struct {
		Work  *localruntime.PodmanPreflightInput `json:"work"`
		Lease string                             `json:"lease"`
	}
	var initial, next claim
	send("POST", claimURL, "agent", targets, 200, &initial)
	if initial.Work == nil || *initial.Work != input || initial.Lease == "" {
		t.Fatalf("expected stable input in leased work")
	}
	send("POST", claimURL, "agent", targets, 200, &next)
	if next.Work != nil {
		t.Fatal("duplicate active lease")
	}
	exec(`UPDATE cmp_local_podman_preflights SET lease_until=statement_timestamp()-interval '1 second' WHERE id=$1`, input.ID)
	send("POST", claimURL, "agent", targets, 200, &next)
	if next.Work == nil || next.Lease == initial.Lease {
		t.Fatal("expired lease was not replaced")
	}
	send("PUT", preflights+"/"+input.ID+"/receipt", "agent", map[string]string{"lease": initial.Lease, "status": "ineligible"}, 409, nil)
	planFor := func(resource string) localruntime.OperationPlan {
		const kind = "site-podman-resource"
		baseline := strings.Repeat("2", 64)
		digest := sha256.Sum256([]byte(strings.Join([]string{kind, generation, baseline, input.Action, resource}, "\x00")))
		return localruntime.OperationPlan{Kind: kind, Target: input.Profile, Action: input.Action, Resource: resource,
			ArtifactSHA256: generation, BaselineSHA256: baseline, SHA256: hex.EncodeToString(digest[:])}
	}
	receipt := func(plan localruntime.OperationPlan) any {
		return map[string]any{"lease": next.Lease, "status": "ready", "plan": plan}
	}
	send("PUT", preflights+"/"+input.ID+"/receipt", "agent", receipt(planFor("wrong")), 409, nil)
	plan := planFor(input.Resource)
	send("PUT", preflights+"/"+input.ID+"/receipt", "agent", receipt(plan), 200, nil)
	send("PUT", preflights+"/"+input.ID+"/receipt", "agent", receipt(plan), 200, nil)
	exec(`UPDATE cmp_memberships SET revision=revision+1 WHERE principal_id='admin'`)
	send("GET", preflights+"/"+input.ID, "admin", nil, 404, nil)
	send("POST", preflights+"/"+input.ID+"/submit", "admin", map[string]string{"sha256": plan.SHA256}, 404, nil)

	input.ID = "00000000-0000-4000-8000-000000000002"
	send("POST", preflights, "admin", input, 201, nil)
	send("POST", claimURL, "agent", targets, 200, &next)
	if next.Work == nil || next.Work.ID != input.ID {
		t.Fatal("wrong requester revision was dispatched")
	}
	send("PUT", preflights+"/"+input.ID+"/receipt", "agent", receipt(plan), 200, nil)
	changed := localruntime.PodmanTargets{"lab": {Generation: strings.Repeat("3", 64), Volumes: []string{"data"}}}
	send("POST", claimURL, "agent", changed, 200, nil)
	var stale localruntime.PodmanPreflightState
	send("GET", preflights+"/"+input.ID, "admin", nil, 200, &stale)
	if stale.Status != "ineligible" || stale.Plan != nil {
		t.Fatal("replaced target configuration still displayed a usable plan")
	}
	send("POST", preflights+"/"+input.ID+"/submit", "admin", map[string]string{"sha256": plan.SHA256}, 409, nil)
	exec(`UPDATE cmp_local_podman_preflights SET expires_at=statement_timestamp()-interval '1 second' WHERE id=$1`, input.ID)
	send("GET", preflights+"/"+input.ID, "admin", nil, 404, nil)
	send("GET", editConnector+"/operations/"+input.ID, "admin", nil, 404, nil)
}
