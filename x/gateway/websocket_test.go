package gateway

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestComputeAcceptKey(t *testing.T) {
	key := "dGhlIHNhbXBsZSBub25jZQ=="
	want := "s3pPLMBiTxaQ9kYGzzhZRbK+xOo="

	if got := computeAcceptKey(key); got != want {
		t.Fatalf("computeAcceptKey mismatch: got %q want %q", got, want)
	}
}

func TestWebSocketProxyPreservesNegotiationAndBufferedFrames(t *testing.T) {
	t.Run("plain backend", func(t *testing.T) { testWebSocketProxyFrames(t, false) })
	t.Run("trusted TLS backend", func(t *testing.T) { testWebSocketProxyFrames(t, true) })
}

func testWebSocketProxyFrames(t *testing.T, secure bool) {
	t.Helper()
	const key = "dGhlIHNhbXBsZSBub25jZQ=="
	serverFrame := []byte{0x81, 0x02, 'o', 'k'}
	clientFrame := []byte{0x81, 0x81, 1, 2, 3, 4, 'x' ^ 1}
	backendErr := make(chan error, 1)
	backend := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		backendErr <- exchangeBackendFrames(w, r, key, serverFrame, clientFrame)
	}))
	transport := DefaultTransportConfig()
	if secure {
		backend.StartTLS()
		transport.TLSClientConfig = backend.Client().Transport.(*http.Transport).TLSClientConfig
	} else {
		backend.Start()
	}
	defer backend.Close()
	proxy, err := New(Config{
		Transport: transport, Targets: []string{backend.URL}, WebSocketEnabled: true, Timeout: 3 * time.Second,
		PreserveHost: true, ModifyRequest: SetHeader("X-Policy", "checked"), ModifyResponse: SetResponseHeader("X-Policy", "checked"),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	frontend := httptest.NewServer(proxy)
	defer frontend.Close()
	client, err := net.DialTimeout("tcp", frontend.Listener.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := client.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	request := fmt.Sprintf("GET /chat/a%%2Fb?nonce=1 HTTP/1.1\r\nHost: console.example\r\nConnection: keep-alive\r\nConnection: X-Local-Only, Upgrade\r\nX-Local-Only: internal\r\n"+
		"Cookie: console=synthetic\r\nOrigin: https://console.example\r\nAuthorization: Bearer fixture\r\nUpgrade: websocket\r\nSec-WebSocket-Version: 13\r\n"+
		"Sec-WebSocket-Key: %s\r\nSec-WebSocket-Protocol: other, chat\r\n\r\n", key)
	if _, err := client.Write(append([]byte(request), clientFrame...)); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(client)
	response, err := http.ReadResponse(reader, &http.Request{Method: http.MethodGet})
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusSwitchingProtocols || response.Header.Get("Sec-WebSocket-Protocol") != "chat" {
		t.Fatalf("upgrade response = %d, protocol = %q", response.StatusCode, response.Header.Get("Sec-WebSocket-Protocol"))
	}
	for key, want := range map[string]string{"X-Policy": "checked", "Cache-Control": "no-store", "X-Server-Hop": ""} {
		if got := response.Header.Get(key); got != want {
			t.Errorf("client %s = %q, want %q", key, got, want)
		}
	}
	received := make([]byte, len(serverFrame))
	if _, err := io.ReadFull(reader, received); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(received, serverFrame) {
		t.Fatalf("backend frame = %x, want %x", received, serverFrame)
	}
	if err := <-backendErr; err != nil {
		t.Fatal(err)
	}
}

func exchangeBackendFrames(w http.ResponseWriter, r *http.Request, key string, serverFrame, clientFrame []byte) error {
	if r.URL.RequestURI() != "/chat/a%2Fb?nonce=1" || r.Host != "console.example" {
		return fmt.Errorf("request target = %s %s", r.Host, r.URL.RequestURI())
	}
	for key, want := range map[string]string{
		"Cookie": "console=synthetic", "Origin": "https://console.example",
		"Authorization": "Bearer fixture", "X-Local-Only": "", "X-Policy": "checked",
	} {
		if got := r.Header.Get(key); got != want {
			return fmt.Errorf("upstream %s = %q, want %q", key, got, want)
		}
	}
	conn, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return err
	}
	if _, err := rw.WriteString("HTTP/1.1 103 Early Hints\r\n\r\nHTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\n"); err != nil {
		return err
	}
	if err := rw.Flush(); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(rw, "Connection: Upgrade, X-Server-Hop\r\nX-Server-Hop: internal\r\nCache-Control: no-store\r\nSec-WebSocket-Accept: %s\r\nSec-WebSocket-Protocol: chat\r\n\r\n", computeAcceptKey(key)); err != nil {
		return err
	}
	if _, err := rw.Write(serverFrame); err != nil {
		return err
	}
	if err := rw.Flush(); err != nil {
		return err
	}
	received := make([]byte, len(clientFrame))
	if _, err := io.ReadFull(rw, received); err != nil {
		return err
	}
	if !bytes.Equal(received, clientFrame) {
		return fmt.Errorf("client frame = %x, want %x", received, clientFrame)
	}
	return nil
}

func TestWebSocketProxyRejectsUntrustedTLS(t *testing.T) {
	backend := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer backend.Close()
	proxy, err := New(Config{Targets: []string{backend.URL}, WebSocketEnabled: true, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	target, err := url.Parse(backend.URL)
	if err != nil {
		t.Fatal(err)
	}
	target.Scheme = "wss"
	conn, err := proxy.dialWebSocket(t.Context(), target)
	if conn != nil {
		_ = conn.Close()
	}
	var verifyErr *tls.CertificateVerificationError
	if !errors.As(err, &verifyErr) {
		t.Fatalf("want certificate verification error, got %v", err)
	}
}

func TestWebSocketProxyForwardsApplicationRejection(t *testing.T) {
	var attempts atomic.Int32
	body := strings.Repeat("authentication required\n", 3500)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.Header().Set("WWW-Authenticate", `Bearer realm="console"`)
		w.Header().Set("Connection", "X-Server-Hop")
		w.Header().Set("X-Server-Hop", "internal")
		w.WriteHeader(http.StatusUnauthorized)
		if _, err := io.WriteString(w, body); err != nil {
			t.Error(err)
		}
	}))
	defer backend.Close()
	proxy, err := New(Config{Targets: []string{backend.URL}, WebSocketEnabled: true, RetryCount: 3, FailureThreshold: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/console", nil)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
	w := httptest.NewRecorder()
	proxy.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized || w.Header().Get("WWW-Authenticate") != `Bearer realm="console"` ||
		w.Header().Get("X-Server-Hop") != "" || w.Body.String() != body {
		t.Fatalf("status = %d, headers = %v, body length = %d", w.Code, w.Header(), w.Body.Len())
	}
	if got := attempts.Load(); got != 1 || proxy.Stats().HealthyBackends != 1 {
		t.Fatalf("application rejection contacted upstream %d times, proxy stats %+v", got, proxy.Stats())
	}
}

func TestWebSocketProxyDoesNotReplaySentUpgrade(t *testing.T) {
	var attempts atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts.Add(1)
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		_ = conn.Close()
	}))
	defer backend.Close()
	proxy, err := New(Config{Targets: []string{backend.URL}, WebSocketEnabled: true, RetryCount: 3})
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/console", nil)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	w := httptest.NewRecorder()
	proxy.ServeHTTP(w, req)
	if w.Code != http.StatusBadGateway || attempts.Load() != 1 {
		t.Fatalf("status = %d, upstream received %d handshakes", w.Code, attempts.Load())
	}
}

