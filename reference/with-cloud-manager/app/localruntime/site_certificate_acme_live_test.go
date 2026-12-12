package localruntime

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func TestLiveSiteCertificateACME(t *testing.T) {
	caddy, directory := os.Getenv("CMP_TEST_DELIVERY_CADDY"), os.Getenv("CMP_TEST_ACME_DIRECTORY")
	if caddy == "" || directory == "" {
		t.Skip("isolated Caddy and ACME directory are required")
	}
	authority, trust := os.Getenv("CMP_TEST_ACME_AUTHORITY_CA"), os.Getenv("CMP_TEST_ACME_SITE_CA")
	port, err := strconv.Atoi(os.Getenv("CMP_TEST_ACME_HTTP_PORT"))
	if err != nil || port < 1 || authority == "" || trust == "" {
		t.Fatal("isolated ACME trust and HTTP validation listener are required")
	}
	ctx := t.Context()
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	const domain, blocked = "managed-acme.example.test", "blocked-domain.example"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer upstream.Close()
	bundle, err := delivery.PrepareCompose(delivery.Application{
		Name: "acme-site", Version: "v1", Template: "web",
		Image: "nginx@sha256:" + strings.Repeat("f", 64), Port: 8080, HealthPath: "/readyz",
	}, delivery.ComposeTarget{Binary: "/usr/bin/docker", Socket: "/var/run/docker.sock", EngineID: "fixture",
		Port: upstream.Listener.Addr().(*net.TCPAddr).Port}, root)
	if err != nil {
		t.Fatal(err)
	}
	bundlePath := filepath.Join(filepath.Dir(bundle.Profile), "bundle.json")
	gatewayPath := filepath.Join(root, "gateway.json")
	profile := delivery.GatewayProfile{Name: "sites", Version: "config-a", AdminSocket: filepath.Join(root, "caddy.sock"),
		TLSPort: retirementFixturePort(t), RootCA: trust, Sites: []delivery.SiteBinding{
			{Domain: domain, Bundle: bundlePath}, {Domain: blocked, Bundle: bundlePath},
		}}
	retirementFixtureJSON(t, gatewayPath, profile)
	startCertificateFixtureCaddy(t, ctx, root, caddy, profile.AdminSocket, map[string]any{
		"admin": map[string]string{"listen": "unix/" + profile.AdminSocket},
		"apps": map[string]any{
			"http": map[string]any{"http_port": port, "servers": map[string]any{
				"sites": map[string]any{"listen": []string{net.JoinHostPort("127.0.0.1", strconv.Itoa(profile.TLSPort))}, "routes": []any{},
					"automatic_https": map[string]bool{"disable": true}, "tls_connection_policies": []any{map[string]any{}}},
				"challenge": map[string]any{"listen": []string{net.JoinHostPort("127.0.0.1", strconv.Itoa(port))}, "routes": []any{},
					"automatic_https": map[string]bool{"disable": true}},
			}},
			"tls": map[string]any{"automation": map[string]string{"renew_interval": "2s"}},
		},
	})
	g, err := delivery.LoadGateway(gatewayPath)
	if err != nil {
		t.Fatal(err)
	}
	routePlan, err := g.Plan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	allow := func(context.Context) error { return nil }
	if ready, wrote := g.Execute(ctx, routePlan, true, allow); ready || !wrote {
		t.Fatal("fixture did not install the site routes with certificates pending")
	}
	profileFor := func(domain string) string {
		t.Helper()
		path := filepath.Join(root, domain+".json")
		retirementFixtureJSON(t, path, delivery.GatewayACMEProfile{Gateway: gatewayPath, Domain: domain, Version: "v1",
			Directory: directory, AuthorityCA: authority, Email: "fixture@example.test", AcceptTerms: true})
		return path
	}
	good, bad := profileFor(domain), profileFor(blocked)
	cfg := collectorConfig{CertificateAutomation: []string{good, bad}}
	plan := func(path string) Operation {
		t.Helper()
		target, err := delivery.DescribeGatewayACMETarget(path)
		if err != nil || !target.Valid() {
			t.Fatalf("invalid ACME preflight target: %v", err)
		}
		work := acmeCertificatePreflightInput{ID: "00000000-0000-4000-8000-000000000047", Profile: target.ConsoleKey(), Generation: target.Generation}
		p, err := prepareCertificateACMEPreflight(ctx, work, path)
		if err != nil {
			t.Fatal(err)
		}
		if !work.matchesCatalogPlan(acmeCertificateTargets{work.Profile: target}, *p) || strings.Contains(p.Manifest, "fixture@example.test") || strings.Contains(p.Manifest, authority) {
			t.Fatal("site ACME plan disclosed protected profile fields")
		}
		return Operation{OperationInput: OperationInput{ID: "acme-fixture", Plan: *p}}
	}
	check := func(op Operation, execute bool, gate operationGate, state string, wrote, failed bool) *delivery.GatewayACMEEvidence {
		t.Helper()
		actual, dispatched, evidence, err := siteCertificateACMEOperation(ctx, cfg, op, execute, gate)
		if actual != state || dispatched != wrote || (err != nil) != failed ||
			(state == "acme_managed") != (evidence != nil) || evidence != nil && !evidence.Valid() {
			t.Fatalf("ACME %s: got (%q,%t,%v,%v), want (%q,%t,error=%t)", op.Plan.Resource, actual, dispatched, evidence, err, state, wrote, failed)
		}
		return evidence
	}
	first := plan(good)
	check(first, true, func(context.Context) error { return errors.New("approval rejected") }, "", false, true)
	check(first, true, func(call context.Context) error {
		setCaddyCertificateFixtureSetting(t, call, profile.AdminSocket, profile.Name)
		return nil
	}, "", true, true)
	first = plan(good)
	issued := check(first, true, allow, "acme_managed", true, false)
	check(first, false, nil, "acme_managed", false, false)
	if _, err := PlanSiteCertificateACME(ctx, good); err == nil {
		t.Fatal("a duplicate automation policy could be planned")
	}
	denied := plan(bad)
	check(denied, true, allow, "rolled_back", true, true)
	if _, err := PlanSiteCertificateACME(ctx, bad); err != nil {
		t.Fatalf("failed issuance left configuration behind: %v", err)
	}
	check(first, false, nil, "acme_managed", false, false)
	if os.Getenv("CMP_TEST_ACME_EXPECT_RENEWAL") == "1" {
		assertACMEFixtureRenewal(t, cfg, first, issued.LeafSHA)
	}
}

func assertACMEFixtureRenewal(t *testing.T, cfg collectorConfig, op Operation, first string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Second)
	defer cancel()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		_, _, result, err := siteCertificateACMEOperation(ctx, cfg, op, false, nil)
		if err == nil && result != nil && result.LeafSHA != first {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("ACME renewal not observed: %v", err)
		case <-ticker.C:
		}
	}
}
