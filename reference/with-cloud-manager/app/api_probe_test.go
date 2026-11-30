package app

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAPIProbeAddress(t *testing.T) {
	for _, tc := range []struct {
		input, want string
	}{
		{":8096", "127.0.0.1:8096"},
		{"0.0.0.0:8096", "127.0.0.1:8096"},
		{"localhost:8096", "127.0.0.1:8096"},
		{"127.0.0.2:8096", "127.0.0.2:8096"},
		{"[::]:8096", "[::1]:8096"},
		{"[::1]:8096", "[::1]:8096"},
		{"192.0.2.1:8096", ""},
		{"probe.example.invalid:8096", ""},
		{"127.0.0.1:0", ""},
		{"127.0.0.1:65536", ""},
	} {
		if got, err := apiProbeAddress(tc.input); got != tc.want || (err == nil) != (tc.want != "") {
			t.Errorf("probe address %q returned %q, %v", tc.input, got, err)
		}
	}
}

func TestAPIProbeCommandDistinguishesLivenessAndReadiness(t *testing.T) {
	var readiness atomic.Int32
	readiness.Store(http.StatusServiceUnavailable)
	var redirected atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/readyz":
			status := int(readiness.Load())
			if status == http.StatusTemporaryRedirect {
				w.Header().Set("Location", "/redirect-target")
			}
			w.WriteHeader(status)
		case "/healthz":
			w.WriteHeader(http.StatusOK)
		case "/redirect-target":
			redirected.Add(1)
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	t.Setenv("CLOUD_MANAGER_LISTEN_ADDR", strings.TrimPrefix(server.URL, "http://"))
	t.Setenv("CLOUD_MANAGER_CONSOLE_CERT", "")
	t.Setenv("CLOUD_MANAGER_DATABASE_URL", "invalid database configuration irrelevant to a probe")
	t.Setenv("CLOUD_MANAGER_DATABASE_URL_FILE", filepath.Join(t.TempDir(), "absent"))
	if err := Run(t.Context(), []string{"probe", "live"}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		status int32
		want   string
	}{
		{http.StatusServiceUnavailable, "API probe returned HTTP 503"},
		{http.StatusTemporaryRedirect, "API probe returned HTTP 307"},
		{http.StatusOK, ""},
	} {
		readiness.Store(tc.status)
		err := Run(t.Context(), []string{"probe", "ready"})
		if (tc.want == "") != (err == nil) || (err != nil && err.Error() != tc.want) {
			t.Fatalf("readiness probe for HTTP %d returned %v", tc.status, err)
		}
	}
	if redirected.Load() != 0 || ValidCommand([]string{"probe", "other"}) {
		t.Fatal("probe followed a redirect or accepted an unknown target")
	}
}

func TestAPIProbeVerifiesConfiguredHTTPSCertificate(t *testing.T) {
	spawn := func(serial int64) (*httptest.Server, string) {
		t.Helper()
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		certificate := &x509.Certificate{
			SerialNumber: big.NewInt(serial),
			NotBefore:    time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
			DNSNames:    []string{"*.internal.example"},
			ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
			KeyUsage:    x509.KeyUsageDigitalSignature,
		}
		der, err := x509.CreateCertificate(rand.Reader, certificate, certificate, &key.PublicKey, key)
		if err != nil {
			t.Fatal(err)
		}
		server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		server.TLS = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
		server.StartTLS()
		t.Cleanup(server.Close)
		path := filepath.Join(t.TempDir(), "server.pem")
		if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0600); err != nil {
			t.Fatal(err)
		}
		return server, path
	}
	server, cert := spawn(1)
	wrong, _ := spawn(2)
	t.Setenv("CLOUD_MANAGER_CONSOLE_CERT", cert)
	t.Setenv("CLOUD_MANAGER_LISTEN_ADDR", strings.TrimPrefix(server.URL, "https://"))
	if err := Run(t.Context(), []string{"probe", "ready"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLOUD_MANAGER_LISTEN_ADDR", strings.TrimPrefix(wrong.URL, "https://"))
	if err := Run(t.Context(), []string{"probe", "ready"}); err == nil || err.Error() != "API probe could not reach a verified local listener" {
		t.Fatal("probe accepted a different certificate with the same DNS identity")
	}
}
