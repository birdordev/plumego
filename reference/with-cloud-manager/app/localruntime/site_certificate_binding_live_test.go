package localruntime

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func TestLiveSiteCertificateBinding(t *testing.T) {
	testLiveCertificateBinding(t, false)
}

func TestLiveSelfSignedCertificateBinding(t *testing.T) {
	testLiveCertificateBinding(t, true)
}

func testLiveCertificateBinding(t *testing.T, selfSigned bool) {
	t.Helper()
	caddy := os.Getenv("CMP_TEST_DELIVERY_CADDY")
	if caddy == "" {
		t.Skip("CMP_TEST_DELIVERY_CADDY is unset")
	}
	ctx := t.Context()
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}

	caPath, issue := certificateBindingFixtureCA(t, root)
	const domain, sibling = "managed.example.test", "sibling.example.test"
	first, firstPath := issue(domain, "v1", 2)
	var next delivery.GatewayCertificateBundle
	var nextPath string
	if selfSigned {
		selfSignProfile := filepath.Join(root, "self-sign.json")
		retirementFixtureJSON(t, selfSignProfile, delivery.GatewaySelfSignedCertificateProfile{Domain: domain, Version: "v2", ValidDays: 2})
		nextPath = filepath.Join(root, "self-signed-v2")
		var err error
		next, err = delivery.GenerateGatewaySelfSignedCertificate(selfSignProfile, nextPath)
		if err != nil || !next.SelfSigned {
			t.Fatalf("self-signed certificate generation failed: %v", err)
		}
	} else {
		next, nextPath = issue(domain, "v2", 3)
	}
	siblingCert, siblingPath := issue(sibling, "v1-other", 4)
	invalidImport := filepath.Join(root, "mismatched-import.json")
	retirementFixtureJSON(t, invalidImport, delivery.GatewayCertificateImport{Domain: domain, Version: "mismatched",
		Certificate: filepath.Join(firstPath, "certificate.pem"), PrivateKey: filepath.Join(nextPath, "private-key.pem")})
	invalidDestination := filepath.Join(root, "bundle-mismatched")
	if _, err := delivery.ImportGatewayCertificate(invalidImport, invalidDestination); err == nil {
		t.Fatal("certificate with a mismatched private key was imported")
	}
	if _, err := os.Lstat(invalidDestination); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("invalid import left a version directory: %v", err)
	}
	var upstreamStatus atomic.Int32
	upstreamStatus.Store(http.StatusNoContent)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(int(upstreamStatus.Load()))
	}))
	defer upstream.Close()
	bundle, err := delivery.PrepareCompose(delivery.Application{
		Name: "cert-site", Version: "v1", Template: "web",
		Image: "nginx@sha256:" + strings.Repeat("f", 64), Port: 8080, HealthPath: "/readyz",
	}, delivery.ComposeTarget{Binary: "/usr/bin/docker", Socket: "/var/run/docker.sock", EngineID: "fixture",
		Port: upstream.Listener.Addr().(*net.TCPAddr).Port}, root)
	if err != nil {
		t.Fatal(err)
	}
	bundlePath := filepath.Join(filepath.Dir(bundle.Profile), "bundle.json")
	gatewayPath := filepath.Join(root, "gateway.json")
	profile := delivery.GatewayProfile{Name: "sites", Version: "config-a", AdminSocket: filepath.Join(root, "caddy.sock"),
		TLSPort: retirementFixturePort(t), RootCA: caPath, Sites: []delivery.SiteBinding{
			{Domain: domain, Bundle: bundlePath}, {Domain: sibling, Bundle: bundlePath},
		}}
	retirementFixtureJSON(t, gatewayPath, profile)
	startCertificateBindingCaddy(t, ctx, root, caddy, profile, sibling, siblingPath)
	gateway, err := delivery.LoadGateway(gatewayPath)
	if err != nil {
		t.Fatal(err)
	}
	routePlan, err := gateway.Plan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	allow := func(context.Context) error { return nil }
	if ready, wrote, err := gateway.Execute(ctx, routePlan, true, allow); ready || !wrote || err == nil {
		t.Fatal("fixture did not install routes with the first certificate slot empty")
	}

	bindProfile := func(bundlePath, version string) string {
		t.Helper()
		path := filepath.Join(root, "bind-"+version+".json")
		retirementFixtureJSON(t, path, delivery.GatewayCertificateBindingProfile{
			Gateway: gatewayPath, Domain: domain, Version: version, Bundle: bundlePath,
		})
		return path
	}
	firstProfile, nextProfile := bindProfile(firstPath, first.Version), bindProfile(nextPath, next.Version)
	cfg := collectorConfig{CertificateBindings: []string{firstProfile, nextProfile}}
	plan := func(path string) Operation {
		t.Helper()
		p, err := PlanSiteCertificateBinding(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		return Operation{OperationInput: OperationInput{ID: "certificate-fixture", Plan: p}}
	}
	check := func(op Operation, execute bool, gate operationGate, state string, wrote, failed bool) {
		t.Helper()
		actual, dispatched, err := siteCertificateBindingOperation(ctx, cfg, op, execute, gate)
		if actual != state || dispatched != wrote || (err != nil) != failed {
			t.Fatalf("certificate %s: got (%q,%t,%v), want (%q,%t,error=%t)", op.Plan.Version, actual, dispatched, err, state, wrote, failed)
		}
	}
	assertLeaves := func(expected string) {
		t.Helper()
		status, err := gateway.CheckTLS(ctx, 0)
		if err != nil || len(status) != 2 || status[0].Domain != domain || status[0].CertificateSHA256 != expected ||
			status[1].Domain != sibling || status[1].CertificateSHA256 != siblingCert.LeafSHA {
			t.Fatalf("site or sibling certificate mismatch: %+v %v", status, err)
		}
	}
	install := plan(firstProfile)
	check(install, true, func(context.Context) error { return errors.New("approval rejected") }, "", false, true)
	check(install, true, allow, "bound", true, false)
	check(install, false, nil, "bound", false, false)
	assertLeaves(first.LeafSHA)
	var priorTrust, combinedTrust []byte
	if selfSigned {
		if _, err := delivery.DescribeGatewayCertificateTarget(nextProfile); err == nil {
			t.Fatal("an untrusted self-signed version entered the site catalog")
		}
		priorTrust, err = os.ReadFile(caPath)
		if err != nil {
			t.Fatal(err)
		}
		leaf, err := os.ReadFile(filepath.Join(nextPath, "certificate.pem"))
		if err != nil {
			t.Fatal(err)
		}
		combinedTrust = append(append([]byte(nil), priorTrust...), leaf...)
		if err := os.WriteFile(caPath, combinedTrust, 0600); err != nil {
			t.Fatal(err)
		}
		gateway, err = delivery.LoadGateway(gatewayPath)
		if err != nil {
			t.Fatal(err)
		}
	}

	targets, paths, err := describeCertificateTargets(ctx, cfg.CertificateBindings)
	if err != nil || len(targets) != 2 {
		t.Fatalf("certificate catalog is incomplete: %d %v", len(targets), err)
	}
	consolePlan := func() Operation {
		t.Helper()
		for key, target := range targets {
			if target.Version != next.Version {
				continue
			}
			work := certificatePreflightInput{Profile: key, Generation: target.Generation}
			planned, err := prepareCertificatePreflight(ctx, work, paths[key])
			if err != nil || planned == nil || !work.matchesCatalogPlan(targets, *planned) {
				t.Fatalf("preflight did not prepare the catalog certificate: %v", err)
			}
			manifest, err := delivery.ParseGatewayCertificateManifest(planned.Manifest)
			if err != nil || manifest.SelfSigned != selfSigned || target.SelfSigned != selfSigned {
				t.Fatalf("catalog or plan lost the self-signed certificate status: %v", err)
			}
			return Operation{OperationInput: OperationInput{ID: "certificate-fixture", Plan: *planned}}
		}
		t.Fatal("next certificate was not published")
		return Operation{}
	}
	bind := consolePlan()
	if selfSigned {
		check(bind, true, func(context.Context) error {
			return os.WriteFile(caPath, priorTrust, 0600)
		}, "", false, true)
		assertLeaves(first.LeafSHA)
		if err := os.WriteFile(caPath, combinedTrust, 0600); err != nil {
			t.Fatal(err)
		}
	}
	check(bind, true, func(ctx context.Context) error {
		setCaddyCertificateFixtureSetting(t, ctx, profile.AdminSocket, profile.Name)
		return nil
	}, "", true, true)
	assertLeaves(first.LeafSHA)
	bind = consolePlan()
	check(bind, true, func(context.Context) error {
		upstreamStatus.Store(http.StatusBadGateway)
		return nil
	}, "rolled_back", true, true)
	upstreamStatus.Store(http.StatusNoContent)
	assertLeaves(first.LeafSHA)
	check(bind, false, nil, "", false, true)
	bind = consolePlan()
	verifyCutover := watchCertificateBindingCutover(t, gateway, first.LeafSHA, next.LeafSHA, siblingCert.LeafSHA)
	check(bind, true, allow, "bound", true, false)
	verifyCutover()
	assertLeaves(next.LeafSHA)
	check(bind, false, nil, "bound", false, false)
}

