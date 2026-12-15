package localruntime

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func verifyNativeLNMPGateway(t *testing.T, private, caddy string, originPort int, active, stale delivery.NativeLNMPReleaseBundle,
	advance func() delivery.NativeLNMPReleaseBundle,
) {
	t.Helper()
	ctx := t.Context()
	gatewayDir := filepath.Join(private, "gateway")
	if err := os.Mkdir(gatewayDir, 0700); err != nil {
		t.Fatal(err)
	}
	const domain, sibling = "native.example.test", "sibling.example.test"
	ca, signedCertificate := certificateBindingFixtureCA(t, gatewayDir)
	initialCert, initialDir := signedCertificate(domain, "initial", 101)
	siblingCert, siblingDir := signedCertificate(sibling, "sibling", 102)
	path := filepath.Join(gatewayDir, "gateway.json")
	profile := delivery.GatewayProfile{Name: "sites", Version: "adopt", AdminSocket: filepath.Join(gatewayDir, "caddy.sock"),
		RootCA: ca, TLSPort: retirementFixturePort(t), Lifecycle: "adopt",
		Sites: []delivery.SiteBinding{{Domain: domain, NativeLNMP: &active}, {Domain: sibling, NativeLNMP: &active}},
	}
	startNativeGatewayFixture(t, gatewayDir, caddy, profile, []int{originPort, originPort}, initialDir, siblingDir)
	load := func(p delivery.GatewayProfile) *delivery.Gateway {
		t.Helper()
		retirementFixtureJSON(t, path, p)
		g, err := delivery.LoadGateway(path)
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	requirePlan := func(g *delivery.Gateway) delivery.GatewayIntent {
		t.Helper()
		plan, err := g.Plan(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return plan
	}
	allow := func(context.Context) error { return nil }
	revision := ingressFixtureCaddyRevision(t, profile.AdminSocket)
	wrongVersion := profile
	wrongVersion.Sites = []delivery.SiteBinding{{Domain: domain, NativeLNMP: &stale}, {Domain: sibling, NativeLNMP: &stale}}
	connector := agent{config: collectorConfig{GatewayReleaseProfiles: []string{path}}}
	webPreflight := func(p delivery.GatewayProfile) (*OperationPlan, error) {
		t.Helper()
		retirementFixtureJSON(t, path, p)
		targets, loaded, err := loadGatewayReleaseCatalog(ctx, connector.config.GatewayReleaseProfiles)
		if err != nil || len(targets) != 1 {
			t.Fatalf("native adoption profile did not enter the gateway catalog: %v", err)
		}
		for key, target := range targets {
			return prepareGatewayRelease(ctx, loaded[key], target)
		}
		return nil, ErrMissing
	}
	if _, err := webPreflight(wrongVersion); err == nil {
		t.Fatal("an inactive native LNMP release entered a route plan")
	}
	plan, err := webPreflight(profile)
	if err != nil || plan == nil || plan.Action != "adopt" {
		t.Fatalf("native adoption could not generate a web preview: %+v %v", plan, err)
	}
	preview, valid := plan.gatewayReleaseManifest()
	if !valid || len(preview.Changes) != 1 ||
		preview.Changes[0] != (delivery.GatewayReleaseChange{Domain: domain, Action: "adopt"}) {
		t.Fatalf("native adoption preview changed more than route ownership: %+v", preview)
	}
	adoption := Operation{OperationInput: OperationInput{ID: "native-adoption", Plan: *plan}}
	denied := errors.New("fixture approval refused")
	if state, wrote, err := connector.gatewayReleaseOperation(ctx, adoption, true, func(context.Context) error { return denied }); state != "" || wrote || !errors.Is(err, denied) {
		t.Fatalf("native origin adoption ignored approval: %q %t %v", state, wrote, err)
	}
	if ingressFixtureCaddyRevision(t, profile.AdminSocket) != revision {
		t.Fatal("rejected native origin plan changed Caddy")
	}
	load(wrongVersion)
	if state, wrote, err := connector.gatewayReleaseOperation(ctx, adoption, true, func(context.Context) error {
		t.Fatal("a changed native adoption catalog requested write authorization")
		return denied
	}); state != "" || wrote || !errors.Is(err, ErrConflict) {
		t.Fatalf("native adoption ignored catalog drift: %q %t %v", state, wrote, err)
	}
	load(profile)
	authorizedAt := time.Now().UTC()
	if state, wrote, err := connector.gatewayReleaseOperation(ctx, adoption, true, allow); state != "running" || !wrote || err != nil {
		t.Fatalf("adopt native origin through web release: %q %t %v", state, wrote, err)
	}
	adoption.WriteAuthorizedAt = &authorizedAt
	if state, wrote, err := connector.gatewayReleaseOperation(ctx, adoption, false, nil); state != "running" || wrote || err != nil {
		t.Fatalf("read back adopted origin: %q %t %v", state, wrote, err)
	}

	profile.Lifecycle, profile.Version = "", "serving"
	g := load(profile)
	nextCert, nextDir := signedCertificate(domain, "rotated", 103)
	bind := filepath.Join(gatewayDir, "certificate-binding.json")
	retirementFixtureJSON(t, bind, delivery.GatewayCertificateBindingProfile{
		Gateway: path, Domain: domain, Version: nextCert.Version, Bundle: nextDir,
	})
	binding, err := PlanSiteCertificateBinding(ctx, bind)
	if err != nil {
		t.Fatal(err)
	}
	op := Operation{OperationInput: OperationInput{ID: "native-cert", Plan: binding}}
	if state, wrote, err := siteCertificateBindingOperation(ctx, collectorConfig{CertificateBindings: []string{bind}}, op, true, allow); state != "bound" || !wrote || err != nil {
		t.Fatalf("rotate native site certificate: %q %t %v", state, wrote, err)
	}
	sites, err := g.CheckTLS(ctx, 0)
	if err != nil || len(sites) != 2 || sites[0].CertificateSHA256 != nextCert.LeafSHA ||
		sites[0].CertificateSHA256 == initialCert.LeafSHA || sites[1].CertificateSHA256 != siblingCert.LeafSHA {
		t.Fatalf("unexpected native site certificate readback: %+v %v", sites, err)
	}
	if body := retirementGatewayBody(t, ctx, profile, domain); body != "v3" {
		t.Fatalf("unexpected native site at the gateway: %q", body)
	}

	profile.Version, profile.Lifecycle, profile.RetireDomains = "retire", "retire", []string{domain}
	profile.Sites = []delivery.SiteBinding{{Domain: sibling, NativeLNMP: &active}}
	g = load(profile)
	old := requirePlan(g)
	next := advance()
	revision = ingressFixtureCaddyRevision(t, profile.AdminSocket)
	if ready, wrote, err := g.Execute(ctx, old, true, allow); ready || wrote || err == nil {
		t.Fatalf("old upstream approval survived an actual LNMP release: %t %t %v", ready, wrote, err)
	}
	if ingressFixtureCaddyRevision(t, profile.AdminSocket) != revision {
		t.Fatal("a drifted native release changed Caddy routes")
	}
	profile.Sites[0].NativeLNMP = &next
	g = load(profile)
	intent := requirePlan(g)
	if ready, wrote, err := g.Execute(ctx, intent, true, allow); !ready || !wrote || err != nil {
		t.Fatalf("remove native domain route: %t %t %v", ready, wrote, err)
	}
	if retired, kept := retirementGatewayBody(t, ctx, profile, domain), retirementGatewayBody(t, ctx, profile, sibling); retired == "v4" || kept != "v4" {
		t.Fatalf("unrelated alias or retired route was changed incorrectly: retired=%q kept=%q", retired, kept)
	}
}

func startNativeGatewayFixture(t *testing.T, root, caddy string, profile delivery.GatewayProfile, ports []int, bundleDirs ...string) {
	t.Helper()
	var routes, policies, certificates []map[string]any
	for i, site := range profile.Sites {
		tag := "plumego-cert-" + site.Domain
		id := "plumego-site-" + profile.Name + "-" + site.Domain
		if i == 0 {
			id = "installed-by-operator"
		}
		routes = append(routes, map[string]any{"@id": id, "terminal": true,
			"match":  []map[string][]string{{"host": {site.Domain}}},
			"handle": []map[string]any{{"handler": "reverse_proxy", "upstreams": []map[string]string{{"dial": fmt.Sprintf("127.0.0.1:%d", ports[i])}}}},
		})
		policies = append(policies, map[string]any{"match": map[string][]string{"sni": {site.Domain}},
			"certificate_selection": map[string][]string{"any_tag": {tag}}})
		certificates = append(certificates, map[string]any{"certificate": filepath.Join(bundleDirs[i], "certificate.pem"),
			"key": filepath.Join(bundleDirs[i], "private-key.pem"), "tags": []string{tag}})
	}
	startCertificateFixtureCaddy(t, t.Context(), root, caddy, profile.AdminSocket, map[string]any{
		"admin": map[string]string{"listen": "unix/" + profile.AdminSocket},
		"apps": map[string]any{
			"http": map[string]any{"servers": map[string]any{profile.Name: map[string]any{
				"listen": []string{net.JoinHostPort("127.0.0.1", strconv.Itoa(profile.TLSPort))}, "routes": routes,
				"automatic_https": map[string]bool{"disable": true}, "tls_connection_policies": policies,
			}}},
			"tls": map[string]any{"certificates": map[string]any{"load_files": certificates}},
		},
	})
}