func TestWebSocketProxyRecognizesOnlyUnambiguousBodylessGETUpgrade(t *testing.T) {
	for _, tc := range []struct {
		name     string
		method   string
		body     io.Reader
		upgrades []string
	}{
		{name: "non-GET", method: http.MethodPost, upgrades: []string{"websocket"}},
		{name: "GET with body", method: http.MethodGet, body: strings.NewReader("body"), upgrades: []string{"websocket"}},
		{name: "repeated upgrade", method: http.MethodGet, upgrades: []string{"websocket", "websocket"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), tc.method, "/console", tc.body)
			req.Header.Set("Connection", "Upgrade")
			req.Header["Upgrade"] = tc.upgrades
			if isWebSocketRequest(req) {
				t.Fatal("invalid request treated as a WebSocket upgrade")
			}
		})
	}
}

func TestWebSocketProxyCloseCancelsUpgradedTunnel(t *testing.T) {
	backendDone := make(chan error, 1)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		backendDone <- func() error {
			conn, rw, err := http.NewResponseController(w).Hijack()
			if err != nil {
				return err
			}
			defer conn.Close()
			if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
				return err
			}
			if err := sendUpgradeResponse(rw.Writer, http.Header{"Sec-Websocket-Accept": {computeAcceptKey(r.Header.Get("Sec-WebSocket-Key"))}}); err != nil {
				return err
			}
			_, err = rw.ReadByte()
			return err
		}()
	}))
	defer backend.Close()
	proxy, err := New(Config{Targets: []string{backend.URL}, WebSocketEnabled: true})
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	frontend := httptest.NewServer(proxy)
	defer frontend.Close()
	conn, err := net.DialTimeout("tcp", frontend.Listener.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(conn, "GET /console HTTP/1.1\r\nHost: console.example\r\nConnection: Upgrade\r\n"+
		"Upgrade: websocket\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	resp, err := http.ReadResponse(reader, &http.Request{Method: http.MethodGet})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("upgrade returned HTTP %d", resp.StatusCode)
	}
	proxy.Close()
	if _, err := reader.ReadByte(); err != io.EOF {
		t.Fatalf("client tunnel did not close: %v", err)
	}
	select {
	case err := <-backendDone:
		if err != io.EOF {
			t.Fatalf("upstream tunnel did not close: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("upstream tunnel remained open")
	}
}