func watchCertificateBindingCutover(t *testing.T, gateway *delivery.Gateway, previous, next, sibling string) func() {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	type observation struct {
		gaps [2]int
		err  error
	}
	ready, result := make(chan struct{}), make(chan observation, 1)
	go func() {
		tick := time.NewTicker(5 * time.Millisecond)
		defer tick.Stop()
		started := false
		var checked observation
		for {
			sites, err := gateway.CheckTLS(ctx, 0)
			if len(sites) != 2 {
				checked.err = fmt.Errorf("incomplete HTTPS cutover check: %+v: %v", sites, err)
				result <- checked
				return
			}
			for i, site := range sites {
				if started && site.TLS == "unavailable" {
					checked.gaps[i]++
					continue
				}
				match := i == 0 && (site.CertificateSHA256 == previous || started && site.CertificateSHA256 == next) ||
					i == 1 && site.CertificateSHA256 == sibling
				if !match || site.TLS != "valid" || site.HTTPStatus != http.StatusNoContent {
					checked.err = fmt.Errorf("unexpected HTTPS result during certificate cutover: %+v: %v", site, err)
					result <- checked
					return
				}
			}
			if !started {
				started = true
				close(ready)
			}
			if sites[0].CertificateSHA256 == next && sites[1].CertificateSHA256 == sibling {
				result <- checked
				return
			}
			select {
			case <-ctx.Done():
				checked.err = ctx.Err()
				result <- checked
				return
			case <-tick.C:
			}
		}
	}()
	select {
	case <-ready:
	case checked := <-result:
		cancel()
		t.Fatalf("could not verify the old leaf before certificate cutover: %v", checked.err)
	}
	return func() {
		t.Helper()
		defer cancel()
		checked := <-result
		if checked.err != nil {
			t.Fatal(checked.err)
		}
		t.Logf("fresh HTTPS checks unavailable during cutover: target=%d sibling=%d", checked.gaps[0], checked.gaps[1])
		if os.Getenv("CMP_TEST_CERTIFICATE_CUTOVER_STRICT") == "1" && checked.gaps != [2]int{} {
			t.Fatal("certificate cutover did not preserve uninterrupted HTTPS")
		}
	}
}

