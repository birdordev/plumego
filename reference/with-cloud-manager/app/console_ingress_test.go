package app

import (
	"context"
	"crypto/sha1"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/birdordev/plumego/x/websocket"

	consolehttp "with-cloud-manager/app/handlers/console"
	"with-cloud-manager/app/integration/testsupport"
)

func TestConsoleIngressVerifiesBothTLSHops(t *testing.T) {
	const oidcDNS, ingressDNS = "oidc.example.test", "ingress.example.test"
	const origin, subject = "https://console.example.test", "principal-one"
	frontPKI, upstreamPKI := testsupport.NewConsolePKI(t, oidcDNS), testsupport.NewConsolePKI(t, ingressDNS)
	var applications atomic.Int64
	upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.TLS.VerifiedChains) == 0 || r.TLS.PeerCertificates[0].DNSNames[0] != ingressDNS {
			t.Error("upstream did not receive the ingress TLS identity")
		}
		if r.URL.Path == "/readyz" {
			for _, name := range []string{"Authorization", "Cookie", consolehttp.ConsoleSubjectHeader} {
				if r.Header.Get(name) != "" {
					t.Errorf("readiness forwarded %s", name)
				}
			}
			w.WriteHeader(http.StatusOK)
			return
		}
		applications.Add(1)
		wantSubject := ""
		switch r.Method + " " + r.URL.Path {
		case "POST /console/login", "POST /console/logout", "GET /console/session", "HEAD /console/session",
			"POST /v1/fixtures", "GET /v1/fixtures/stream":
			wantSubject = subject
		}
		if r.Header.Get(consolehttp.ConsoleSubjectHeader) != wantSubject || r.Header.Get("Origin") != origin ||
			r.Header.Get("Cookie") != consolehttp.ConsoleCookie+"=fixture" || r.Header.Get("X-Forwarded-Host") == "spoofed.example" {
			t.Error("ingress did not preserve the browser request within the identity boundary")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/v1/fixtures/stream" {
			if err := writeIngressFixtureFrame(w, r); err != nil {
				t.Error(err)
			}
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	upstreamTLS := upstreamPKI.Client(tls.Certificate{}).Transport.(*http.Transport).TLSClientConfig
	certificate, err := tls.LoadX509KeyPair(upstreamPKI.CertFile, upstreamPKI.KeyFile)
	if err != nil {
		t.Fatal(err)
	}
	upstream.TLS = &tls.Config{Certificates: []tls.Certificate{certificate}, ClientAuth: tls.RequireAndVerifyClientCert,
		ClientCAs: upstreamTLS.RootCAs}
	upstream.StartTLS()
	defer upstream.Close()

	certFile, keyFile := writeIngressClientPair(t, upstreamPKI.Gateway)
	values := map[string]string{
		"CLOUD_MANAGER_INGRESS_MODE":          "console",
		"CLOUD_MANAGER_CONSOLE_CERT":          frontPKI.CertFile,
		"CLOUD_MANAGER_CONSOLE_KEY":           frontPKI.KeyFile,
		"CLOUD_MANAGER_CONSOLE_PROXY_CA":      frontPKI.CaFile,
		"CLOUD_MANAGER_CONSOLE_PROXY_DNS":     oidcDNS,
		"CLOUD_MANAGER_INGRESS_UPSTREAM_CA":   upstreamPKI.CaFile,
		"CLOUD_MANAGER_INGRESS_UPSTREAM_CERT": certFile,
		"CLOUD_MANAGER_INGRESS_UPSTREAM_KEY":  keyFile,
		ingressUpstreamVar:                    upstream.URL,
	}
	server, closeIngress, err := newAPIIngress(func(key string) string { return values[key] })
	if err != nil {
		t.Fatal(err)
	}
	defer closeIngress()
	prepared, err := server.Server()
	if err != nil {
		t.Fatal(err)
	}
	front := httptest.NewUnstartedServer(server)
	front.TLS = prepared.TLSConfig.Clone()
	front.StartTLS()
	defer front.Close()

	request := func(client *http.Client, method, path string) int {
		t.Helper()
		r, err := http.NewRequestWithContext(t.Context(), method, front.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Origin", origin)
		r.Header.Set(consolehttp.ConsoleSubjectHeader, subject)
		r.Header.Set("Cookie", consolehttp.ConsoleCookie+"=fixture")
		r.Header.Set("X-Forwarded-Host", "spoofed.example")
		resp, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		if err := resp.Body.Close(); err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode
	}
	direct := frontPKI.Client(tls.Certificate{})
	for deadline := time.Now().Add(5 * time.Second); ; {
		if status := request(direct, http.MethodGet, "/readyz"); status == http.StatusOK {
			break
		} else if time.Now().After(deadline) {
			t.Fatalf("upstream mTLS readiness returned %d", status)
		}
		time.Sleep(25 * time.Millisecond)
	}
	for _, client := range []*http.Client{direct, frontPKI.Client(frontPKI.WrongDNS)} {
		for _, path := range []string{"/console/login", "/v1/fixtures"} {
			if status := request(client, http.MethodPost, path); status != http.StatusForbidden {
				t.Fatalf("untrusted caller to %s returned %d", path, status)
			}
		}
	}
	foreignCA := frontPKI.Client(tls.Certificate{})
	foreignCA.Transport.(*http.Transport).TLSClientConfig.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
		return &upstreamPKI.Gateway, nil
	}
	if resp, err := foreignCA.Post(front.URL+"/console/login", "application/json", strings.NewReader("{}")); err == nil {
		_ = resp.Body.Close()
		t.Fatal("ingress accepted a client certificate from the upstream CA")
	}
	if applications.Load() != 0 {
		t.Fatal("untrusted callers reached the API replicas")
	}
	trusted := frontPKI.Client(frontPKI.Gateway)
	for _, call := range []struct{ method, path string }{
		{http.MethodPost, "/console/login"},
		{http.MethodGet, "/console/session"},
		{http.MethodHead, "/console/session"},
		{http.MethodPost, "/console/logout"},
		{http.MethodGet, "/console/assets/fixture.js"},
		{http.MethodGet, "/openapi.json"},
		{http.MethodPost, "/v1/fixtures"},
	} {
		if status := request(trusted, call.method, call.path); status != http.StatusNoContent {
			t.Fatalf("trusted %s %s returned %d", call.method, call.path, status)
		}
	}
	streamCtx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	stream, _, err := websocket.Dial(streamCtx, front.URL+"/v1/fixtures/stream", &websocket.DialOptions{
		HTTPClient: trusted,
		HTTPHeader: http.Header{"Cookie": {consolehttp.ConsoleCookie + "=fixture"}, "Origin": {origin},
			http.CanonicalHeaderKey(consolehttp.ConsoleSubjectHeader): {subject}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream.Close() }()
	if opcode, data, err := stream.ReadMessage(); err != nil || opcode != 2 || string(data) != "ok" {
		t.Fatalf("browser WebSocket frame = (%d, %q, %v)", opcode, data, err)
	}

	values[ingressUpstreamVar] = "http://127.0.0.1:8096"
	delete(values, "CLOUD_MANAGER_INGRESS_UPSTREAM_CA")
	if _, closeRejected, err := newAPIIngress(func(key string) string { return values[key] }); err == nil {
		closeRejected()
		t.Fatal("console mode accepted a plaintext upstream")
	}
}

func writeIngressFixtureFrame(w http.ResponseWriter, r *http.Request) error {
	conn, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	// RFC 6455 的握手校验使用 SHA-1。
	key := sha1.Sum([]byte(r.Header.Get("Sec-WebSocket-Key") + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	if _, err := fmt.Fprintf(rw, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Accept: %s\r\n\r\n", base64.StdEncoding.EncodeToString(key[:])); err != nil {
		return err
	}
	if _, err := rw.Write([]byte{0x82, 0x02, 'o', 'k'}); err != nil {
		return err
	}
	return rw.Flush()
}

func TestConsoleIngressRejectsIncompleteTLSConfiguration(t *testing.T) {
	for _, values := range []map[string]string{
		{"CLOUD_MANAGER_INGRESS_MODE": "invalid"},
		{"CLOUD_MANAGER_INGRESS_MODE": "console"},
		{"CLOUD_MANAGER_INGRESS_MODE": "console", "CLOUD_MANAGER_CONSOLE_CERT": "unused-cert.pem",
			"CLOUD_MANAGER_CONSOLE_KEY": "unused-key.pem", "CLOUD_MANAGER_CONSOLE_PROXY_DNS": "*.example.test"},
	} {
		_, closeIngress, err := newAPIIngress(func(key string) string { return values[key] })
		if err == nil {
			closeIngress()
			t.Fatal("incomplete console TLS configuration was accepted")
		}
		if strings.Contains(err.Error(), "unused-key.pem") {
			t.Fatal("configuration error exposed a private key path")
		}
	}
}

func writeIngressClientPair(t *testing.T, credential tls.Certificate) (string, string) {
	t.Helper()
	dir := t.TempDir()
	certFile, keyFile := filepath.Join(dir, "client.pem"), filepath.Join(dir, "client-key.pem")
	if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: credential.Certificate[0]}), 0o600); err != nil {
		t.Fatal(err)
	}
	key, err := x509.MarshalPKCS8PrivateKey(credential.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}), 0o600); err != nil {
		t.Fatal(err)
	}
	return certFile, keyFile
}
