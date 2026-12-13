package localruntime

import (
	"context"
	"encoding/json"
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
	if authority == "" || trust == "" {
		t.Fatal("isolated ACME trust files are required")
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
	issuer := delivery.GatewayACMEProfile{Gateway: gatewayPath, Version: "v1", Directory: directory,
		AuthorityCA: authority, Email: "fixture@example.test", AcceptTerms: true}
	startCertificateFixtureCaddy(t, ctx, root, caddy, profile.AdminSocket, acmeFixtureConfig(t, profile, &issuer))
	g, err := delivery.LoadGateway(gatewayPath)
	if err != nil {
		t.Fatal(err)
	}
	routePlan, err := g.Plan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	allow := func(context.Context) error { return nil }
	if ready, wrote, err := g.Execute(ctx, routePlan, true, allow); ready || !wrote || err == nil {
		t.Fatal("fixture did not install the site routes with certificates pending")
	}
	profileFor := func(domain string) string {
		t.Helper()
		path := filepath.Join(root, domain+".json")
		candidate := issuer
		candidate.Domain = domain
		retirementFixtureJSON(t, path, candidate)
		return path
	}
	good, bad := profileFor(domain), profileFor(blocked)
	if issuer.Challenge == "dns-01" {
		wrong := issuer
		wrong.Domain, wrong.DNSProvider = domain, "mismatched-provider"
		path := filepath.Join(root, "wrong-dns.json")
		retirementFixtureJSON(t, path, wrong)
		if _, err := PlanSiteCertificateACME(ctx, path); err == nil {
			t.Fatal("a mismatched DNS module was accepted for preflight")
		}
	}
	cfg := collectorConfig{CertificateAutomation: []string{good, bad}}
	plan := func(path string) Operation {
		t.Helper()
		target, err := delivery.DescribeGatewayACMETarget(path)
		if err != nil || !target.Valid() || target.DNSProvider != issuer.DNSProvider {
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
	if issuer.Challenge == "dns-01" {
		assertACMEFixtureDNSCleanup(t, issuer.DNSResolvers[0], domain)
	}
}

func acmeFixtureConfig(t *testing.T, profile delivery.GatewayProfile, issuer *delivery.GatewayACMEProfile) map[string]any {
	t.Helper()
	servers := map[string]any{"sites": map[string]any{"listen": []string{net.JoinHostPort("127.0.0.1", strconv.Itoa(profile.TLSPort))},
		"routes": []any{}, "automatic_https": map[string]bool{"disable": true}, "tls_connection_policies": []any{map[string]any{}}}}
	httpApp := map[string]any{"servers": servers}
	tlsApp := map[string]any{"automation": map[string]string{"renew_interval": "2s"}}
	if file := os.Getenv("CMP_TEST_ACME_DNS_PROVIDER_CONFIG"); file != "" {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var provider struct {
			Name string `json:"name"`
		}
		resolver := os.Getenv("CMP_TEST_ACME_DNS_RESOLVER")
		if json.Unmarshal(raw, &provider) != nil || provider.Name == "" || resolver == "" {
			t.Fatal("DNS validation requires an isolated provider and resolver")
		}
		tlsApp["dns"] = json.RawMessage(raw)
		issuer.Challenge, issuer.DNSProvider = "dns-01", provider.Name
		issuer.DNSResolvers = []string{resolver}
		issuer.DNSPropagationSeconds = 10
	} else {
		port, err := strconv.Atoi(os.Getenv("CMP_TEST_ACME_HTTP_PORT"))
		if err != nil || port < 1 || port > 65535 {
			t.Fatal("isolated HTTP validation listener is required")
		}
		httpApp["http_port"] = port
		listenIP := os.Getenv("CMP_TEST_ACME_HTTP_LISTEN_IP")
		if listenIP == "" {
			listenIP = "127.0.0.1"
		}
		if net.ParseIP(listenIP) == nil {
			t.Fatal("the isolated HTTP validation listener requires an IP address")
		}
		servers["challenge"] = map[string]any{"listen": []string{net.JoinHostPort(listenIP, strconv.Itoa(port))},
			"routes": []any{}, "automatic_https": map[string]bool{"disable": true}}
	}
	return map[string]any{"admin": map[string]string{"listen": "unix/" + profile.AdminSocket}, "apps": map[string]any{"http": httpApp, "tls": tlsApp}}
}

func assertACMEFixtureDNSCleanup(t *testing.T, address, domain string) {
	t.Helper()
	r := net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, address)
	}}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	records, err := r.LookupTXT(ctx, "_acme-challenge."+domain+".")
	var dnsErr *net.DNSError
	if len(records) != 0 || (err != nil && (!errors.As(err, &dnsErr) || !dnsErr.IsNotFound)) {
		t.Fatalf("unexpected DNS challenge cleanup result: %d records, %v", len(records), err)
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
