//go:build linux || darwin

package apitest

import (
	"crypto/sha256"
	"encoding/hex"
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

func TestCertificateACMEPreflightRequiresCurrentTarget(t *testing.T) {
	for _, method := range []string{"http-01", "dns-01"} {
		t.Run(method, func(t *testing.T) {
			checkCertificateACMEPreflight(t, method, false, "")
		})
		t.Run(method+"/tls-ingress", func(t *testing.T) {
			checkCertificateACMEPreflight(t, method, true, "")
		})
		t.Run(method+"/account-rotation", func(t *testing.T) {
			checkCertificateACMEPreflight(t, method, true, "previous-account")
		})
	}
}

func checkCertificateACMEPreflight(t *testing.T, method string, ingress bool, previousAccount string) {
	t.Parallel()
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
	send := func(method, path, principal string, body any, status int, out any) {
		t.Helper()
		var raw string
		if body != nil {
			raw = workspaceJSON(t, body)
		}
		req := httptest.NewRequest(method, path, strings.NewReader(raw))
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
	const id = "00000000-0000-4000-8000-000000000046"
	const catalogURL = editConnector + "/certificate-acme-targets"
	const claimURL = editConnector + "/certificate-acme-preflight-claim"
	const preflights = editConnector + "/certificate-acme-preflights"
	const operation = editConnector + "/operations/" + id
	target := acmeWebFixtureTarget("a", method)
	target.TLSIngress = ingress
	target.PreviousAccountVersion = previousAccount
	key := target.ConsoleKey()
	targets := map[string]delivery.GatewayACMETarget{key: target}
	input := map[string]string{"id": id, "profile": key, "generation": target.Generation}
	send("POST", strings.TrimSuffix(editConnector, "/site"), "admin", localruntime.Registration{ID: "site", Agent: "agent"}, 201, nil)
	send("PUT", editConnector+"/observation", "agent", localruntime.Report{Sequence: 1}, 200, nil)
	send("GET", catalogURL, "viewer", nil, 403, nil)
	send("POST", preflights, "admin", input, 409, nil)
	send("POST", claimURL, "admin", targets, 403, nil)
	send("POST", claimURL, "agent", targets, 200, nil)
	var published map[string]delivery.GatewayACMETarget
	send("GET", catalogURL, "admin", nil, 200, &published)
	if len(published) != 1 || published[key] != target {
		t.Fatalf("ACME catalog was not published: %#v", published)
	}
	send("POST", preflights, "admin", input, 201, nil)
	send("POST", preflights, "admin", input, 201, nil)
	send("GET", preflights+"/"+id, "reviewer", nil, 403, nil)
	var claim struct {
		Work  map[string]string `json:"work"`
		Lease string            `json:"lease"`
	}
	send("POST", claimURL, "agent", targets, 200, &claim)
	if claim.Lease == "" || claim.Work["id"] != id || claim.Work["profile"] != key || claim.Work["generation"] != target.Generation {
		t.Fatal("site did not receive the exact ACME preflight lease")
	}
	planFor := func(origin string, tlsIngress bool, previous string) localruntime.OperationPlan {
		manifest := workspaceJSON(t, delivery.GatewayACMEManifest{Domain: target.Domain, GatewayVersion: target.GatewayVersion,
			IssuerOrigin: origin, Challenge: target.Challenge, DNSProvider: target.DNSProvider,
			CatalogGeneration: target.Generation, TLSIngress: tlsIngress, PreviousAccountVersion: previous})
		p := localruntime.OperationPlan{Kind: "site-certificate-bind", Action: "automate", Target: target.Gateway,
			Resource: target.Domain, Version: target.Version, ArtifactSHA256: target.ArtifactSHA256, BaselineSHA256: strings.Repeat("e", 64), Manifest: manifest}
		p.SHA256 = delivery.GatewayACMEFingerprint(p.Target, p.Version, p.ArtifactSHA256, p.BaselineSHA256, p.Manifest)
		return p
	}
	plan := planFor(target.IssuerOrigin, ingress, previousAccount)
	receiptURL := preflights + "/" + id + "/receipt"
	send("PUT", receiptURL, "agent", map[string]any{"lease": claim.Lease, "status": "ready", "plan": planFor("https://wrong.example.test", ingress, previousAccount)}, 409, nil)
	send("PUT", receiptURL, "agent", map[string]any{"lease": claim.Lease, "status": "ready", "plan": planFor(target.IssuerOrigin, !ingress, "")}, 409, nil)
	if previousAccount != "" {
		send("PUT", receiptURL, "agent", map[string]any{"lease": claim.Lease, "status": "ready",
			"plan": planFor(target.IssuerOrigin, ingress, "wrong-account")}, 409, nil)
	}
	send("PUT", receiptURL, "agent", map[string]any{"lease": claim.Lease, "status": "ready", "plan": plan}, 200, nil)
	var state localruntime.ConnectorPreflightState
	send("GET", preflights+"/"+id, "admin", nil, 200, &state)
	if state.Status != "ready" || state.Plan == nil || *state.Plan != plan {
		t.Fatal("ready ACME preview did not retain the checked plan")
	}
	send("POST", editConnector+"/operations", "admin", localruntime.OperationInput{ID: id, Plan: plan}, 400, nil)
	submitURL := preflights + "/" + id + "/submit"
	submit := map[string]string{"sha256": plan.SHA256}
	publish := func(tgt delivery.GatewayACMETarget) {
		t.Helper()
		send("POST", claimURL, "agent", map[string]delivery.GatewayACMETarget{key: tgt}, 200, nil)
	}
	changed := acmeWebFixtureTarget("b", method)
	changed.TLSIngress = ingress
	changed.PreviousAccountVersion = previousAccount
	publish(changed)
	send("POST", submitURL, "admin", submit, 409, nil)
	publish(target)
	send("POST", submitURL, "admin", submit, 201, nil)
	send("POST", submitURL, "admin", submit, 201, nil)
	review := localruntime.OperationReview{Action: "approve", SHA256: plan.SHA256}
	send("PUT", operation+"/review", "admin", review, 403, nil)
	publish(changed)
	send("PUT", operation+"/review", "reviewer", review, 409, nil)
	publish(target)
	send("PUT", operation+"/review", "reviewer", review, 200, nil)
	var work localruntime.OperationWork
	send("POST", editConnector+"/operation-claim?mode=target", "agent", nil, 200, &work)
	if work.Mode != "execute" || work.Operation == nil || work.Operation.Plan != plan || work.Lease == "" {
		t.Fatal("approved browser preflight did not match the leased issuance operation")
	}
	lease := map[string]string{"sha256": plan.SHA256, "lease": work.Lease}
	publish(changed)
	send("POST", operation+"/authorize", "agent", lease, 409, nil)
	publish(target)
	var authorized localruntime.Operation
	send("POST", operation+"/authorize", "agent", lease, 200, &authorized)
	if authorized.WriteAuthorizedAt == nil {
		t.Fatal("matching ACME catalog did not record the write authorization")
	}
	if authorized.RunUntil == nil || authorized.RunUntil.Before(time.Now().Add(9*time.Minute)) {
		t.Fatal("ACME execution did not receive its bounded run window")
	}
	var renewed localruntime.Operation
	send("POST", operation+"/renew", "agent", lease, 200, &renewed)
	if renewed.RunUntil == nil || !renewed.RunUntil.Equal(*authorized.RunUntil) ||
		renewed.ClaimUntil == nil || renewed.ClaimUntil.Before(time.Now().Add(2*time.Minute)) {
		t.Fatal("ACME renewal did not extend the claim within the original run window")
	}
	evidence := delivery.GatewayACMEEvidence{LeafSHA: strings.Repeat("f", 64), ExpiresAt: time.Now().UTC().Add(time.Hour).Truncate(time.Second)}
	send("PUT", operation+"/receipt", "agent", map[string]any{"sha256": plan.SHA256, "lease": work.Lease,
		"status": "succeeded", "state": "acme_managed", "certificate_acme": evidence}, 200, &authorized)
	if authorized.Receipt == nil || authorized.Receipt.CertificateACME == nil || *authorized.Receipt.CertificateACME != evidence {
		t.Fatal("issuance receipt did not retain the certificate evidence")
	}
}

func acmeWebFixtureTarget(artifact, method string) delivery.GatewayACMETarget {
	artifact = strings.Repeat(artifact, 64)
	generation := sha256.Sum256([]byte("site-acme-catalog-v1\x00" + artifact))
	target := delivery.GatewayACMETarget{Domain: "managed.example.test", Gateway: "sites", GatewayVersion: "config-a", Version: "v1",
		IssuerOrigin: "https://authority.example.test", Challenge: method, ArtifactSHA256: artifact, Generation: hex.EncodeToString(generation[:])}
	if method == "dns-01" {
		target.DNSProvider = "rfc2136"
	}
	return target
}
