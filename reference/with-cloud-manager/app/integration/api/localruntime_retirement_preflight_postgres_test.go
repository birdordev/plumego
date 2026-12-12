package apitest

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestGatewayRetirementPreflightApproval(t *testing.T) {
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
		req := httptest.NewRequest(method, url, nil)
		if body != nil {
			req = httptest.NewRequest(method, url, strings.NewReader(workspaceJSON(t, body)))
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

	const claimURL = editConnector + "/retirement-preflight-claim"
	const preflights = editConnector + "/retirement-preflights"
	const operations = editConnector + "/operations"
	const targetURL = editConnector + "/retirement-targets"
	send("POST", strings.TrimSuffix(editConnector, "/site"), "admin", localruntime.Registration{ID: "site", Agent: "agent"}, 201, nil)
	send("PUT", editConnector+"/observation", "agent", localruntime.Report{Sequence: 1}, 200, nil)

	now := time.Now().UTC().Truncate(time.Second)
	minimum := now.Add(24 * time.Hour)
	site := delivery.GatewayRetirementTarget{Name: "ingress", Version: "v2", Generation: strings.Repeat("1", 64),
		Application: "website", Release: "v1", Domains: []string{"site.example.test"}, ReclaimRuntime: true, MinProtectUntil: &minimum,
		RecoveryPoints: []delivery.GatewayRecoveryOption{
			{ID: "point-a", SHA256: strings.Repeat("a", 64), WindowEnd: now},
			{ID: "point-b", SHA256: strings.Repeat("b", 64), WindowEnd: now},
		}}
	targets := localruntime.RetirementTargets{site.Key(): site}
	input := localruntime.RetirementPreflightInput{ID: "00000000-0000-4000-8000-000000000011", Profile: site.Key(),
		GatewayRetirementSelection: delivery.GatewayRetirementSelection{Generation: site.Generation,
			RecoveryPoint: "point-b", RecoverySHA: site.RecoveryPoints[1].SHA256, ProtectUntil: minimum.Add(time.Hour)}}

	send("POST", preflights, "admin", input, 409, nil)
	send("POST", claimURL, "admin", targets, 403, nil)
	send("POST", claimURL, "agent", targets, 200, nil)
	send("GET", targetURL, "viewer", nil, 403, nil)
	var published localruntime.RetirementTargets
	send("GET", targetURL, "admin", nil, 200, &published)
	if len(published) != 1 || len(published[site.Key()].RecoveryPoints) != 2 {
		t.Fatalf("unexpected recovery point catalog: %#v", published)
	}
	wrong := input
	wrong.RecoveryPoint = "not-registered"
	send("POST", preflights, "admin", wrong, 409, nil)
	wrong = input
	wrong.ProtectUntil = minimum.Add(-time.Second)
	send("POST", preflights, "admin", wrong, 409, nil)

	type claim struct {
		Work  *localruntime.RetirementPreflightInput `json:"work"`
		Lease string                                 `json:"lease"`
	}
	start := func(input localruntime.RetirementPreflightInput) claim {
		t.Helper()
		send("POST", preflights, "admin", input, 201, nil)
		send("POST", preflights, "admin", input, 201, nil)
		send("GET", preflights+"/"+input.ID, "reviewer", nil, 403, nil)
		var work claim
		send("POST", claimURL, "agent", targets, 200, &work)
		if work.Work == nil || work.Work.ID != input.ID || !work.Work.ProtectUntil.Equal(input.ProtectUntil) ||
			work.Work.RecoverySHA != input.RecoverySHA || work.Lease == "" {
			t.Fatal("claim did not preserve the selected recovery point and protection deadline")
		}
		return work
	}
	planFor := func(input localruntime.RetirementPreflightInput, domains []string) localruntime.OperationPlan {
		t.Helper()
		body, err := json.Marshal(delivery.GatewayRetirementManifest{Application: site.Application, Release: site.Release,
			Domains: domains, RecoveryPoint: input.RecoveryPoint, RecoverySHA: input.RecoverySHA, ProtectUntil: input.ProtectUntil,
			Reclaim: true, CatalogGeneration: input.Generation})
		if err != nil {
			t.Fatal(err)
		}
		plan := localruntime.OperationPlan{Kind: "site-gateway", Action: "retire", Target: site.Name, Version: site.Version,
			ArtifactSHA256: input.RecoverySHA, BaselineSHA256: strings.Repeat("f", 64), Manifest: string(body)}
		plan.SHA256 = delivery.GatewayRetirementFingerprint(plan.Target, plan.Version, plan.ArtifactSHA256, plan.BaselineSHA256, plan.Manifest)
		return plan
	}
	work := start(input)
	exec(`UPDATE cmp_local_retirement_preflights SET lease_until=statement_timestamp()-interval '1 second' WHERE id=$1`, input.ID)
	var retry claim
	send("POST", claimURL, "agent", targets, 200, &retry)
	if retry.Work == nil || retry.Lease == work.Lease {
		t.Fatal("missing new lease for expired preflight")
	}
	postReceipt := func(id, lease string, plan localruntime.OperationPlan, status int) {
		t.Helper()
		send("PUT", preflights+"/"+id+"/receipt", "agent", map[string]any{"lease": lease, "status": "ready", "plan": plan}, status, nil)
	}
	postReceipt(input.ID, work.Lease, planFor(input, site.Domains), 409)
	postReceipt(input.ID, retry.Lease, planFor(input, []string{"other.example.test"}), 409)
	wrong = input
	wrong.ProtectUntil = minimum
	postReceipt(input.ID, retry.Lease, planFor(wrong, site.Domains), 409)

	plan := planFor(input, site.Domains)
	postReceipt(input.ID, retry.Lease, plan, 200)
	postReceipt(input.ID, retry.Lease, plan, 200)
	send("POST", operations, "admin", localruntime.OperationInput{ID: input.ID, Plan: plan}, 400, nil)
	var state localruntime.ConnectorPreflightState
	send("GET", preflights+"/"+input.ID, "admin", nil, 200, &state)
	if state.Status != "ready" || state.Plan == nil || *state.Plan != plan {
		t.Fatal("requester did not receive the exact plan")
	}
	submit := func(input localruntime.RetirementPreflightInput, sha string, status int) {
		t.Helper()
		send("POST", preflights+"/"+input.ID+"/submit", "admin", map[string]string{"sha256": sha}, status, nil)
	}
	submit(input, strings.Repeat("c", 64), 409)
	submit(input, plan.SHA256, 201)
	submit(input, plan.SHA256, 201)
	review := localruntime.OperationReview{Action: "approve", SHA256: plan.SHA256}
	send("PUT", operations+"/"+input.ID+"/review", "admin", review, 403, nil)
	exec(`UPDATE cmp_local_connectors SET retirement_targets_at=statement_timestamp()-interval '46 seconds'`)
	send("PUT", operations+"/"+input.ID+"/review", "reviewer", review, 409, nil)
	exec(`UPDATE cmp_local_connectors SET retirement_targets_at=statement_timestamp()`)
	send("PUT", operations+"/"+input.ID+"/review", "reviewer", review, 200, nil)

	input.ID = "00000000-0000-4000-8000-000000000012"
	input.RecoveryPoint, input.RecoverySHA = "point-a", site.RecoveryPoints[0].SHA256
	work = start(input)
	plan = planFor(input, site.Domains)
	postReceipt(input.ID, work.Lease, plan, 200)
	submit(input, plan.SHA256, 201)
	review.SHA256 = plan.SHA256
	send("PUT", operations+"/"+input.ID+"/review", "reviewer", review, 200, nil)

	site.Generation = strings.Repeat("2", 64)
	targets[site.Key()] = site
	send("POST", claimURL, "agent", targets, 200, nil)
	input.ID = "00000000-0000-4000-8000-000000000013"
	input.Generation = site.Generation
	work = start(input)
	plan = planFor(input, site.Domains)
	postReceipt(input.ID, work.Lease, plan, 200)
	submit(input, plan.SHA256, 201)
	review.SHA256 = plan.SHA256
	send("PUT", operations+"/"+input.ID+"/review", "reviewer", review, 409, nil)
}
