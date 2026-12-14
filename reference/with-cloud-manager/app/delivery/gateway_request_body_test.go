package delivery

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

const liveGatewayBodyMarker = "marker={preview}*"

func TestGatewayBodyRulesRequireExplicitWriteMethods(t *testing.T) {
	t.Parallel()
	for _, methods := range [][]string{nil, {"GET"}, {"POST", "HEAD"}, {"post"}} {
		rule := GatewayRequestRule{ID: "body", PathPrefix: "/forms", Methods: methods, BodyContains: liveGatewayBodyMarker}
		if rule.valid() {
			t.Fatalf("accepted body rule methods %q", methods)
		}
	}
	for _, literal := range []string{" leading", "trailing ", "multi\nline", strings.Repeat("X", 129)} {
		rule := GatewayRequestRule{ID: "body", PathPrefix: "/forms", Methods: []string{"POST"}, BodyContains: literal}
		if rule.valid() {
			t.Fatal("accepted invalid body literal")
		}
	}
}

func assertLiveGatewayBodyRequest(t *testing.T, ctx context.Context, gateway *Gateway, domain, method, path, body, encoding string, streamed bool, want int) {
	t.Helper()
	var reader io.Reader = strings.NewReader(body)
	if streamed {
		reader = io.NopCloser(reader)
	}
	port := strconv.Itoa(gateway.profile.TLSPort)
	req, err := http.NewRequestWithContext(ctx, method, "https://"+net.JoinHostPort(domain, port)+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	if encoding != "" {
		req.Header.Set("Content-Encoding", encoding)
	}
	transport := &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{
		MinVersion: tls.VersionTLS12, RootCAs: gateway.ca, ServerName: domain,
	}, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", port))
	}}
	resp, err := (&http.Client{Transport: transport, Timeout: 4 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if err := resp.Body.Close(); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != want {
		t.Fatalf("%s %s: got %d want %d (streamed %t, encoding %q)", method, path, resp.StatusCode, want, streamed, encoding)
	}
	if checksum := resp.Header.Get("X-Body-Checksum"); (want == 204 && checksum != sum([]byte(body))) || (want != 204 && checksum != "") {
		t.Fatal("request reached the origin unexpectedly or changed in transit")
	}
}

func assertLiveGatewayBodyPolicy(t *testing.T, ctx context.Context, gateway *Gateway, domain, sibling, logFile string) {
	t.Helper()
	check := func(body, encoding string, streamed bool, want int) {
		t.Helper()
		assertLiveGatewayBodyRequest(t, ctx, gateway, domain, http.MethodPost, "/body-check", body, encoding, streamed, want)
	}
	check("before "+liveGatewayBodyMarker+" after", "", false, 403)
	check(liveGatewayBodyMarker, "", true, 403)
	check("marker=previewwww", "", false, 204)
	check("safe="+strings.Repeat("x", gatewayBodyLimit-5), "", true, 204)
	check(strings.Repeat("x", gatewayBodyLimit+1), "", false, 413)
	check(liveGatewayBodyMarker+strings.Repeat("x", gatewayBodyLimit), "", true, 413)
	check("opaque", "gzip", false, 415)
	assertLiveGatewayBodyRequest(t, ctx, gateway, sibling, http.MethodPost, "/body-check", liveGatewayBodyMarker, "", false, 204)
	assertLiveGatewayBodyRequest(t, ctx, gateway, domain, http.MethodPut, "/body-check", liveGatewayBodyMarker, "", false, 204)
	assertLiveGatewayBodyRequest(t, ctx, gateway, domain, http.MethodPost, "/body-check-other", liveGatewayBodyMarker, "", false, 204)
	log, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(log), `"plumego_access_rule":"site/body-marker"`) || strings.Contains(string(log), liveGatewayBodyMarker) {
		t.Fatal("gateway body evidence must contain only the rule marker")
	}
}
