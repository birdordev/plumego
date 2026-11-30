// WebSocket proxy support for the gateway reverse proxy.
//
// handleWebSocketProxy operates at the raw TCP proxy layer — it performs the
// HTTP upgrade handshake and then copies bytes bidirectionally between the
// client and the upstream backend. It does not own application-level WebSocket
// semantics (hub management, routing, broadcasting).
//
// For application-level WebSocket features use x/websocket, which provides
// the hub, route registration, and broadcast primitives.
package gateway

import (
	"bufio"
	"context"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/birdordev/plumego/internal/httputil"
)

func (p *Proxy) handleWebSocketProxy(w http.ResponseWriter, r *http.Request, backend *Backend) proxyRequestResult {
	backendReq := p.createBackendRequest(r, backend)
	if err := p.applyRequestModifications(backendReq); err != nil {
		return proxyRequestResult{err: err}
	}
	if backendReq.Method != http.MethodGet || hasRequestBody(backendReq) {
		return proxyRequestResult{err: ErrWebSocketUpgrade}
	}
	backendReq.Header.Set("Connection", "Upgrade")
	backendReq.Header.Set("Upgrade", "websocket")
	backendReq.Close = false

	handshakeCtx, finishHandshake := context.WithTimeout(r.Context(), p.config.Timeout)
	defer finishHandshake()
	backendConn, err := p.dialWebSocket(handshakeCtx, backendReq.URL)
	if err != nil {
		return proxyRequestResult{retryable: true, err: err}
	}
	defer func() { _ = backendConn.Close() }()
	stopBackend := context.AfterFunc(r.Context(), func() { _ = backendConn.Close() })
	defer stopBackend()

	deadline, _ := handshakeCtx.Deadline()
	if err := backendConn.SetDeadline(deadline); err != nil {
		return proxyRequestResult{retryable: true, err: err}
	}
	// 一次性控制台授权可能在握手响应到达前已消费。
	if err := backendReq.Write(backendConn); err != nil {
		return proxyRequestResult{err: err}
	}

	// 限制握手响应头，保留已读入缓冲区的响应正文或首批帧。
	const maxUpgradeResponseBytes = 64 << 10
	bounded := &io.LimitedReader{R: backendConn, N: maxUpgradeResponseBytes}
	reader := bufio.NewReader(bounded)
	resp, err := readWebSocketResponse(reader, backendReq)
	if err != nil {
		return proxyRequestResult{err: err}
	}
	defer func() { _ = resp.Body.Close() }()
	bounded.N = math.MaxInt64
	if resp.StatusCode != http.StatusSwitchingProtocols {
		removeHopByHopHeaders(resp.Header)
		return p.writeBackendResponse(w, resp)
	}
	if p.config.ModifyResponse != nil {
		if err := p.config.ModifyResponse(resp); err != nil {
			return proxyRequestResult{err: err}
		}
	}
	if !validWebSocketResponse(resp, r.Header.Get("Sec-WebSocket-Key")) {
		return proxyRequestResult{err: ErrWebSocketUpgrade}
	}
	if err := backendConn.SetDeadline(time.Time{}); err != nil {
		return proxyRequestResult{err: err}
	}
	finishHandshake()

	clientConn, clientBuffer, err := httputil.HijackIfSupported(w)
	if err != nil {
		return proxyRequestResult{err: err}
	}
	defer func() { _ = clientConn.Close() }()
	stopClient := context.AfterFunc(r.Context(), func() { _ = clientConn.Close() })
	defer stopClient()

	if err := sendUpgradeResponse(clientBuffer.Writer, resp.Header); err != nil {
		return proxyRequestResult{committed: true, err: err}
	}
	if err := clientConn.SetDeadline(time.Time{}); err != nil {
		return proxyRequestResult{committed: true, err: err}
	}
	return proxyRequestResult{committed: true, err: copyWebSocket(clientConn, backendConn, clientBuffer.Reader, reader)}
}

func (p *Proxy) dialWebSocket(ctx context.Context, target *url.URL) (net.Conn, error) {
	config := p.transport.config
	dialer := &net.Dialer{Timeout: config.DialTimeout, KeepAlive: config.DialKeepAlive}
	secure := target.Scheme == "https" || target.Scheme == "wss"
	host := target.Host
	if target.Port() == "" {
		port := "80"
		if secure {
			port = "443"
		}
		host = net.JoinHostPort(target.Hostname(), port)
	}

	if !secure {
		return dialer.DialContext(ctx, "tcp", host)
	}
	tlsConfig := config.TLSClientConfig.Clone()
	if tlsConfig == nil {
		tlsConfig = &tls.Config{}
	}
	tlsConfig.NextProtos = []string{"http/1.1"}
	return (&tls.Dialer{NetDialer: dialer, Config: tlsConfig}).DialContext(ctx, "tcp", host)
}

func readWebSocketResponse(reader *bufio.Reader, request *http.Request) (*http.Response, error) {
	for {
		resp, err := http.ReadResponse(reader, request)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode == http.StatusSwitchingProtocols || resp.StatusCode >= http.StatusOK {
			return resp, nil
		}
		_ = resp.Body.Close()
	}
}

func hasConnectionToken(header http.Header, want string) bool {
	for _, value := range header.Values("Connection") {
		for token := range strings.SplitSeq(value, ",") {
			if strings.EqualFold(strings.TrimSpace(token), want) {
				return true
			}
		}
	}
	return false
}

func validWebSocketResponse(resp *http.Response, key string) bool {
	upgrade := resp.Header.Values("Upgrade")
	accept := resp.Header.Values("Sec-WebSocket-Accept")
	return resp.StatusCode == http.StatusSwitchingProtocols && len(upgrade) == 1 &&
		strings.EqualFold(upgrade[0], "websocket") && len(accept) == 1 && accept[0] == computeAcceptKey(key) &&
		hasConnectionToken(resp.Header, "upgrade") && !hasConnectionToken(resp.Header, "sec-websocket-accept")
}

func sendUpgradeResponse(w *bufio.Writer, upstream http.Header) error {
	header := upstream.Clone()
	removeHopByHopHeaders(header)
	header.Del("Content-Length")
	header.Set("Connection", "Upgrade")
	header.Set("Upgrade", "websocket")
	response := &http.Response{
		StatusCode: http.StatusSwitchingProtocols,
		ProtoMajor: 1,
		ProtoMinor: 1,
		Header:     header,
	}
	if err := response.Write(w); err != nil {
		return err
	}
	return w.Flush()
}

// copyWebSocket uses the readers left by both handshakes.
func copyWebSocket(client, backend net.Conn, clientReader, backendReader io.Reader) error {
	errChan := make(chan error, 2)

	go func() {
		_, err := io.Copy(backend, clientReader)
		errChan <- err
	}()
	go func() {
		_, err := io.Copy(client, backendReader)
		errChan <- err
	}()

	err := <-errChan
	_ = client.Close()
	_ = backend.Close()
	<-errChan
	return err
}

// computeAcceptKey computes the Sec-WebSocket-Accept value
// This implements the WebSocket protocol handshake computation
func computeAcceptKey(key string) string {
	// WebSocket protocol magic string
	const magic = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
	h := sha1.New()
	_, _ = h.Write([]byte(key))
	_, _ = h.Write([]byte(magic))
	return base64.StdEncoding.EncodeToString(h.Sum(nil))
}
