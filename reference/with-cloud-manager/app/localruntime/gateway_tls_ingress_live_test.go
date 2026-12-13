package localruntime

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

func TestLiveTLSIngressCertificateCutover(t *testing.T) {
	caddy := os.Getenv("CMP_TEST_DELIVERY_CADDY")
	if caddy == "" {
		t.Skip("CMP_TEST_DELIVERY_CADDY is unset")
	}
	t.Setenv("CMP_TEST_CERTIFICATE_CUTOVER_STRICT", "1")
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	const domain, sibling = "managed.example.test", "sibling.example.test"
	caPath, issue := certificateBindingFixtureCA(t, root)
	first, firstPath := issue(domain, "old", 2)
	other, otherPath := issue(sibling, "sibling", 3)
	_, brokenPath := issue(domain, "broken", 4)
	selfProfile, nextPath := filepath.Join(root, "self-sign.json"), filepath.Join(root, "new-leaf")
	retirementFixtureJSON(t, selfProfile, delivery.GatewaySelfSignedCertificateProfile{Domain: domain, Version: "new"})
	next, err := delivery.GenerateGatewaySelfSignedCertificate(selfProfile, nextPath)
	if err != nil {
		t.Fatal(err)
	}
	appendIngressFixtureTrust(t, caPath, nextPath)
	state := filepath.Join(root, "state")
	if err := os.Mkdir(state, 0700); err != nil {
		t.Fatal(err)
	}
	var unhealthy atomic.Bool
	holdStarted, release := make(chan struct{}), make(chan struct{})
	releaseHold := sync.OnceFunc(func() { close(release) })
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/hold":
			close(holdStarted)
			select {
			case <-release:
				if _, err := io.WriteString(w, "completed"); err != nil {
					t.Error(err)
				}
			case <-r.Context().Done():
				t.Error(r.Context().Err())
			}
		case "/headers":
			if r.Header.Get("X-Forwarded-For") != "127.0.0.1" || r.Header.Get("X-Forwarded-Proto") != "https" ||
				r.Header.Get("Forwarded") != "" || r.Header.Get("X-Real-IP") != "" {
				t.Error("the ingress or Caddy did not preserve the verified forwarding boundary")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			if unhealthy.Load() && strings.HasPrefix(r.Host, domain) {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	t.Cleanup(upstream.Close)
	t.Cleanup(releaseHold)
	bundle, err := delivery.PrepareCompose(delivery.Application{Name: "ingress-test", Version: "v1", Template: "web",
		Image: "nginx@sha256:" + strings.Repeat("a", 64), Port: 8080, HealthPath: "/readyz"},
		delivery.ComposeTarget{Binary: "/usr/bin/docker", Socket: "/var/run/docker.sock", EngineID: "fixture",
			Port: upstream.Listener.Addr().(*net.TCPAddr).Port}, root)
	if err != nil {
		t.Fatal(err)
	}
	bundlePath := filepath.Join(filepath.Dir(bundle.Profile), "bundle.json")
	gatewayPath := filepath.Join(root, "gateway.json")
	profile := delivery.GatewayProfile{Name: "sites", Version: "config-a", AdminSocket: filepath.Join(root, "a.sock"),
		TLSPort: retirementFixturePort(t), RootCA: caPath,
		TLSIngress: &delivery.GatewayTLSIngress{ListenIP: "127.0.0.1", BackendSocket: filepath.Join(root, "b.sock"), StateDir: state},
		Sites:      []delivery.SiteBinding{{Domain: domain, Bundle: bundlePath}, {Domain: sibling, Bundle: bundlePath}}}
	retirementFixtureJSON(t, gatewayPath, profile)
	raw, err := delivery.GatewayBootstrap(gatewayPath)
	if err != nil {
		t.Fatal(err)
	}
	var caddyConfig map[string]any
	if err := json.Unmarshal(raw, &caddyConfig); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	startCertificateFixtureCaddy(t, ctx, root, caddy, profile.AdminSocket, caddyConfig)
	stopIngress := startTLSIngressFixture(t, gatewayPath, profile.TLSPort)
	gateway, err := delivery.LoadGateway(gatewayPath)
	if err != nil {
		t.Fatal(err)
	}
	routes, err := gateway.Plan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	allow := func(context.Context) error { return nil }
	if ready, wrote, err := gateway.Execute(ctx, routes, true, allow); ready || !wrote || err == nil {
		t.Fatal("fixture did not install Caddy routes with the ingress TLS slots empty")
	}
	bindProfile := func(domain, version, dir string) string {
		t.Helper()
		path := filepath.Join(root, "bind-"+version+".json")
		retirementFixtureJSON(t, path, delivery.GatewayCertificateBindingProfile{Gateway: gatewayPath, Domain: domain, Version: version, Bundle: dir})
		return path
	}
	firstBinding := bindProfile(domain, first.Version, firstPath)
	otherBinding := bindProfile(sibling, other.Version, otherPath)
	nextBinding := bindProfile(domain, next.Version, nextPath)
	brokenBinding := bindProfile(domain, "broken", brokenPath)
	cfg := collectorConfig{CertificateBindings: []string{firstBinding, otherBinding, nextBinding, brokenBinding}}
	plan := func(binding string) Operation {
		t.Helper()
		target, err := delivery.DescribeGatewayCertificateTarget(binding)
		if err != nil {
			t.Fatal(err)
		}
		input := certificatePreflightInput{Profile: target.ConsoleKey(), Generation: target.Generation}
		p, err := prepareCertificatePreflight(ctx, input, binding)
		if err != nil || p == nil || !target.TLSIngress || !input.matchesCatalogPlan(certificateTargets{input.Profile: target}, *p) {
			t.Fatalf("ingress preflight did not match the published version: %v", err)
		}
		return Operation{OperationInput: OperationInput{ID: "tls-ingress-test", Plan: *p}}
	}
	execute := func(op Operation, write bool, gate operationGate, want string, changed, failed bool) {
		t.Helper()
		value, dispatched, err := siteCertificateBindingOperation(ctx, cfg, op, write, gate)
		if value != want || dispatched != changed || (err != nil) != failed {
			t.Fatalf("version %s: got (%q,%t,%v), want (%q,%t,error=%t)", op.Plan.Version, value, dispatched, err, want, changed, failed)
		}
	}
	execute(plan(firstBinding), true, allow, "bound", true, false)
	execute(plan(otherBinding), true, allow, "bound", true, false)
	caddyRevision := ingressFixtureCaddyRevision(t, profile.AdminSocket)
	client, siteURL := ingressFixtureClient(t, caPath, domain, profile.TLSPort)
	verifyIngressHeaders(t, client, siteURL, sibling)
	inFlight := beginIngressFixtureRequest(t, client, siteURL, holdStarted)
	replacement := plan(nextBinding)
	cutover := watchCertificateBindingCutover(t, gateway, first.LeafSHA, next.LeafSHA, other.LeafSHA)
	execute(replacement, true, allow, "bound", true, false)
	cutover()
	releaseHold()
	if observed := <-inFlight; observed.err != nil || observed.body != "completed" || observed.leaf != first.LeafSHA {
		t.Fatalf("in-flight HTTPS request was interrupted or changed identity: %+v", observed)
	}
	execute(replacement, false, nil, "bound", false, false)
	rejected := plan(brokenBinding)
	execute(rejected, true, func(context.Context) error {
		unhealthy.Store(true)
		return nil
	}, "rolled_back", true, true)
	unhealthy.Store(false)
	execute(rejected, true, allow, "", false, true)
	execute(replacement, false, nil, "bound", false, false)
	stopIngress()
	startTLSIngressFixture(t, gatewayPath, profile.TLSPort)
	execute(replacement, false, nil, "bound", false, false)
	if ingressFixtureCaddyRevision(t, profile.AdminSocket) != caddyRevision {
		t.Fatal("a certificate switch or rollback changed the Caddy configuration")
	}
}

func appendIngressFixtureTrust(t *testing.T, rootCA, bundle string) {
	t.Helper()
	trusted, err := os.ReadFile(rootCA)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := os.ReadFile(filepath.Join(bundle, "certificate.pem"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rootCA, append(trusted, leaf...), 0600); err != nil {
		t.Fatal(err)
	}
}

func startTLSIngressFixture(t *testing.T, profile string, port int) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- delivery.ServeGatewayTLSIngress(ctx, profile, os.Stderr) }()
	stop := sync.OnceFunc(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(stop)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 100*time.Millisecond)
		if err == nil {
			if err := conn.Close(); err != nil {
				t.Fatal(err)
			}
			return stop
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("TLS ingress did not start")
	return stop
}

func ingressFixtureClient(t *testing.T, caPath, domain string, port int) (*http.Client, string) {
	t.Helper()
	raw, err := os.ReadFile(caPath)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(raw) {
		t.Fatal("invalid fixture CA")
	}
	transport := &http.Transport{ForceAttemptHTTP2: true, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots},
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		},
	}
	t.Cleanup(transport.CloseIdleConnections)
	return &http.Client{Transport: transport, Timeout: 15 * time.Second}, "https://" + net.JoinHostPort(domain, strconv.Itoa(port))
}

