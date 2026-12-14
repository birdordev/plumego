package delivery

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestLiveCaddyGateway(t *testing.T) {
	binary := os.Getenv("CMP_TEST_DELIVERY_CADDY")
	if binary == "" {
		t.Skip("CMP_TEST_DELIVERY_CADDY is unset")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	root, err := os.MkdirTemp("", "sitedel-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(root) }()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/origin-denied" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.URL.Path == "/body-check" || r.URL.Path == "/body-check-other" {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.Header().Set("X-Body-Checksum", sum(body))
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer upstream.Close()
	target := testTarget()
	target.Port = upstream.Listener.Addr().(*net.TCPAddr).Port
	bundle, err := PrepareCompose(testApp(), target, root)
	if err != nil {
		t.Fatal(err)
	}
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := probe.Addr().(*net.TCPAddr).Port
	_ = probe.Close()
	tlsServer := httptest.NewTLSServer(http.NotFoundHandler())
	cert, key, err := encodeTestCert(tlsServer)
	tlsServer.Close()
	if err != nil {
		t.Fatal(err)
	}
	certPath, keyPath := filepath.Join(root, "cert.pem"), filepath.Join(root, "key.pem")
	writeGatewayFile(t, certPath, cert)
	writeGatewayFile(t, keyPath, key)
	socket := filepath.Join(root, "caddy.sock")
	profilePath, configPath := filepath.Join(root, "profile.json"), filepath.Join(root, "caddy.json")
	profile := fmt.Appendf(nil, `{"name":"sites","version":"v1","admin_socket":%q,"tls_port":%d,"root_ca":%q,"sites":[{"domain":%q,"bundle":%q}]}`,
		socket, port, certPath, tlsServer.Certificate().DNSNames[0], filepath.Join(filepath.Dir(bundle.Profile), "bundle.json"))
	writeGatewayFile(t, profilePath, profile)
	data, err := GatewayBootstrap(profilePath)
	if err != nil {
		t.Fatal(err)
	}
	var native struct {
		Admin   json.RawMessage            `json:"admin"`
		Apps    map[string]json.RawMessage `json:"apps"`
		Logging json.RawMessage            `json:"logging"`
	}
	if err := json.Unmarshal(data, &native); err != nil {
		t.Fatal(err)
	}
	logFile := filepath.Join(root, "caddy-access.log")
	native.Logging = fmt.Appendf(nil, `{"logs":{"default":{"writer":{"output":"file","filename":%q},"encoder":{"format":"json"}}}}`, logFile)
	native.Apps["http"] = fmt.Appendf(nil, `{"servers":{"sites":{"listen":[":%d"],"routes":[],"logs":{},"automatic_https":{"disable":true},"tls_connection_policies":[{}]}}}`, port)
	native.Apps["tls"] = fmt.Appendf(nil, `{"certificates":{"load_files":[{"certificate":%q,"key":%q}]}}`, certPath, keyPath)
	data, err = json.Marshal(native)
	if err != nil {
		t.Fatal(err)
	}
	writeGatewayFile(t, configPath, data)
	cmd := exec.CommandContext(ctx, binary, "run", "--config", configPath)
	cmd.Env = append(os.Environ(), "XDG_CONFIG_HOME="+root, "XDG_DATA_HOME="+root)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); _ = cmd.Wait() }()
	for {
		if _, err := os.Stat(socket); err == nil {
			if err := os.Chmod(socket, 0600); err != nil {
				t.Fatal(err)
			}
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("Caddy did not start")
		case <-time.After(20 * time.Millisecond):
		}
	}
	gateway, err := LoadGateway(profilePath)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := gateway.Plan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ready, dispatched, err := gateway.Execute(ctx, plan, true, func(context.Context) error { return nil })
	if !ready || !dispatched || err != nil {
		t.Fatalf("native gateway did not serve the application: ready=%v dispatched=%v err=%v", ready, dispatched, err)
	}
	if ready, dispatched, err := gateway.Execute(ctx, plan, false, nil); !ready || dispatched || err != nil {
		t.Fatal("native read-only reconciliation failed")
	}
	assertLiveGatewayAccessPolicy(t, ctx, gateway, profilePath, logFile)
	assertLiveGatewayLifecycle(t, ctx, gateway, profilePath)
}

func assertLiveGatewayLifecycle(t *testing.T, ctx context.Context, gateway *Gateway, profilePath string) {
	t.Helper()
	current, tag, err := gateway.current(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var routes []gatewayRoute
	if err := json.Unmarshal(current, &routes); err != nil || len(routes) != 1 {
		t.Fatalf("cannot read prepared route: %v", err)
	}
	domain := routes[0].host()
	routes[0].ID = "existing-manual-site"
	unmanaged, err := json.Marshal(routes)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := gateway.request(ctx, http.MethodPatch, tag, unmanaged); err != nil {
		t.Fatal(err)
	}
	var p GatewayProfile
	if err := DecodeFile(profilePath, &p); err != nil {
		t.Fatal(err)
	}
	if _, err := gateway.Plan(ctx); err == nil {
		t.Fatal("regular plan accepted an unmanaged route")
	}
	p.Version, p.Lifecycle = "v2", "adopt"
	fixtureJSON(t, profilePath, p)
	adopt, err := LoadGateway(profilePath)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := adopt.Plan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if ok, dispatched, err := adopt.Execute(ctx, plan, true, nil); ok || dispatched || err == nil {
		t.Fatal("gateway adoption ignored authorization")
	}
	if ok, dispatched, err := adopt.Execute(ctx, plan, true, func(context.Context) error { return nil }); !ok || !dispatched || err != nil {
		t.Fatal("cannot adopt an unchanged native route")
	}
	p.Version, p.Lifecycle = "v3", "retire"
	p.Sites = []SiteBinding{}
	p.RetireDomains = []string{"other.example.test"}
	fixtureJSON(t, profilePath, p)
	invalid, err := LoadGateway(profilePath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := invalid.Plan(ctx); err == nil {
		t.Fatal("retirement would have affected another site")
	}
	p.RetireDomains = []string{domain}
	fixtureJSON(t, profilePath, p)
	retire, err := LoadGateway(profilePath)
	if err != nil {
		t.Fatal(err)
	}
	plan, err = retire.Plan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if ok, dispatched, err := retire.Execute(ctx, plan, true, func(context.Context) error { return nil }); !ok || !dispatched || err != nil {
		t.Fatal("cannot retire the approved native route")
	}
	if ok, dispatched, err := retire.Execute(ctx, plan, false, nil); !ok || dispatched || err != nil {
		t.Fatal("cannot reconcile native retirement")
	}
	active, _, err := retire.current(ctx)
	if err != nil || string(active) != "[]" {
		t.Fatalf("site route was not removed: %s %v", active, err)
	}
}

func encodeTestCert(server *httptest.Server) ([]byte, []byte, error) {
	key, err := x509.MarshalPKCS8PrivateKey(server.TLS.Certificates[0].PrivateKey)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}), err
}
