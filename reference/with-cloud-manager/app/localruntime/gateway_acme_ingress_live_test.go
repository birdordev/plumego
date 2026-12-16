package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func TestLiveTLSIngressACMEIssuanceAndRenewal(t *testing.T) {
	testLiveTLSIngressACME(t, "renew")
}

func TestLiveTLSIngressACMEAccountRotation(t *testing.T) {
	testLiveTLSIngressACME(t, "rotate")
}

func TestLiveTLSIngressACMEInterruptedRenewal(t *testing.T) {
	testLiveTLSIngressACME(t, "interrupt")
}

func testLiveTLSIngressACME(t *testing.T, mode string) {
	t.Helper()
	caddy, directory := os.Getenv("CMP_TEST_DELIVERY_CADDY"), os.Getenv("CMP_TEST_ACME_DIRECTORY")
	if caddy == "" || directory == "" {
		t.Skip("isolated Caddy and ACME directory are required")
	}
	ctx := t.Context()
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	state, issuerDir, storage := filepath.Join(root, "state"), filepath.Join(root, "issuer"), filepath.Join(root, "acme")
	for _, path := range []string{state, issuerDir, storage} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	const domain, sibling = "managed-acme.example.test", "blocked-domain.example"
	ca, issue := certificateBindingFixtureCA(t, root)
	old, oldDir := issue(domain, "old", 2)
	other, otherDir := issue(sibling, "sibling", 3)
	anchors, err := os.ReadFile(ca)
	if err != nil {
		t.Fatal(err)
	}
	acmeRoot, err := os.ReadFile(os.Getenv("CMP_TEST_ACME_SITE_CA"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ca, append(anchors, acmeRoot...), 0600); err != nil {
		t.Fatal(err)
	}
	var failIngress atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		if failIngress.Load() && host == domain {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer upstream.Close()
	bundle, err := delivery.PrepareCompose(delivery.Application{
		Name: "acme-ingress", Version: "v1", Template: "web",
		Image: "nginx@sha256:" + strings.Repeat("a", 64), Port: 8080, HealthPath: "/readyz",
	}, delivery.ComposeTarget{Binary: "/usr/bin/docker", Socket: "/var/run/docker.sock", EngineID: "fixture",
		Port: upstream.Listener.Addr().(*net.TCPAddr).Port}, root)
	if err != nil {
		t.Fatal(err)
	}
	bundlePath := filepath.Join(filepath.Dir(bundle.Profile), "bundle.json")
	gatewayPath := filepath.Join(root, "gateway.json")
	profile := delivery.GatewayProfile{Name: "sites", Version: "config-a", AdminSocket: filepath.Join(root, "a.sock"),
		TLSPort: retirementFixturePort(t), RootCA: ca,
		TLSIngress: &delivery.GatewayTLSIngress{ListenIP: "127.0.0.1", BackendSocket: filepath.Join(root, "b.sock"), StateDir: state},
		Sites:      []delivery.SiteBinding{{Domain: domain, Bundle: bundlePath}, {Domain: sibling, Bundle: bundlePath}}}
	retirementFixtureJSON(t, gatewayPath, profile)
	bootstrap, err := delivery.GatewayBootstrap(gatewayPath)
	if err != nil {
		t.Fatal(err)
	}
	var config map[string]any
	if err := json.Unmarshal(bootstrap, &config); err != nil {
		t.Fatal(err)
	}
	startCertificateFixtureCaddy(t, ctx, root, caddy, profile.AdminSocket, config)
	startTLSIngressFixture(t, gatewayPath, profile.TLSPort)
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
		t.Fatal("fixture did not install routes with empty ingress slots")
	}
	bind := func(cert delivery.GatewayCertificateBundle, dir string) {
		t.Helper()
		path := filepath.Join(root, "bind-"+cert.Version+".json")
		retirementFixtureJSON(t, path, delivery.GatewayCertificateBindingProfile{
			Gateway: gatewayPath, Domain: cert.Domain, Version: cert.Version, Bundle: dir,
		})
		plan, err := PlanSiteCertificateBinding(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		cfg := collectorConfig{CertificateBindings: []string{path}}
		result, wrote, err := siteCertificateBindingOperation(ctx, cfg, Operation{OperationInput: OperationInput{Plan: plan}}, true, allow)
		if result != "bound" || !wrote || err != nil {
			t.Fatalf("binding returned (%s, %t, %v)", result, wrote, err)
		}
	}
	bind(old, oldDir)
	bind(other, otherDir)
	issuer := delivery.GatewayACMEProfile{Gateway: gatewayPath, Domain: domain, Version: "v1", Directory: directory,
		AuthorityCA: os.Getenv("CMP_TEST_ACME_AUTHORITY_CA"), Email: "fixture@example.test", AcceptTerms: true,
		Ingress: &delivery.GatewayACMEIngress{IssuerSocket: filepath.Join(issuerDir, "i.sock"), StateDir: storage}}
	startCertificateFixtureCaddy(t, ctx, issuerDir, caddy, issuer.Ingress.IssuerSocket, isolatedIngressIssuerConfig(t, &issuer))
	acmePath := filepath.Join(root, "acme.json")
	retirementFixtureJSON(t, acmePath, issuer)
	target, err := delivery.DescribeGatewayACMETarget(acmePath)
	if err != nil || !target.TLSIngress || !target.Valid() {
		t.Fatalf("invalid issuer preflight target: %v", err)
	}
	work := acmeCertificatePreflightInput{Profile: target.ConsoleKey(), Generation: target.Generation}
	plan, err := prepareCertificateACMEPreflight(ctx, work, acmePath)
	if err != nil || !work.matchesCatalogPlan(acmeCertificateTargets{work.Profile: target}, *plan) ||
		strings.Contains(plan.Manifest, issuer.Ingress.IssuerSocket) || strings.Contains(plan.Manifest, issuer.Email) {
		t.Fatalf("invalid signed plan: %v", err)
	}
	op := Operation{OperationInput: OperationInput{Plan: *plan}}
	cfg := collectorConfig{CertificateAutomation: []string{acmePath}}
	routes := ingressFixtureCaddyRevision(t, profile.AdminSocket)
	issuerBaseline := ingressFixtureCaddyRevision(t, issuer.Ingress.IssuerSocket)
	if status, wrote, _, err := siteCertificateACMEOperation(ctx, cfg, op, true, func(context.Context) error {
		return errors.New("approval rejected")
	}); status != "" || wrote || err == nil {
		t.Fatalf("the rejected operation returned (%s, %t, %v)", status, wrote, err)
	}
	if ingressFixtureCaddyRevision(t, issuer.Ingress.IssuerSocket) != issuerBaseline {
		t.Fatal("the rejected operation changed the issuer")
	}
	if changed, err := delivery.ReconcileGatewayACMEIngress(ctx, acmePath); changed || err != nil {
		t.Fatalf("renewal changed a site without an authorized enrollment: %t %v", changed, err)
	}
	finish := monitorLiveIngressACME(t, g, domain, sibling, other.LeafSHA)
	defer func() {
		if _, err := finish(); err != nil {
			t.Error(err)
		}
	}()
	status, wrote, issued, err := siteCertificateACMEOperation(ctx, cfg, op, true, allow)
	if status != "acme_managed" || !wrote || err != nil || issued == nil || issued.LeafSHA == old.LeafSHA {
		t.Fatalf("initial ACME issuance returned (%s, %t, %+v, %v)", status, wrote, issued, err)
	}
	issuerActive := ingressFixtureCaddyRevision(t, issuer.Ingress.IssuerSocket)
	if mode == "rotate" {
		rotated := rotateLiveIngressACMEAccount(t, root, acmePath, issuer, issued, issuerActive)
		leaves, probeErr := finish()
		if probeErr != nil || len(leaves) != 3 || leaves[old.LeafSHA] == 0 ||
			leaves[issued.LeafSHA] == 0 || leaves[rotated.LeafSHA] == 0 {
			t.Fatalf("unexpected leaves or unavailable sites during account rotation: %v %v", leaves, probeErr)
		}
		if ingressFixtureCaddyRevision(t, profile.AdminSocket) != routes {
			t.Fatal("account rotation changed the traffic Caddy configuration")
		}
		return
	}
	if mode == "interrupt" {
		if _, err := finish(); err != nil {
			t.Fatal(err)
		}
		siblingReplacement, siblingDir := issue(sibling, "sibling-after-crash", 4)
		testInterruptedIngressRenewal(t, g, acmePath, state, domain, sibling, issued, siblingReplacement.LeafSHA, func() {
			bind(siblingReplacement, siblingDir)
		}, &failIngress)
		if ingressFixtureCaddyRevision(t, profile.AdminSocket) != routes ||
			ingressFixtureCaddyRevision(t, issuer.Ingress.IssuerSocket) != issuerActive {
			t.Fatal("recovering renewal changed the traffic or issuer Caddy configuration")
		}
		return
	}
	renewed := waitLiveIngressACMERenewal(t, cfg, op, acmePath, issued)
	leaves, probeErr := finish()
	if probeErr != nil || len(leaves) != 3 || leaves[old.LeafSHA] == 0 ||
		leaves[issued.LeafSHA] == 0 || leaves[renewed.LeafSHA] == 0 {
		t.Fatalf("unexpected leaves or unavailable sites during cutover: %v %v", leaves, probeErr)
	}
	if ingressFixtureCaddyRevision(t, profile.AdminSocket) != routes ||
		ingressFixtureCaddyRevision(t, issuer.Ingress.IssuerSocket) != issuerActive {
		t.Fatal("publishing certificates changed Caddy routes or reloaded the issuer")
	}
	bind(old, oldDir)
	if changed, err := delivery.ReconcileGatewayACMEIngress(ctx, acmePath); err != nil || changed {
		t.Fatalf("renewal superseded a later manual binding: %t %v", changed, err)
	}
	if _, _, _, err := siteCertificateACMEOperation(ctx, cfg, op, false, nil); err == nil {
		t.Fatal("read-only reconciliation reported ACME after the manual binding")
	}
	assertLiveIngressACMERejection(t, g, issuer, root, sibling, other.LeafSHA, issuerActive)
	if ingressFixtureCaddyRevision(t, profile.AdminSocket) != routes {
		t.Fatal("rolling back failed issuance changed the traffic Caddy configuration")
	}
	if issuer.Challenge == "dns-01" {
		assertACMEFixtureDNSCleanup(t, issuer.DNSResolvers[0], domain)
	}
	t.Logf("continuous HTTPS probes per active leaf: old=%d issued=%d renewed=%d, expiry moved from %s to %s",
		leaves[old.LeafSHA], leaves[issued.LeafSHA], leaves[renewed.LeafSHA], issued.ExpiresAt, renewed.ExpiresAt)
}

func assertLiveIngressACMERejection(t *testing.T, g *delivery.Gateway, issuer delivery.GatewayACMEProfile, root, sibling, siblingLeaf, issuerRevision string) {
	t.Helper()
	issuer.Domain = sibling
	path := filepath.Join(root, "blocked.json")
	retirementFixtureJSON(t, path, issuer)
	plan, err := PlanSiteCertificateACME(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	cfg := collectorConfig{CertificateAutomation: []string{path}}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	state, wrote, evidence, err := siteCertificateACMEOperation(ctx, cfg, Operation{OperationInput: OperationInput{Plan: plan}},
		true, func(context.Context) error { return nil })
	if err == nil || state != "rolled_back" || !wrote || evidence != nil ||
		ingressFixtureCaddyRevision(t, issuer.Ingress.IssuerSocket) != issuerRevision {
		t.Fatalf("blocked issuance did not restore the issuer configuration: (%s, %t, %+v, %v)", state, wrote, evidence, err)
	}
	sites, err := g.CheckTLS(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, site := range sites {
		if site.Domain == sibling && site.CertificateSHA256 == siblingLeaf {
			return
		}
	}
	t.Fatal("blocked issuance changed the active certificate")
}

func isolatedIngressIssuerConfig(t *testing.T, issuer *delivery.GatewayACMEProfile) map[string]any {
	t.Helper()
	config := acmeFixtureConfig(t, delivery.GatewayProfile{AdminSocket: issuer.Ingress.IssuerSocket}, issuer)
	apps := config["apps"].(map[string]any)
	if issuer.Challenge == "dns-01" {
		delete(apps, "http")
	} else {
		httpApp := apps["http"].(map[string]any)
		delete(httpApp["servers"].(map[string]any), "sites")
		httpApp["servers"].(map[string]any)["challenge"].(map[string]any)["listen"] =
			[]string{":" + strconv.Itoa(httpApp["http_port"].(int))}
	}
	return config
}

func waitLiveIngressACMERenewal(t *testing.T, cfg collectorConfig, op Operation, path string, issued *delivery.GatewayACMEEvidence) *delivery.GatewayACMEEvidence {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 110*time.Second)
	defer cancel()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		if err := reconcileSiteACMEIngress(ctx, path); err != nil {
			t.Fatal(err)
		}
		state, wrote, evidence, err := siteCertificateACMEOperation(ctx, cfg, op, false, nil)
		if err != nil || state != "acme_managed" || wrote || evidence == nil {
			t.Fatalf("ACME readback failed during renewal: (%s, %t, %+v, %v)", state, wrote, evidence, err)
		}
		if evidence.LeafSHA != issued.LeafSHA {
			if !evidence.ExpiresAt.After(issued.ExpiresAt) {
				t.Fatal("a certificate with no expiry extension was promoted")
			}
			return evidence
		}
		select {
		case <-ctx.Done():
			t.Fatal("the ACME issuer did not renew its certificate within the test window")
		case <-ticker.C:
		}
	}
}

func monitorLiveIngressACME(t *testing.T, g *delivery.Gateway, domain, sibling, siblingLeaf string) func() (map[string]int, error) {
	t.Helper()
	leaves := make(map[string]int)
	sample := func() error {
		ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
		defer cancel()
		sites, err := g.CheckTLS(ctx, 0)
		if err != nil || len(sites) != 2 {
			return fmt.Errorf("HTTPS probe failed: %v: %w", sites, err)
		}
		for _, site := range sites {
			switch site.Domain {
			case domain:
				leaves[site.CertificateSHA256]++
			case sibling:
				if site.CertificateSHA256 != siblingLeaf {
					return errors.New("the sibling site changed certificates")
				}
			}
		}
		return nil
	}
	if err := sample(); err != nil {
		t.Fatal(err)
	}
	stop, done := make(chan struct{}), make(chan error, 1)
	go func() {
		tick := time.NewTicker(25 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				done <- sample()
				return
			case <-tick.C:
				if err := sample(); err != nil {
					done <- err
					return
				}
			}
		}
	}()
	wait := sync.OnceValues(func() (map[string]int, error) {
		close(stop)
		err := <-done
		return leaves, err
	})
	return wait
}
