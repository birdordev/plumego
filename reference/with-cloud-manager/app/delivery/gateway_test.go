package delivery

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
)

func TestGatewayRevisionAuthorizationAndTLS(t *testing.T) {
	root, err := os.MkdirTemp("", "sitegw-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	healthy := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/readyz" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	upstream := httptest.NewServer(healthy)
	defer upstream.Close()
	tlsServer := httptest.NewTLSServer(healthy)
	defer tlsServer.Close()
	upstreamPort := upstream.Listener.Addr().(*net.TCPAddr).Port
	tlsPort := tlsServer.Listener.Addr().(*net.TCPAddr).Port
	cert := tlsServer.Certificate()
	ca := filepath.Join(root, "ca")
	writeGatewayFile(t, ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}))
	target := testTarget()
	target.Port = upstreamPort
	bundle, err := PrepareCompose(testApp(), target, root)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "caddy.sock")
	profile := GatewayProfile{Name: "sites", Version: "v1", AdminSocket: path, TLSPort: tlsPort, RootCA: ca,
		Sites: []SiteBinding{{Domain: cert.DNSNames[0], Bundle: filepath.Join(filepath.Dir(bundle.Profile), "bundle.json")}}}
	data, err := json.Marshal(profile)
	if err != nil {
		t.Fatal(err)
	}
	profilePath := filepath.Join(root, "gateway.json")
	writeGatewayFile(t, profilePath, data)
	socket, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	generation, writes := 0, 0
	current := []byte("[]")
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		etag := strconv.Quote(r.URL.Path + " " + strconv.Itoa(generation))
		switch r.Method {
		case http.MethodGet:
			w.Header().Set("ETag", etag)
			_, _ = w.Write(current)
		case http.MethodPatch:
			if r.Header.Get("If-Match") != etag {
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
			pending, err := io.ReadAll(r.Body)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			current = pending
			generation++
			writes++
			// 应用已提交，模拟客户端没收到确认。
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})}
	go func() { _ = server.Serve(socket) }()
	defer func() { _ = server.Close() }()
	ctx := context.Background()
	g, err := LoadGateway(profilePath)
	if err != nil {
		t.Fatal(err)
	}
	old, err := g.Plan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	generation++
	mu.Unlock()
	authorize := func(context.Context) error { return nil }
	if ready, dispatched, err := g.Execute(ctx, old, true, authorize); ready || dispatched || err == nil {
		t.Fatal("stale revision allowed")
	}
	op, err := g.Plan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if ready, dispatched, err := g.Execute(ctx, op, true, nil); ready || dispatched || err == nil {
		t.Fatal("missing authorization allowed")
	}
	if ready, dispatched, err := g.Execute(ctx, op, true, authorize); !ready || !dispatched || err == nil {
		t.Fatal("lost acknowledgement was not reconciled through TLS")
	}
	if ready, dispatched, err := g.Execute(ctx, op, false, nil); !ready || dispatched || err != nil {
		t.Fatal("read-only reconciliation did not recover")
	}
	mu.Lock()
	defer mu.Unlock()
	if writes != 1 {
		t.Fatalf("unexpected writes: %d", writes)
	}
}

func writeGatewayFile(t *testing.T, name string, content []byte) {
	t.Helper()
	if err := os.WriteFile(name, content, 0600); err != nil {
		t.Fatal(err)
	}
}