func verifyIngressHeaders(t *testing.T, client *http.Client, siteURL, sibling string) {
	t.Helper()
	for _, check := range []struct {
		host string
		want int
	}{{"", http.StatusNoContent}, {sibling, http.StatusMisdirectedRequest}} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, siteURL+"/headers", nil)
		if err != nil {
			t.Fatal(err)
		}
		if check.host != "" {
			req.Host = check.host
		}
		req.Header.Set("Forwarded", "for=198.51.100.9;proto=http")
		req.Header.Set("X-Forwarded-For", "198.51.100.9")
		req.Header.Set("X-Forwarded-Proto", "http")
		req.Header.Set("X-Real-IP", "198.51.100.9")
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if err := res.Body.Close(); err != nil || res.StatusCode != check.want {
			t.Fatalf("unexpected ingress response: %d %v", res.StatusCode, err)
		}
	}
}

type ingressFixtureResponse struct {
	leaf, body string
	err        error
}

func beginIngressFixtureRequest(t *testing.T, client *http.Client, siteURL string, started <-chan struct{}) <-chan ingressFixtureResponse {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, siteURL+"/hold", nil)
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan ingressFixtureResponse, 1)
	go func() {
		res, err := client.Do(req)
		if err != nil {
			result <- ingressFixtureResponse{err: err}
			return
		}
		raw, err := io.ReadAll(res.Body)
		result <- ingressFixtureResponse{body: string(raw),
			leaf: fmt.Sprintf("%x", sha256.Sum256(res.TLS.PeerCertificates[0].Raw)),
			err:  errors.Join(err, res.Body.Close())}
	}()
	select {
	case <-started:
	case early := <-result:
		t.Fatalf("in-flight HTTPS request failed before cutover: %+v", early)
	case <-time.After(5 * time.Second):
		t.Fatal("in-flight request did not reach the upstream")
	}
	return result
}

func ingressFixtureCaddyRevision(t *testing.T, socket string) string {
	t.Helper()
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	defer transport.CloseIdleConnections()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://localhost/config/apps", nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := (&http.Client{Transport: transport, Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if err := res.Body.Close(); err != nil || res.StatusCode != http.StatusOK || res.Header.Get("ETag") == "" {
		t.Fatalf("could not confirm the Caddy configuration: %d %v", res.StatusCode, err)
	}
	return res.Header.Get("ETag")
}
