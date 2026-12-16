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

func TestNativeLNMPApprovalRequiresTargetLease(t *testing.T) {
	t.Parallel()
	db := dbtest.Open(t)
	if err := cloudapp.MigrateCloudManagerSchema(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	tokens := seedWorkspaceEditActors(t, db)
	if _, err := db.ExecContext(t.Context(), `UPDATE cmp_memberships SET role='operator' WHERE principal_id='viewer'`); err != nil {
		t.Fatal(err)
	}
	app, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Prepare(); err != nil {
		t.Fatal(err)
	}
	send := func(method, path, principal, body string, status int, out any) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tokens[principal])
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s as %s: got %d want %d: %s", method, path, principal, w.Code, status, w.Body)
		}
		if out != nil {
			testsupport.DecodeProjectData(t, w, out)
		}
	}
	send("POST", strings.TrimSuffix(editConnector, "/site"), "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	manifest := workspaceJSON(t, delivery.NativeLNMPApprovalPlan{HostSHA256: strings.Repeat("a", 64), CandidateSHA: strings.Repeat("b", 64), Mode: "install"})
	plan := localruntime.OperationPlan{Kind: "site-native-lnmp-release", Action: "deploy", Target: "website", Version: "v1",
		Manifest: manifest, ArtifactSHA256: strings.Repeat("b", 64), BaselineSHA256: strings.Repeat("c", 64)}
	plan.SHA256 = delivery.NativeLNMPApprovalFingerprint(plan.Target, plan.Version, plan.Action, plan.BaselineSHA256, manifest)
	request := localruntime.OperationInput{ID: "lnmp-site", Plan: plan}
	root := editConnector + "/operations"
	item := root + "/" + request.ID
	claim := editConnector + "/operation-claim"
	tampered := request
	tampered.Plan.Manifest = strings.ReplaceAll(manifest, strings.Repeat("a", 64), strings.Repeat("f", 64))
	send("POST", root, "admin", workspaceJSON(t, tampered), 400, nil)
	send("POST", root, "viewer", workspaceJSON(t, request), 403, nil)
	send("POST", root, "admin", workspaceJSON(t, request), 201, nil)
	review := workspaceJSON(t, localruntime.OperationReview{Action: "approve", SHA256: plan.SHA256})
	send("PUT", item+"/review", "admin", review, 403, nil)
	send("PUT", item+"/review", "reviewer", review, 200, nil)
	var work localruntime.OperationWork
	send("POST", claim, "agent", "", 200, &work)
	if work.Mode != "idle" || work.Operation != nil {
		t.Fatal("native LNMP operation was claimed without a target lease")
	}
	send("POST", claim+"?mode=target", "agent", "", 200, &work)
	if work.Mode != "execute" || work.Operation == nil || work.Operation.ID != request.ID || work.Lease == "" {
		t.Fatal("approved native LNMP operation could not be leased")
	}
	lease := workspaceJSON(t, map[string]string{"sha256": plan.SHA256, "lease": work.Lease})
	evidence := delivery.NativeLNMPReleaseEvidence{Version: plan.Version, ArtifactSHA256: plan.ArtifactSHA256, RuntimeSHA256: strings.Repeat("e", 64)}
	receipt := func(proof delivery.NativeLNMPReleaseEvidence) string {
		return workspaceJSON(t, map[string]any{"sha256": plan.SHA256, "lease": work.Lease, "status": "succeeded",
			"state": "active", "native_lnmp_release": proof})
	}
	send("PUT", item+"/receipt", "agent", receipt(evidence), 409, nil)
	send("POST", item+"/authorize", "agent", workspaceJSON(t, map[string]string{"sha256": plan.SHA256}), 409, nil)
	var result localruntime.Operation
	send("POST", item+"/authorize", "agent", lease, 200, &result)
	if result.WriteAuthorizedAt == nil {
		t.Fatal("no audited native LNMP write authorization was recorded")
	}
	send("POST", item+"/renew", "agent", lease, 200, nil)
	mismatched := evidence
	mismatched.ArtifactSHA256 = strings.Repeat("f", 64)
	send("PUT", item+"/receipt", "agent", receipt(mismatched), 409, nil)
	mismatched = evidence
	mismatched.ObservationOnly = true
	send("PUT", item+"/receipt", "agent", receipt(mismatched), 409, nil)
	send("PUT", item+"/receipt", "agent", receipt(evidence), 200, &result)
	send("PUT", item+"/receipt", "agent", receipt(evidence), 200, &result)
	send("GET", item, "viewer", "", 200, &result)
	if result.Receipt == nil || result.Receipt.State != "active" || result.Status != "succeeded" ||
		result.Receipt.NativeLNMPRelease == nil || *result.Receipt.NativeLNMPRelease != evidence {
		t.Fatalf("missing activation receipt: %+v", result)
	}

	manifest = workspaceJSON(t, delivery.NativeLNMPApprovalPlan{
		HostSHA256: strings.Repeat("a", 64), CandidateSHA: plan.ArtifactSHA256, Mode: "install",
		RequireReadinessEvidence: true, RequireWithdrawalEvidence: true,
	})
	plan.Manifest, plan.Target = manifest, "website-new"
	plan.SHA256 = delivery.NativeLNMPApprovalFingerprint(plan.Target, plan.Version, plan.Action, plan.BaselineSHA256, manifest)
	request = localruntime.OperationInput{ID: "lnmp-new-site", Plan: plan}
	item = root + "/" + request.ID
	send("POST", root, "admin", workspaceJSON(t, request), 201, nil)
	send("PUT", item+"/review", "reviewer", workspaceJSON(t, localruntime.OperationReview{Action: "approve", SHA256: plan.SHA256}), 200, nil)
	send("POST", claim+"?mode=target", "agent", "", 200, &work)
	if work.Mode != "execute" || work.Operation == nil || work.Operation.ID != request.ID || work.Lease == "" {
		t.Fatal("new installation was not leased for execution")
	}
	executionLease := work.Lease
	withdrawal := delivery.NativeLNMPReleaseEvidence{
		Version: plan.Version, ArtifactSHA256: plan.ArtifactSHA256, RuntimeSHA256: plan.BaselineSHA256, UnitsWithdrawn: true,
	}
	sendWithdrawal := func(lease, state string, proof *delivery.NativeLNMPReleaseEvidence, status int) {
		t.Helper()
		body := map[string]any{"sha256": plan.SHA256, "lease": lease, "status": "rejected", "state": state}
		if proof != nil {
			body["native_lnmp_release"] = proof
		}
		send("PUT", item+"/receipt", "agent", workspaceJSON(t, body), status, nil)
	}
	sendWithdrawal(executionLease, delivery.NativeLNMPInstallAbsent, &withdrawal, 409)
	send("POST", item+"/authorize", "agent", workspaceJSON(t, map[string]string{"sha256": plan.SHA256, "lease": executionLease}), 200, nil)
	sendWithdrawal(executionLease, "rolled_back", nil, 409)
	sendWithdrawal(executionLease, delivery.NativeLNMPInstallAbsent, nil, 409)
	mismatched = withdrawal
	mismatched.RuntimeSHA256 = strings.Repeat("f", 64)
	sendWithdrawal(executionLease, delivery.NativeLNMPInstallAbsent, &mismatched, 409)

	if _, err := db.ExecContext(t.Context(), "UPDATE cmp_local_operations SET claim_until=statement_timestamp()-interval '1 second' WHERE operation_id=$1", request.ID); err != nil {
		t.Fatal(err)
	}
	send("POST", claim+"?mode=target", "agent", "", 200, &work)
	if work.Mode != "observe" || work.Operation == nil || work.Operation.ID != request.ID || work.Lease == "" || work.Lease == executionLease {
		t.Fatal("new installation did not receive an observation lease")
	}
	sendWithdrawal(work.Lease, delivery.NativeLNMPInstallAbsent, &withdrawal, 409)
	withdrawal.ObservationOnly = true
	sendWithdrawal(executionLease, delivery.NativeLNMPInstallAbsent, &withdrawal, 409)
	sendWithdrawal(work.Lease, delivery.NativeLNMPInstallAbsent, &withdrawal, 200)
	send("GET", item, "viewer", "", 200, &result)
	if result.Status != "rejected" || result.Receipt == nil || result.Receipt.State != delivery.NativeLNMPInstallAbsent ||
		result.Receipt.NativeLNMPRelease == nil || *result.Receipt.NativeLNMPRelease != withdrawal {
		t.Fatalf("withdrawal receipt was not retained: %+v", result.Receipt)
	}

	plan.Target, plan.Version = "website", "v2"
	plan.Manifest = workspaceJSON(t, delivery.NativeLNMPApprovalPlan{
		HostSHA256: strings.Repeat("a", 64), CandidateSHA: plan.ArtifactSHA256, Mode: "reload",
		CurrentVersion: "v1", CurrentSHA: strings.Repeat("e", 64), RequireReadinessEvidence: true,
	})
	plan.SHA256 = delivery.NativeLNMPApprovalFingerprint(plan.Target, plan.Version, plan.Action, plan.BaselineSHA256, plan.Manifest)
	request = localruntime.OperationInput{ID: "lnmp-reload", Plan: plan}
	item = root + "/" + request.ID
	send("POST", root, "admin", workspaceJSON(t, request), 201, nil)
	resume := workspaceJSON(t, localruntime.OperationReview{Action: "resume-nginx-reload", SHA256: plan.SHA256})
	send("PUT", item+"/review", "reviewer", resume, 409, nil)
	send("PUT", item+"/review", "reviewer", workspaceJSON(t, localruntime.OperationReview{Action: "approve", SHA256: plan.SHA256}), 200, nil)
	send("POST", claim+"?mode=target", "agent", "", 200, &work)
	if work.Mode != "execute" || work.Operation == nil || work.Operation.ID != request.ID {
		t.Fatal("missing initial reload lease")
	}
	executionLease = work.Lease
	pending := func() string {
		return workspaceJSON(t, map[string]string{"sha256": plan.SHA256, "lease": work.Lease, "status": "uncertain", "state": delivery.NativeLNMPReloadPending})
	}
	send("POST", item+"/authorize", "agent", workspaceJSON(t, map[string]string{"sha256": plan.SHA256, "lease": executionLease}), 200, nil)
	send("PUT", item+"/receipt", "agent", pending(), 409, nil)
	if _, err := db.ExecContext(t.Context(), "UPDATE cmp_local_operations SET claim_until=statement_timestamp()-interval '1 second' WHERE operation_id=$1", request.ID); err != nil {
		t.Fatal(err)
	}
	send("POST", claim+"?mode=target", "agent", "", 200, &work)
	if work.Mode != "observe" || work.Lease == executionLease {
		t.Fatal("missing reload observation lease")
	}
	var enoughTime bool
	if err := db.QueryRowContext(t.Context(), `SELECT observe_after >= clock_timestamp()+interval '150 seconds'
		FROM cmp_local_operations WHERE operation_id=$1`, request.ID).Scan(&enoughTime); err != nil || !enoughTime {
		t.Fatalf("observation lease does not cover the native readiness deadline: %v", err)
	}
	observationLease := work.Lease
	send("PUT", item+"/receipt", "agent", pending(), 200, nil)
	send("PUT", item+"/review", "admin", resume, 403, nil)
	send("PUT", item+"/review", "reviewer", resume, 200, nil)
	send("PUT", item+"/review", "reviewer", resume, 200, nil)
	send("POST", claim+"?mode=target", "agent", "", 200, &work)
	if work.Mode != "resume-nginx-reload" || work.Lease == executionLease || work.Lease == observationLease || work.Operation == nil || work.Operation.ID != request.ID {
		t.Fatal("missing independent continuation lease")
	}
	for _, old := range []string{executionLease, observationLease} {
		send("POST", item+"/authorize", "agent", workspaceJSON(t, map[string]string{"sha256": plan.SHA256, "lease": old, "mode": work.Mode}), 409, nil)
	}
	send("POST", item+"/authorize", "agent", workspaceJSON(t, map[string]string{"sha256": plan.SHA256, "lease": work.Lease}), 409, nil)
	evidence.Version, evidence.RuntimeSHA256, evidence.NginxRevision = plan.Version, plan.BaselineSHA256, strings.Repeat("d", 64)
	send("PUT", item+"/receipt", "agent", receipt(evidence), 409, nil)
	lease = workspaceJSON(t, map[string]string{"sha256": plan.SHA256, "lease": work.Lease, "mode": work.Mode})
	send("POST", item+"/authorize", "agent", lease, 200, nil)
	send("POST", item+"/renew", "agent", lease, 200, nil)
	send("POST", item+"/authorize", "agent", lease, 200, nil)
	send("PUT", item+"/receipt", "agent", receipt(evidence), 200, nil)
	send("PUT", item+"/receipt", "agent", receipt(evidence), 200, nil)
	var authorizations int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_project_audit WHERE subject_id=$1
		AND action='local_operation_nginx_reload_resume_authorized'`, request.ID).Scan(&authorizations); err != nil || authorizations != 1 {
		t.Fatalf("expected one continuation authorization event, got %d: %v", authorizations, err)
	}
}
