//go:build linux || darwin

package apitest

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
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

const acmeDrillDomain = "managed-acme.example.test"

type acmeDrillAuthority struct {
	blockOrders       atomic.Bool
	rejectedOrders    atomic.Int64
	directory, rootCA string
	listenerCA        string
}

func newACMEDrillAuthority(t *testing.T, directory, rootEndpoint, authorityPEM, root string) *acmeDrillAuthority {
	t.Helper()
	upstream, err := url.Parse(directory)
	if err != nil || upstream.Scheme != "https" || upstream.Host == "" || upstream.Path != "/dir" {
		t.Fatalf("an isolated Pebble HTTPS directory is required: %v", err)
	}
	raw, err := os.ReadFile(authorityPEM)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(raw) {
		t.Fatal("invalid Pebble listener trust file")
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{
		MinVersion: tls.VersionTLS12, RootCAs: pool, ServerName: os.Getenv("CMP_TEST_ACME_AUTHORITY_NAME"),
	}}
	t.Cleanup(transport.CloseIdleConnections)
	result := &acmeDrillAuthority{rootCA: filepath.Join(root, "site-ca.pem"), listenerCA: filepath.Join(root, "relay-ca.pem")}
	writeACMEDrillFile(t, result.rootCA, acmeDrillRoot(t, transport, rootEndpoint))
	// 保留 Host，确保 Pebble 用客户端实际使用的地址验证 JWS 并生成后续链接。
	relay := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: upstream.Scheme, Host: upstream.Host})
	relay.Transport = transport
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/order-plz" && result.blockOrders.Load():
			result.rejectedOrders.Add(1)
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusServiceUnavailable)
			if _, err := io.WriteString(w, `{"type":"urn:ietf:params:acme:error:serverInternal","detail":"isolated renewal failure","status":503}`); err != nil {
				t.Error(err)
			}
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/draft-ietf-acme-ari-03/renewalInfo/"):
			// 缩短演练的续期窗口，签发和域名验证仍由 Pebble 完成。
			now := time.Now().UTC().Truncate(time.Second)
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Retry-After", "300")
			if err := json.NewEncoder(w).Encode(map[string]any{"suggestedWindow": map[string]time.Time{
				"start": now.Add(16 * time.Second), "end": now.Add(18 * time.Second),
			}}); err != nil {
				t.Error(err)
			}
		default:
			relay.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(server.Close)
	writeACMEDrillFile(t, result.listenerCA, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
	result.directory = server.URL + "/dir"
	return result
}

func acmeDrillRoot(t *testing.T, transport *http.Transport, endpoint string) []byte {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, endpoint, nil)
	if err != nil || req.URL.Scheme != "https" {
		t.Fatalf("an isolated Pebble HTTPS root endpoint is required: %v", err)
	}
	response, err := (&http.Client{Transport: transport, Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, 64<<10+1))
	if err := errors.Join(err, response.Body.Close()); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || len(raw) > 64<<10 {
		t.Fatalf("unexpected Pebble trust response: %d", response.StatusCode)
	}
	return raw
}

