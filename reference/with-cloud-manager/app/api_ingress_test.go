package app

import (
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAPIIngressRouteScopeAndTrustedUpstream(t *testing.T) {
	var ready atomic.Bool
	captured := make(chan *http.Request, 1)
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/readyz":
			if !ready.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
			}
		case "/v1/operations":
			select {
			case captured <- r.Clone(r.Context()):
			default:
				t.Error("operation request forwarded more than once")
			}
			w.WriteHeader(http.StatusAccepted)
		default:
			t.Errorf("unexpected upstream path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	caFile := filepath.Join(t.TempDir(), "upstream.pem")
	if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: upstream.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{ingressUpstreamVar: upstream.URL, "CLOUD_MANAGER_INGRESS_UPSTREAM_CA": caFile}
	server, closeIngress, err := newAPIIngress(func(key string) string { return env[key] })
	if err != nil {
		t.Fatal(err)
	}
	defer closeIngress()

	getStatus := func(path string) int {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
		w := httptest.NewRecorder()
		server.ServeHTTP(w, req)
		return w.Code
	}
	for path, want := range map[string]int{"/healthz": 200, "/readyz": 503, "/v1/operations": 503, "/console/login": 404} {
		if status := getStatus(path); status != want {
			t.Fatalf("GET %s = %d; want %d", path, status, want)
		}
	}
	ready.Store(true)
	for deadline := time.Now().Add(6 * time.Second); ; {
		if status := getStatus("/readyz"); status == http.StatusOK {
			break
		} else if time.Now().After(deadline) {
			t.Fatalf("verified TLS backend never became ready: HTTP %d", status)
		}
		time.Sleep(20 * time.Millisecond)
	}

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "http://console.example/v1/operations?limit=10", strings.NewReader("{}"))
	req.RemoteAddr = "198.51.100.17:41219"
	req.Header.Set("Authorization", "Bearer synthetic-test")
	req.Header.Set("Idempotency-Key", "one-operation")
	req.Header.Set("Cookie", "session=synthetic")
	req.Header.Set("X-CMP-Subject", "spoofed")
	req.Header.Set("Forwarded", "for=192.0.2.1")
	req.Header.Set("X-Forwarded-For", "192.0.2.1")
	req.Header.Set("X-Forwarded-Host", "spoofed.example")
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("X-Real-IP", "192.0.2.1")
	w := httptest.NewRecorder()
	server.ServeHTTP(w, req)
	if w.Code != http.StatusAccepted {
		t.Fatalf("post through ingress = %d %s", w.Code, w.Body.String())
	}
	select {
	case got := <-captured:
		if got.URL.RawQuery != "limit=10" || got.Host != "console.example" {
			t.Errorf("upstream received %s %q", got.Host, got.URL)
		}
		for key, want := range map[string]string{
			"Authorization": "Bearer synthetic-test", "Idempotency-Key": "one-operation",
			"Cookie": "", "X-CMP-Subject": "", "Forwarded": "", "X-Forwarded-For": "198.51.100.17",
			"X-Real-IP": "198.51.100.17", "X-Forwarded-Host": "console.example", "X-Forwarded-Proto": "http",
		} {
			if got.Header.Get(key) != want {
				t.Errorf("upstream %s = %q; want %q", key, got.Header.Get(key), want)
			}
		}
	default:
		t.Fatal("missing upstream request")
	}
}

func TestAPIIngressRejectsInvalidConfiguration(t *testing.T) {
	for _, env := range []map[string]string{
		{ingressUpstreamVar: "http://api"},
		{ingressUpstreamVar: "ftp://api:8096"},
		{ingressUpstreamVar: "http://api:65536"},
		{ingressUpstreamVar: "http://user:password@api:8096"},
		{ingressUpstreamVar: "http://api:8096/v1"},
		{"CLOUD_MANAGER_INGRESS_UPSTREAM_CA": "unused.pem"},
		{ingressUpstreamVar: "https://api:8096", "CLOUD_MANAGER_INGRESS_UPSTREAM_CA": "missing.pem"},
	} {
		_, closeIngress, err := newAPIIngress(func(key string) string { return env[key] })
		if err == nil {
			closeIngress()
			t.Fatal("invalid configuration was accepted")
		}
		if strings.Contains(err.Error(), "password") {
			t.Fatal("configuration error exposed upstream credentials")
		}
	}
}
