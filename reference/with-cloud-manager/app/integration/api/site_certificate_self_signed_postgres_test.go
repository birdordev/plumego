//go:build linux || darwin

package apitest

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestAcceptanceCertificateSelfSignedIssuance(t *testing.T) {
	db := dbtest.Open(t)
	actors := seedDiagnostics(t, db)
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Prepare(); err != nil {
		t.Fatal(err)
	}
	const id = "00000000-0000-4000-8000-000000000047"
	const operation = diagnosticsSite + "/operations/" + id
	const receipt = operation + "/receipt"
	const base = diagnosticsSite + "/certificate-self-signed"
	const targetDomain = "managed.example.test"
	var dropped atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "PUT" && r.URL.Path == receipt && dropped.CompareAndSwap(false, true) {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		api.ServeHTTP(w, r)
	}))
	defer server.Close()
	send := diagnosticSender(t, api, actors)
	send("POST", diagnosticsConnectorList, "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	send("GET", base+"-targets", "viewer", "", 403, nil)
	root, config, profilePath, issuer := selfSignedSiteFixture(t, targetDomain, actors["agent"])
	bundlePath := issuer.Bundle
	unregistered := issuer
	unregistered.Domain = "unregistered.example.test"
	unregisteredProfile := filepath.Join(root, "unregistered.json")
	writeSelfSignedFixture(t, unregisteredProfile, unregistered)
	if _, err := delivery.DescribeGatewaySelfSignedTarget(unregisteredProfile); err == nil {
		t.Fatal("a domain outside the gateway catalog was admitted")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 80*time.Second)
	defer cancel()
	finished := make(chan error, 1)
	go func() {
		finished <- localruntime.Run(ctx, []string{"watch", "tenant", "project", "site", config},
			server.URL, "", nil, io.Discard, server.Client().Transport)
	}()
	defer func() {
		cancel()
		if err := <-finished; !errors.Is(err, context.Canceled) {
			t.Errorf("unexpected local connector result: %v", err)
		}
	}()
	var targets map[string]delivery.GatewaySelfSignedTarget
	waitCatalog := func(days int) delivery.GatewaySelfSignedTarget {
		t.Helper()
		var chosen delivery.GatewaySelfSignedTarget
		waitSelfSigned(t, ctx, "site certificate catalog", func() bool {
			send("GET", base+"-targets", "admin", "", 200, &targets)
			for _, target := range targets {
				if target.ValidDays == days && target.Domain == targetDomain {
					chosen = target
					return true
				}
			}
			return false
		})
		return chosen
	}
	target := waitCatalog(14)
	preflight := base + "-preflights/" + id
	send("POST", base+"-preflights", "admin", workspaceJSON(t, map[string]string{
		"id": id, "profile": target.ConsoleKey(), "generation": target.Generation,
	}), 201, nil)

	var state localruntime.ConnectorPreflightState
	waitSelfSigned(t, ctx, "site preflight to finish", func() bool {
		send("GET", preflight, "admin", "", 200, &state)
		return state.Plan != nil && state.Status == "ready"
	})
	plan := *state.Plan
	if plan.Kind != "site-certificate-bind" || plan.Action != "generate" || plan.Version != issuer.Version || plan.Resource != targetDomain {
		t.Fatalf("unexpected approved intent: %+v", plan)
	}
	if strings.Contains(plan.Manifest, root) || strings.Contains(workspaceJSON(t, targets), root) {
		t.Fatal("site paths entered the public certificate catalog")
	}
	send("POST", diagnosticsSite+"/operations", "admin", workspaceJSON(t, localruntime.OperationInput{ID: id, Plan: plan}), 400, nil)
	submit := workspaceJSON(t, map[string]string{"sha256": plan.SHA256})
	send("POST", preflight+"/submit", "admin", submit, 201, nil)
	send("POST", preflight+"/submit", "admin", submit, 201, nil)
	review := workspaceJSON(t, localruntime.OperationReview{Action: "approve", SHA256: plan.SHA256})
	send("PUT", operation+"/review", "admin", review, 403, nil)
	issuer.ValidDays = 15
	writeSelfSignedFixture(t, profilePath, issuer)
	if updated := waitCatalog(15); updated.Generation == target.Generation {
		t.Fatal("a policy change did not replace the catalog generation")
	}
	send("PUT", operation+"/review", "reviewer", review, 409, nil)
	issuer.ValidDays = 14
	writeSelfSignedFixture(t, profilePath, issuer)
	waitCatalog(14)
	if _, err := os.Lstat(bundlePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("preflight created a private bundle before approval")
	}
	send("PUT", operation+"/review", "reviewer", review, 200, nil)
	waitSelfSigned(t, ctx, "approved certificate and dropped first receipt", dropped.Load)

	var op localruntime.Operation
	send("GET", operation, "admin", "", 200, &op)
	if op.Status != "claimed" || op.WriteAuthorizedAt == nil || op.Receipt != nil {
		t.Fatalf("unexpected state after simulated receipt loss: %+v", op)
	}
	keyPath := filepath.Join(bundlePath, "private-key.pem")
	keyBefore, err := os.Stat(keyPath)
	if err != nil || keyBefore.Mode().Perm() != 0600 {
		t.Fatalf("private-key permissions or availability: %v", err)
	}
	diagnosticExec(t, db, `UPDATE cmp_local_operations SET claim_until=statement_timestamp()-interval '1 second'
		WHERE operation_id=$1`, id)
	waitSelfSigned(t, ctx, "read-only reconciliation", func() bool {
		send("GET", operation, "admin", "", 200, &op)
		return op.Status == "succeeded"
	})
	if op.Receipt == nil || op.Receipt.State != "generated" || op.Receipt.CertificateIssued == nil ||
		!op.Receipt.CertificateIssued.SelfSigned || op.Receipt.CertificateIssued.Domain != targetDomain ||
		strings.Contains(workspaceJSON(t, op.Receipt), root) {
		t.Fatalf("unexpected public certificate receipt: %+v", op.Receipt)
	}
	keyAfter, err := os.Stat(keyPath)
	if err != nil || !os.SameFile(keyBefore, keyAfter) || !keyBefore.ModTime().Equal(keyAfter.ModTime()) {
		t.Fatalf("reconciliation rewrote an existing private key: %v", err)
	}

	approved := delivery.GatewayCertificateIntent{Gateway: plan.Target, Version: plan.Version, SHA256: plan.SHA256,
		ArtifactSHA256: plan.ArtifactSHA256, BaselineSHA256: plan.BaselineSHA256, Manifest: plan.Manifest}
	if _, wrote, err := delivery.ExecuteGatewaySelfSigned(ctx, profilePath, "unrelated-operation", approved, false, nil); err == nil || wrote {
		t.Fatal("a different operation adopted the version")
	}
	if _, wrote, err := delivery.ExecuteGatewaySelfSigned(ctx, profilePath, "unrelated-operation", approved, true,
		func(context.Context) error { return nil }); err == nil || wrote {
		t.Fatal("a different operation overwrote the version")
	}
	assertGeneratedCertificateTLS(t, bundlePath, targetDomain)
}

