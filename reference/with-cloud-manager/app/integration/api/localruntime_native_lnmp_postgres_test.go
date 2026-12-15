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
}
