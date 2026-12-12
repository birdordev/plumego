//go:build linux || darwin

package apitest

import (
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

func TestSiteCertificateBindingApprovalAndReceipts(t *testing.T) {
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
	operations, claim := editConnector+"/operations", editConnector+"/operation-claim"
	newPlan := func(id, domain, leaf string) localruntime.OperationInput {
		manifest := workspaceJSON(t, delivery.GatewayCertificateManifest{ExpiresAt: time.Now().UTC().Add(24 * time.Hour).Truncate(time.Second),
			Domain: domain, GatewayVersion: "config-a", LeafSHA: strings.Repeat(leaf, 64)})
		plan := localruntime.OperationPlan{Kind: "site-certificate-bind", Action: "bind", Resource: domain,
			Target: "sites", Version: "v1", Manifest: manifest, ArtifactSHA256: strings.Repeat(leaf, 64), BaselineSHA256: strings.Repeat("c", 64)}
		plan.SHA256 = delivery.GatewayCertificateFingerprint(plan.Target, plan.Version, plan.ArtifactSHA256, plan.BaselineSHA256, plan.Manifest)
		return localruntime.OperationInput{ID: id, Plan: plan}
	}
	first := newPlan("certificate-first", "managed.example.test", "a")
	automation := localruntime.OperationInput{ID: "certificate-acme", Plan: first.Plan}
	automation.Plan.Action = "automate"
	automation.Plan.ArtifactSHA256 = strings.Repeat("d", 64)
	automation.Plan.Manifest = workspaceJSON(t, delivery.GatewayACMEManifest{Domain: first.Plan.Resource,
		GatewayVersion: "config-a", IssuerOrigin: "https://authority.example.test", Challenge: "http-01"})
	automation.Plan.SHA256 = delivery.GatewayACMEFingerprint(automation.Plan.Target, automation.Plan.Version,
		automation.Plan.ArtifactSHA256, automation.Plan.BaselineSHA256, automation.Plan.Manifest)
	tampered := first
	tampered.Plan.Resource = "other.example.test"
	send("POST", operations, "admin", workspaceJSON(t, tampered), 400, nil)
	send("POST", operations, "viewer", workspaceJSON(t, first), 403, nil)
	send("POST", operations, "viewer", workspaceJSON(t, automation), 403, nil)
	for _, tc := range []struct {
		request localruntime.OperationInput
		status  string
		state   string
	}{
		{first, "succeeded", "bound"},
		{newPlan("certificate-other", "other.example.test", "b"), "rejected", "rolled_back"},
		{automation, "succeeded", "acme_managed"},
	} {
		item := operations + "/" + tc.request.ID
		plan := tc.request.Plan
		send("POST", operations, "admin", workspaceJSON(t, tc.request), 201, nil)
		review := workspaceJSON(t, localruntime.OperationReview{Action: "approve", SHA256: plan.SHA256})
		send("PUT", item+"/review", "admin", review, 403, nil)
		send("PUT", item+"/review", "reviewer", review, 200, nil)
		var work localruntime.OperationWork
		send("POST", claim, "agent", "", 200, &work)
		if work.Mode != "idle" || work.Operation != nil {
			t.Fatal("certificate binding was claimed without a target lease")
		}
		send("POST", claim+"?mode=target", "agent", "", 200, &work)
		if work.Mode != "execute" || work.Operation == nil || work.Operation.ID != tc.request.ID || work.Lease == "" {
			t.Fatal("certificate binding could not be leased")
		}
		plain := map[string]any{"sha256": plan.SHA256, "lease": work.Lease, "status": tc.status, "state": tc.state}
		withoutEvidence := workspaceJSON(t, plain)
		if plan.Action == "automate" {
			plain["certificate_acme"] = delivery.GatewayACMEEvidence{LeafSHA: strings.Repeat("e", 64),
				ExpiresAt: time.Now().UTC().Add(24 * time.Hour).Truncate(time.Second)}
		}
		receipt := workspaceJSON(t, plain)
		send("PUT", item+"/receipt", "agent", receipt, 409, nil)
		send("POST", item+"/authorize", "agent", workspaceJSON(t, map[string]string{"sha256": plan.SHA256}), 409, nil)
		lease := workspaceJSON(t, map[string]string{"sha256": plan.SHA256, "lease": work.Lease})
		var result localruntime.Operation
		send("POST", item+"/authorize", "agent", lease, 200, &result)
		if result.WriteAuthorizedAt == nil {
			t.Fatal("certificate write authorization was not recorded")
		}
		if plan.Action == "automate" {
			send("PUT", item+"/receipt", "agent", withoutEvidence, 409, nil)
			plain["certificate_acme"] = delivery.GatewayACMEEvidence{LeafSHA: strings.Repeat("e", 64),
				ExpiresAt: time.Now().UTC().Add(-time.Second).Truncate(time.Second)}
			send("PUT", item+"/receipt", "agent", workspaceJSON(t, plain), 409, nil)
		}
		send("PUT", item+"/receipt", "agent", receipt, 200, &result)
		if result.Receipt == nil || result.Receipt.State != tc.state || result.Status != tc.status {
			t.Fatalf("unexpected certificate receipt: %+v", result)
		}
		if plan.Action == "automate" && (result.Receipt.CertificateACME == nil || !result.Receipt.CertificateACME.Valid()) {
			t.Fatal("ACME certificate proof was lost in the receipt")
		}
	}
}