func waitSelfSigned(t *testing.T, ctx context.Context, label string, ready func() bool) {
	t.Helper()
	timer := time.NewTicker(200 * time.Millisecond)
	defer timer.Stop()
	for !ready() {
		select {
		case <-timer.C:
		case <-ctx.Done():
			t.Fatalf("waiting for %s: %v", label, ctx.Err())
		}
	}
}

func selfSignedSiteFixture(t *testing.T, domain, token string) (string, string, string, delivery.GatewaySelfSignedIssuanceProfile) {
	t.Helper()
	root, err := os.MkdirTemp("/tmp", "plm-self-signed-test.")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Error(err)
		}
	})
	socket := filepath.Join(root, "gateway.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := listener.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := os.Chmod(socket, 0600); err != nil {
		t.Fatal(err)
	}
	compose, err := delivery.PrepareCompose(delivery.Application{
		Name: "demo", Version: "v1", Template: "web", Image: "nginx@sha256:" + strings.Repeat("f", 64),
		Port: 8080, HealthPath: "/readyz",
	}, delivery.ComposeTarget{Binary: "/usr/bin/docker", Socket: "/var/run/docker.sock", EngineID: "fixture", Port: 19080}, root)
	if err != nil {
		t.Fatal(err)
	}
	gateway := filepath.Join(root, "gateway.json")
	writeSelfSignedFixture(t, gateway, delivery.GatewayProfile{Name: "sites", Version: "config-a", AdminSocket: socket, TLSPort: 19443,
		Sites: []delivery.SiteBinding{{Domain: domain, Bundle: filepath.Join(filepath.Dir(compose.Profile), "bundle.json")}}})
	issuer := delivery.GatewaySelfSignedIssuanceProfile{Gateway: gateway, Bundle: filepath.Join(root, "self-signed-v2"),
		GatewaySelfSignedCertificateProfile: delivery.GatewaySelfSignedCertificateProfile{Domain: domain, Version: "v2", ValidDays: 14}}
	profile := filepath.Join(root, "issue.json")
	writeSelfSignedFixture(t, profile, issuer)
	tokenFile := filepath.Join(root, "token")
	if err := os.WriteFile(tokenFile, []byte(token), 0600); err != nil {
		t.Fatal(err)
	}
	journal := filepath.Join(root, "journal")
	if err := os.Mkdir(journal, 0700); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(root, "collector.json")
	writeSelfSignedFixture(t, config, map[string]any{"token_file": tokenFile, "operation_journal": journal,
		"operation_workers": 1, "certificate_self_signed_profiles": []string{profile}})
	return root, config, profile, issuer
}

func writeSelfSignedFixture(t *testing.T, path string, value any) {
	t.Helper()
	payload, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	tmp := path + ".next"
	if err := os.WriteFile(tmp, payload, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
}

func assertGeneratedCertificateTLS(t *testing.T, bundle, domain string) {
	t.Helper()
	chain := filepath.Join(bundle, "certificate.pem")
	certificate, err := tls.LoadX509KeyPair(chain, filepath.Join(bundle, "private-key.pem"))
	if err != nil {
		t.Fatal(err)
	}
	pem, err := os.ReadFile(chain)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		t.Fatal("certificate did not parse")
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{certificate}}
	server.StartTLS()
	defer server.Close()
	transport := &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots, ServerName: domain}}
	defer transport.CloseIdleConnections()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	if err := res.Body.Close(); err != nil || res.StatusCode != http.StatusNoContent {
		t.Fatalf("TLS probe status=%d err=%v", res.StatusCode, err)
	}
}
