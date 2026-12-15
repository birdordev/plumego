//go:build linux || darwin

package apitest

import (
	"net/http/httptest"
	"strings"
	"testing"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestNativeLNMPConsolePreflightApproval(t *testing.T) {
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

	const claimURL = editConnector + "/native-lnmp-preflight-claim"
	const preflights = editConnector + "/native-lnmp-preflights"
	const operations = editConnector + "/operations"
	const catalog = editConnector + "/native-lnmp-targets"
	send("POST", strings.TrimSuffix(editConnector, "/site"), "admin", localruntime.Registration{ID: "site", Agent: "agent"}, 201, nil)
	send("PUT", editConnector+"/observation", "agent", localruntime.Report{Sequence: 1}, 200, nil)

	target := delivery.NativeLNMPConsoleTarget{
		Site: "website", Version: "v2", Generation: strings.Repeat("1", 64), Actions: []string{"deploy", "rollback"},
		Plan: delivery.NativeLNMPApprovalPlan{HostSHA256: strings.Repeat("a", 64), CandidateSHA: strings.Repeat("b", 64),
			CurrentSHA: strings.Repeat("c", 64), CurrentVersion: "v1", Mode: "reload",
			ConfigDiff: delivery.NativeLNMPConfigDiff{DocumentRoot: true, NginxConfiguration: true}, RequireReadinessEvidence: true},
	}
	key := target.Plan.ConsoleKey()
	targets := localruntime.NativeLNMPTargets{key: target}
	input := localruntime.NativeLNMPPreflightInput{
		ID: "00000000-0000-4000-8000-000000000041", Profile: key, Generation: target.Generation, Action: "deploy",
	}
	send("GET", catalog, "viewer", nil, 403, nil)
	send("POST", preflights, "admin", input, 409, nil)
	send("POST", claimURL, "admin", targets, 403, nil)
	send("POST", claimURL, "agent", targets, 200, nil)
	var published localruntime.NativeLNMPTargets
	send("GET", catalog, "admin", nil, 200, &published)
	if len(published) != 1 || published[key].Plan != target.Plan {
		t.Fatalf("native LNMP publication changed the allowed transition: %#v", published)
	}

	type claim struct {
		Work  *localruntime.NativeLNMPPreflightInput `json:"work"`
		Lease string                                 `json:"lease"`
	}
	start := func(input localruntime.NativeLNMPPreflightInput) claim {
		t.Helper()
		send("POST", preflights, "admin", input, 201, nil)
		send("POST", preflights, "admin", input, 201, nil)
		send("GET", preflights+"/"+input.ID, "reviewer", nil, 403, nil)
		var claimed claim
		send("POST", claimURL, "agent", targets, 200, &claimed)
		if claimed.Work == nil || *claimed.Work != input || claimed.Lease == "" {
			t.Fatal("wrong native LNMP lease or requested transition")
		}
		return claimed
	}
	planFor := func(input localruntime.NativeLNMPPreflightInput, manifest delivery.NativeLNMPApprovalPlan) localruntime.OperationPlan {
		t.Helper()
		manifest.CatalogGeneration = input.Generation
		p := localruntime.OperationPlan{Kind: "site-native-lnmp-release", Action: input.Action, Target: target.Site, Version: target.Version,
			ArtifactSHA256: manifest.CandidateSHA, BaselineSHA256: strings.Repeat("f", 64), Manifest: workspaceJSON(t, manifest)}
		p.SHA256 = delivery.NativeLNMPApprovalFingerprint(p.Target, p.Version, p.Action, p.BaselineSHA256, p.Manifest)
		return p
	}
	receipt := func(id, lease string, p localruntime.OperationPlan, status int) {
		t.Helper()
		send("PUT", preflights+"/"+id+"/receipt", "agent", map[string]any{"lease": lease, "status": "ready", "plan": p}, status, nil)
	}
	submit := func(id string, p localruntime.OperationPlan, status int) {
		t.Helper()
		send("POST", preflights+"/"+id+"/submit", "admin", map[string]string{"sha256": p.SHA256}, status, nil)
	}

	rollback := input
	rollback.ID, rollback.Action = "00000000-0000-4000-8000-000000000042", "rollback"
	rollbackLease := start(rollback)
	rollbackPlan := planFor(rollback, target.Plan)
	receipt(rollback.ID, rollbackLease.Lease, rollbackPlan, 200)
	submit(rollback.ID, rollbackPlan, 409)

	lease := start(input)
	exec(`UPDATE cmp_local_native_lnmp_preflights SET lease_until=statement_timestamp()-interval '1 second' WHERE id=$1`, input.ID)
	var retried claim
	send("POST", claimURL, "agent", targets, 200, &retried)
	if retried.Work == nil || retried.Work.ID != input.ID || retried.Lease == lease.Lease {
		t.Fatal("expired preflight lease was not replaced")
	}
	plan := planFor(input, target.Plan)
	receipt(input.ID, lease.Lease, plan, 409)
	changed := target.Plan
	changed.HostSHA256 = strings.Repeat("d", 64)
	receipt(input.ID, retried.Lease, planFor(input, changed), 409)
	changed = target.Plan
	changed.ConfigDiff.MySQLUnit = true
	receipt(input.ID, retried.Lease, planFor(input, changed), 409)
	changed.ConfigDiff = delivery.NativeLNMPConfigDiff{}
	receipt(input.ID, retried.Lease, planFor(input, changed), 409)
	changed = target.Plan
	changed.RequireReadinessEvidence = false
	receipt(input.ID, retried.Lease, planFor(input, changed), 409)
	receipt(input.ID, retried.Lease, plan, 200)
	send("POST", operations, "admin", localruntime.OperationInput{ID: input.ID, Plan: plan}, 400, nil)
	submit(input.ID, plan, 201)
	submit(input.ID, plan, 201)
	review := localruntime.OperationReview{Action: "approve", SHA256: plan.SHA256}
	send("PUT", operations+"/"+input.ID+"/review", "admin", review, 403, nil)
	changedTarget := target
	changedTarget.Generation = strings.Repeat("9", 64)
	targets[key] = changedTarget
	send("POST", claimURL, "agent", targets, 200, nil)
	send("PUT", operations+"/"+input.ID+"/review", "reviewer", review, 409, nil)
	targets[key] = target
	send("POST", claimURL, "agent", targets, 200, nil)
	send("PUT", operations+"/"+input.ID+"/review", "reviewer", review, 200, nil)

	var work localruntime.OperationWork
	send("POST", editConnector+"/operation-claim?mode=target", "agent", nil, 200, &work)
	if work.Mode != "execute" || work.Operation == nil || work.Operation.Plan != plan || work.Lease == "" {
		t.Fatal("worker did not claim the approved plan")
	}
	idURL := operations + "/" + input.ID
	send("POST", idURL+"/authorize", "agent", map[string]string{"sha256": plan.SHA256, "lease": work.Lease}, 200, nil)
	send("PUT", idURL+"/receipt", "agent", map[string]string{"sha256": plan.SHA256, "lease": work.Lease, "status": "succeeded", "state": "active"}, 409, nil)
	send("PUT", idURL+"/receipt", "agent", map[string]string{"sha256": plan.SHA256, "lease": work.Lease, "status": "rejected", "state": "rolled_back"}, 409, nil)
	send("PUT", idURL+"/receipt", "agent", map[string]any{"sha256": plan.SHA256, "lease": work.Lease, "status": "succeeded", "state": "active",
		"native_lnmp_release": delivery.NativeLNMPReleaseEvidence{Version: plan.Version, ArtifactSHA256: plan.ArtifactSHA256,
			RuntimeSHA256: plan.BaselineSHA256, NginxRevision: strings.Repeat("e", 64)}}, 200, nil)
	submit(rollback.ID, rollbackPlan, 201)
	exec(`UPDATE cmp_local_connectors SET native_lnmp_targets_at=statement_timestamp()-interval '46 seconds'`)
	submit(rollback.ID, rollbackPlan, 201)
	send("PUT", operations+"/"+rollback.ID+"/review", "reviewer", localruntime.OperationReview{Action: "approve", SHA256: rollbackPlan.SHA256}, 409, nil)
	send("POST", claimURL, "agent", targets, 200, nil)
	send("PUT", operations+"/"+rollback.ID+"/review", "reviewer", localruntime.OperationReview{Action: "approve", SHA256: rollbackPlan.SHA256}, 200, nil)
	rollbackURL := operations + "/" + rollback.ID
	targetClaim := editConnector + "/operation-claim?mode=target"
	send("POST", targetClaim, "agent", nil, 200, &work)
	if work.Mode != "execute" || work.Operation == nil || work.Operation.ID != rollback.ID || work.Lease == "" {
		t.Fatal("worker did not claim the approved rollback")
	}
	executionLease := work.Lease
	send("POST", rollbackURL+"/authorize", "agent", map[string]string{"sha256": rollbackPlan.SHA256, "lease": executionLease}, 200, nil)
	proof := delivery.NativeLNMPReleaseEvidence{
		Version: rollbackPlan.Version, ArtifactSHA256: rollbackPlan.ArtifactSHA256,
		RuntimeSHA256: strings.Repeat("d", 64), NginxRevision: strings.Repeat("e", 64),
	}
	activation := func(lease string) map[string]any {
		return map[string]any{"sha256": rollbackPlan.SHA256, "lease": lease, "status": "succeeded",
			"state": "active", "native_lnmp_release": proof}
	}
	send("PUT", rollbackURL+"/receipt", "agent", activation(executionLease), 409, nil)
	exec(`UPDATE cmp_local_operations SET claim_until=statement_timestamp()-interval '1 second' WHERE operation_id=$1`, rollback.ID)
	send("POST", targetClaim, "agent", nil, 200, &work)
	if work.Mode != "observe" || work.Operation == nil || work.Operation.ID != rollback.ID || work.Lease == "" || work.Lease == executionLease {
		t.Fatal("the expired native release lease did not yield read-only work")
	}
	proof.ObservationOnly = true
	send("PUT", rollbackURL+"/receipt", "agent", activation(executionLease), 409, nil)
	send("PUT", rollbackURL+"/receipt", "agent", map[string]string{"sha256": rollbackPlan.SHA256, "lease": work.Lease, "status": "succeeded", "state": "active"}, 409, nil)
	var observed localruntime.Operation
	send("PUT", rollbackURL+"/receipt", "agent", activation(work.Lease), 200, &observed)
	if observed.Receipt == nil || observed.Receipt.NativeLNMPRelease == nil || *observed.Receipt.NativeLNMPRelease != proof {
		t.Fatalf("read-only evidence was not retained: %+v", observed.Receipt)
	}

	failed := input
	failed.ID = "00000000-0000-4000-8000-000000000043"
	claimed := start(failed)
	failedPlan := planFor(failed, target.Plan)
	receipt(failed.ID, claimed.Lease, failedPlan, 200)
	submit(failed.ID, failedPlan, 201)
	failedURL := operations + "/" + failed.ID
	send("PUT", failedURL+"/review", "reviewer", localruntime.OperationReview{Action: "approve", SHA256: failedPlan.SHA256}, 200, nil)
	send("POST", targetClaim, "agent", nil, 200, &work)
	if work.Mode != "execute" || work.Operation == nil || work.Operation.ID != failed.ID || work.Lease == "" {
		t.Fatal("failed release was not leased for execution")
	}
	executionLease = work.Lease
	send("POST", failedURL+"/authorize", "agent", map[string]string{"sha256": failedPlan.SHA256, "lease": executionLease}, 200, nil)
	previous := delivery.NativeLNMPReleaseEvidence{
		Version: target.Plan.CurrentVersion, ArtifactSHA256: target.Plan.CurrentSHA,
		RuntimeSHA256: failedPlan.BaselineSHA256, NginxRevision: strings.Repeat("e", 64), ObservationOnly: true,
	}
	report := func(lease string, evidence delivery.NativeLNMPReleaseEvidence) map[string]any {
		return map[string]any{"sha256": failedPlan.SHA256, "lease": lease, "status": "rejected",
			"state": delivery.NativeLNMPPreviousActive, "native_lnmp_release": evidence}
	}
	send("PUT", failedURL+"/receipt", "agent", report(executionLease, previous), 409, nil)
	exec(`UPDATE cmp_local_operations SET claim_until=statement_timestamp()-interval '1 second' WHERE operation_id=$1`, failed.ID)
	send("POST", targetClaim, "agent", nil, 200, &work)
	if work.Mode != "observe" || work.Operation == nil || work.Operation.ID != failed.ID || work.Lease == "" || work.Lease == executionLease {
		t.Fatal("failed release did not receive a new observation lease")
	}
	send("PUT", failedURL+"/receipt", "agent", report(executionLease, previous), 409, nil)
	mismatched := previous
	mismatched.ArtifactSHA256 = failedPlan.ArtifactSHA256
	send("PUT", failedURL+"/receipt", "agent", report(work.Lease, mismatched), 409, nil)
	mismatched = previous
	mismatched.RuntimeSHA256 = strings.Repeat("d", 64)
	send("PUT", failedURL+"/receipt", "agent", report(work.Lease, mismatched), 409, nil)
	send("PUT", failedURL+"/receipt", "agent", report(work.Lease, previous), 200, &observed)
	if observed.Status != "rejected" || observed.Receipt == nil || observed.Receipt.State != delivery.NativeLNMPPreviousActive ||
		observed.Receipt.NativeLNMPRelease == nil || *observed.Receipt.NativeLNMPRelease != previous {
		t.Fatalf("previous release evidence was not retained: %+v", observed.Receipt)
	}
}