func issueACMEDrillCertificate(t *testing.T, root, binary string, httpPort int, ca *acmeDrillAuthority) (string, delivery.GatewayACMEEvidence) {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(upstream.Close)
	bundle, err := delivery.PrepareCompose(delivery.Application{Name: "acme-drill", Version: "v1", Template: "web",
		Image: "nginx@sha256:" + strings.Repeat("a", 64), Port: 8080, HealthPath: "/readyz"},
		delivery.ComposeTarget{Binary: "/usr/bin/docker", Socket: "/var/run/docker.sock", EngineID: "fixture",
			Port: upstream.Listener.Addr().(*net.TCPAddr).Port}, root)
	if err != nil {
		t.Fatal(err)
	}
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tlsPort := probe.Addr().(*net.TCPAddr).Port
	if err := probe.Close(); err != nil {
		t.Fatal(err)
	}
	profile := delivery.GatewayProfile{Name: "sites", Version: "v1", AdminSocket: filepath.Join(root, "caddy.sock"), TLSPort: tlsPort,
		RootCA: ca.rootCA, Sites: []delivery.SiteBinding{{Domain: acmeDrillDomain, Bundle: filepath.Join(filepath.Dir(bundle.Profile), "bundle.json")}}}
	gatewayPath := filepath.Join(root, "gateway.json")
	writeACMEDrillFile(t, gatewayPath, []byte(workspaceJSON(t, profile)))
	startACMEDrillCaddy(t, binary, root, profile, httpPort)
	gateway, err := delivery.LoadGateway(gatewayPath)
	if err != nil {
		t.Fatal(err)
	}
	route, err := gateway.Plan(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	allow := func(context.Context) error { return nil }
	if ready, wrote, err := gateway.Execute(t.Context(), route, true, allow); ready || !wrote || err == nil {
		t.Fatal("Caddy did not apply the routes with certificates pending")
	}
	issuerPath := filepath.Join(root, "acme.json")
	writeACMEDrillFile(t, issuerPath, []byte(workspaceJSON(t, delivery.GatewayACMEProfile{
		Gateway: gatewayPath, Domain: acmeDrillDomain, Version: "v1", Email: "fixture@example.test",
		Directory: ca.directory, AuthorityCA: ca.listenerCA, AcceptTerms: true,
	})))
	intent, err := delivery.PlanGatewayACME(t.Context(), issuerPath)
	if err != nil {
		t.Fatal(err)
	}
	state, wrote, evidence, err := delivery.ExecuteGatewayACME(t.Context(), issuerPath, intent, true, allow)
	if err != nil || !wrote || state != "acme_managed" || evidence == nil || !evidence.Valid() {
		t.Fatalf("initial issuance failed: %s %t %v", state, wrote, err)
	}
	return gatewayPath, *evidence
}

func startACMEDrillCaddy(t *testing.T, binary, root string, profile delivery.GatewayProfile, httpPort int) {
	t.Helper()
	listenIP := os.Getenv("CMP_TEST_ACME_HTTP_LISTEN_IP")
	if listenIP != "" && net.ParseIP(listenIP) == nil {
		t.Fatal("CMP_TEST_ACME_HTTP_LISTEN_IP must be an IP address")
	}
	config := map[string]any{"admin": map[string]string{"listen": "unix/" + profile.AdminSocket}, "apps": map[string]any{
		"tls": map[string]any{"automation": map[string]string{"renew_interval": "1s"}},
		"http": map[string]any{"http_port": httpPort, "servers": map[string]any{
			profile.Name: map[string]any{"listen": []string{"127.0.0.1:" + strconv.Itoa(profile.TLSPort)}, "routes": []any{},
				"automatic_https": map[string]bool{"disable": true}, "tls_connection_policies": []any{map[string]any{}}},
			"challenge": map[string]any{"listen": []string{net.JoinHostPort(listenIP, strconv.Itoa(httpPort))}, "routes": []any{},
				"automatic_https": map[string]bool{"disable": true}},
		}},
	}}
	path := filepath.Join(root, "caddy.json")
	writeACMEDrillFile(t, path, []byte(workspaceJSON(t, config)))
	ctx, cancel := context.WithCancel(context.WithoutCancel(t.Context()))
	cmd := exec.CommandContext(ctx, binary, "run", "--config", path)
	cmd.Env = append(os.Environ(), "XDG_CONFIG_HOME="+root, "XDG_DATA_HOME="+root)
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 4 * time.Second
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		if err := cmd.Wait(); err != nil && !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	})
	waitForACMEDrill(t, "protected Caddy administration socket", 8*time.Second, func() bool {
		info, err := os.Lstat(profile.AdminSocket)
		if errors.Is(err, os.ErrNotExist) {
			return false
		}
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode()&os.ModeSocket == 0 {
			t.Fatal("Caddy did not create a Unix socket")
		}
		if err := os.Chmod(profile.AdminSocket, 0600); err != nil {
			t.Fatal(err)
		}
		conn, err := net.DialTimeout("unix", profile.AdminSocket, 100*time.Millisecond)
		if err != nil {
			return false
		}
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
		return true
	})
}

func writeACMEDrillFile(t *testing.T, path string, raw []byte) {
	t.Helper()
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
}

func waitForACMEDrill(t *testing.T, step string, within time.Duration, ready func() bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), within)
	defer cancel()
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for !ready() {
		select {
		case <-ctx.Done():
			t.Fatalf("timed out waiting for %s: %v", step, ctx.Err())
		case <-tick.C:
		}
	}
}
