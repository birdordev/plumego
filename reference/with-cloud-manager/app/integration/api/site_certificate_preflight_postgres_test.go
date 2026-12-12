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

func TestCertificateCatalogPreflightRequiresCurrentTarget(t *testing.T) {
	t.Run("legacy", func(t *testing.T) { checkCertificateCatalogPreflight(t, false, false) })
	t.Run("self-signed", func(t *testing.T) { checkCertificateCatalogPreflight(t, true, false) })
	t.Run("tls-ingress", func(t *testing.T) { checkCertificateCatalogPreflight(t, true, true) })
}

func checkCertificateCatalogPreflight(t *testing.T, selfSigned, tlsIngress bool) {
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
	const id = "00000000-0000-4000-8000-000000000045"
	const catalogURL = editConnector + "/certificate-targets"
	const claimURL = editConnector + "/certificate-preflight-claim"
	const preflights = editConnector + "/certificate-preflights"
	const operations = editConnector + "/operations"
	target := delivery.GatewayCertificateTarget{
		Gateway: "sites", GatewayVersion: "config-a", Generation: strings.Repeat("1", 64), TLSIngress: tlsIngress,
		GatewayCertificateBundle: delivery.GatewayCertificateBundle{Domain: "managed.example.test", Version: "v2",
			LeafSHA: strings.Repeat("a", 64), ChainSHA: strings.Repeat("b", 64), ExpiresAt: time.Now().UTC().Add(24 * time.Hour).Truncate(time.Second),
			SelfSigned: selfSigned},
	}
	key := target.ConsoleKey()
	targets := map[string]delivery.GatewayCertificateTarget{key: target}
	input := map[string]string{"id": id, "profile": key, "generation": target.Generation}
	send("POST", strings.TrimSuffix(editConnector, "/site"), "admin", localruntime.Registration{ID: "site", Agent: "agent"}, 201, nil)
	send("PUT", editConnector+"/observation", "agent", localruntime.Report{Sequence: 1}, 200, nil)
	send("GET", catalogURL, "viewer", nil, 403, nil)
	send("POST", preflights, "admin", input, 409, nil)
	send("POST", claimURL, "admin", targets, 403, nil)
	send("POST", claimURL, "agent", targets, 200, nil)
	var published map[string]delivery.GatewayCertificateTarget
	send("GET", catalogURL, "admin", nil, 200, &published)
	if len(published) != 1 || published[key] != target {
		t.Fatalf("certificate catalog was not published: %#v", published)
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
		t.Fatal("site did not receive the exact certificate preflight lease")
	}
	planFor := func(leaf string, selfSigned, tlsIngress bool) localruntime.OperationPlan {
		manifest := workspaceJSON(t, delivery.GatewayCertificateManifest{Domain: target.Domain, GatewayVersion: target.GatewayVersion,
			ExpiresAt: target.ExpiresAt, LeafSHA: leaf, PreviousSHA: strings.Repeat("c", 64), CatalogGeneration: target.Generation,
			SelfSigned: selfSigned, TLSIngress: tlsIngress})
		p := localruntime.OperationPlan{Kind: "site-certificate-bind", Action: "bind", Target: target.Gateway,
			Resource: target.Domain, Version: target.Version, ArtifactSHA256: target.ChainSHA, BaselineSHA256: strings.Repeat("e", 64), Manifest: manifest}
		p.SHA256 = delivery.GatewayCertificateFingerprint(p.Target, p.Version, p.ArtifactSHA256, p.BaselineSHA256, p.Manifest)
		return p
	}
	plan := planFor(target.LeafSHA, selfSigned, tlsIngress)
	receiptURL := preflights + "/" + id + "/receipt"
	send("PUT", receiptURL, "agent", map[string]any{"lease": claim.Lease, "status": "ready", "plan": planFor(strings.Repeat("f", 64), selfSigned, tlsIngress)}, 409, nil)
	send("PUT", receiptURL, "agent", map[string]any{"lease": claim.Lease, "status": "ready", "plan": planFor(target.LeafSHA, !selfSigned, tlsIngress)}, 409, nil)
	send("PUT", receiptURL, "agent", map[string]any{"lease": claim.Lease, "status": "ready", "plan": planFor(target.LeafSHA, selfSigned, !tlsIngress)}, 409, nil)
	send("PUT", receiptURL, "agent", map[string]any{"lease": claim.Lease, "status": "ready", "plan": plan}, 200, nil)
	var state localruntime.ConnectorPreflightState
	send("GET", preflights+"/"+id, "admin", nil, 200, &state)
	if state.Status != "ready" || state.Plan == nil || *state.Plan != plan {
		t.Fatal("ready certificate preview did not retain the checked plan")
	}
	send("POST", operations, "admin", localruntime.OperationInput{ID: id, Plan: plan}, 400, nil)
	submitURL := preflights + "/" + id + "/submit"
	publish := func(tgt delivery.GatewayCertificateTarget) {
		t.Helper()
		send("POST", claimURL, "agent", map[string]delivery.GatewayCertificateTarget{key: tgt}, 200, nil)
	}
	changed := target
	changed.Generation = strings.Repeat("9", 64)
	publish(changed)
	send("POST", submitURL, "admin", map[string]string{"sha256": plan.SHA256}, 409, nil)
	publish(target)
	send("POST", submitURL, "admin", map[string]string{"sha256": plan.SHA256}, 201, nil)
	send("POST", submitURL, "admin", map[string]string{"sha256": plan.SHA256}, 201, nil)
	review := localruntime.OperationReview{Action: "approve", SHA256: plan.SHA256}
	send("PUT", operations+"/"+id+"/review", "admin", review, 403, nil)
	publish(changed)
	send("PUT", operations+"/"+id+"/review", "reviewer", review, 409, nil)
	publish(target)
	send("PUT", operations+"/"+id+"/review", "reviewer", review, 200, nil)
	var work localruntime.OperationWork
	send("POST", editConnector+"/operation-claim?mode=target", "agent", nil, 200, &work)
	if work.Mode != "execute" || work.Operation == nil || work.Operation.Plan != plan || work.Lease == "" {
		t.Fatal("approved browser preflight did not match the leased binding operation")
	}
	authorizeURL := operations + "/" + id + "/authorize"
	lease := map[string]string{"sha256": plan.SHA256, "lease": work.Lease}
	publish(changed)
	send("POST", authorizeURL, "agent", lease, 409, nil)
	publish(target)
	var authorized localruntime.Operation
	send("POST", authorizeURL, "agent", lease, 200, &authorized)
	if authorized.WriteAuthorizedAt == nil {
		t.Fatal("matching certificate catalog did not record the write authorization")
	}
}