func setCaddyCertificateFixtureSetting(t *testing.T, ctx context.Context, socket, server string) {
	t.Helper()
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}, Timeout: 5 * time.Second}
	url := "http://localhost/config/apps/http/servers/" + server + "/automatic_https"
	request, err := http.NewRequestWithContext(ctx, http.MethodPatch, url, strings.NewReader(`{"disable":true,"disable_redirects":true}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	if err := response.Body.Close(); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK {
		t.Fatalf("concurrent fixture change rejected: %d", response.StatusCode)
	}
}

func certificateBindingFixtureCA(t *testing.T, root string) (string, func(string, string, int64) (delivery.GatewayCertificateBundle, string)) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Certificate Binding Fixture CA"},
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign, NotBefore: start, NotAfter: start.Add(365 * 24 * time.Hour)}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	caPath := filepath.Join(root, "ca.pem")
	writeCertificateFixturePEM(t, caPath, "CERTIFICATE", caDER)
	return caPath, func(domain, version string, serial int64) (delivery.GatewayCertificateBundle, string) {
		t.Helper()
		leaf := &x509.Certificate{SerialNumber: big.NewInt(serial), DNSNames: []string{domain}, NotBefore: start,
			NotAfter: start.Add(30 * 24 * time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
		private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		der, err := x509.CreateCertificate(rand.Reader, leaf, ca, &private.PublicKey, key)
		if err != nil {
			t.Fatal(err)
		}
		priv, err := x509.MarshalPKCS8PrivateKey(private)
		if err != nil {
			t.Fatal(err)
		}
		certFile, keyFile := filepath.Join(root, version+".pem"), filepath.Join(root, version+"-key.pem")
		writeCertificateFixturePEM(t, certFile, "CERTIFICATE", der)
		writeCertificateFixturePEM(t, keyFile, "PRIVATE KEY", priv)
		spec, output := filepath.Join(root, version+"-import.json"), filepath.Join(root, "bundle-"+version)
		retirementFixtureJSON(t, spec, delivery.GatewayCertificateImport{Domain: domain, Version: version, Certificate: certFile, PrivateKey: keyFile})
		result, err := delivery.ImportGatewayCertificate(spec, output)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := delivery.ImportGatewayCertificate(spec, output); err == nil {
			t.Fatal("an existing certificate bundle was overwritten")
		}
		return result, output
	}
}

func writeCertificateFixturePEM(t *testing.T, path, kind string, raw []byte) {
	t.Helper()
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: raw}), 0600); err != nil {
		t.Fatal(err)
	}
}

func startCertificateBindingCaddy(t *testing.T, ctx context.Context, root, binary string, p delivery.GatewayProfile, domain, bundle string) {
	t.Helper()
	policies := make([]map[string]any, 0, len(p.Sites))
	for _, site := range p.Sites {
		policies = append(policies, map[string]any{"match": map[string][]string{"sni": {site.Domain}},
			"certificate_selection": map[string][]string{"any_tag": {"plumego-cert-" + site.Domain}}})
	}
	config := map[string]any{
		"admin": map[string]string{"listen": "unix/" + p.AdminSocket},
		"apps": map[string]any{
			"http": map[string]any{"servers": map[string]any{p.Name: map[string]any{
				"listen": []string{net.JoinHostPort("127.0.0.1", strconv.Itoa(p.TLSPort))}, "routes": []any{},
				"automatic_https": map[string]bool{"disable": true}, "tls_connection_policies": policies,
			}}},
			"tls": map[string]any{"certificates": map[string]any{"load_files": []map[string]any{{
				"certificate": filepath.Join(bundle, "certificate.pem"), "key": filepath.Join(bundle, "private-key.pem"),
				"tags": []string{"plumego-cert-" + domain},
			}}}},
		},
	}
	startCertificateFixtureCaddy(t, ctx, root, binary, p.AdminSocket, config)
}

func startCertificateFixtureCaddy(t *testing.T, ctx context.Context, root, binary, socket string, config map[string]any) {
	t.Helper()
	path := filepath.Join(root, "caddy.json")
	retirementFixtureJSON(t, path, config)
	cmd := exec.CommandContext(ctx, binary, "run", "--config", path)
	cmd.Env = append(os.Environ(), "XDG_CONFIG_HOME="+root, "XDG_DATA_HOME="+root)
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			t.Error(err)
		}
		var exit *exec.ExitError
		if err := cmd.Wait(); err != nil && !errors.As(err, &exit) {
			t.Error(err)
		}
	})
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if err := os.Chmod(socket, 0600); err == nil {
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatal("Caddy socket did not start")
}
