package cloud

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"

	"with-cloud-manager/internal/operations"
)

func TestLoadBalancerTLSTraffic(t *testing.T) {
	for _, tc := range []struct {
		name     string
		reply    int
		requests int32
		failed   bool
		edit     func(*LoadBalancerTLSTrafficProfile)
	}{
		{name: "handshake", edit: func(p *LoadBalancerTLSTrafficProfile) { p.Plan.HTTPS = nil }},
		{name: "https-both-versions", requests: 2},
		{name: "wrong-host", failed: true, edit: func(p *LoadBalancerTLSTrafficProfile) { p.Plan.ServerName = "another.test" }},
		{name: "wrong-pin", failed: true, edit: func(p *LoadBalancerTLSTrafficProfile) { p.Plan.LeafSPKISHA256 = strings.Repeat("b", 64) }},
		{name: "wrong-trust", failed: true, edit: func(p *LoadBalancerTLSTrafficProfile) { p.CAPEM = "" }},
		{name: "redirect", reply: http.StatusFound, requests: 1, failed: true},
		{name: "wrong-marker", requests: 1, failed: true, edit: func(p *LoadBalancerTLSTrafficProfile) { p.Plan.HTTPS.BodySHA256 = strings.Repeat("b", 64) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			profile := fixtureTLSTraffic(t, func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.URL.Path != "/readyz" || r.TLS.ServerName != "example.com" || r.Method != http.MethodGet || r.URL.RawQuery != "" {
					t.Error("probe used an unapproved HTTPS request")
				}
				if tc.reply == http.StatusFound {
					http.Redirect(w, r, "/redirected", tc.reply)
					return
				}
				_, _ = io.WriteString(w, "ready")
			})
			if tc.edit != nil {
				tc.edit(&profile)
			}
			result, err := profile.observe(t.Context(), func(context.Context, bool) error { return nil })
			if tc.failed {
				if result != nil || !errors.Is(err, errTLSProbe) {
					t.Fatalf("probe passed with unexpected result: %+v %v", result, err)
				}
			} else if err != nil || result == nil || !result.Matches(profile.Plan) {
				t.Fatalf("probe failed: %+v %v", result, err)
			}
			if requests.Load() != tc.requests {
				t.Fatalf("HTTPS requests = %d, want %d", requests.Load(), tc.requests)
			}
		})
	}
}

func TestLoadBalancerTLSTrafficChecksAuthorizationBetweenVersions(t *testing.T) {
	var requests atomic.Int32
	profile := fixtureTLSTraffic(t, func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = io.WriteString(w, "ready")
	})
	denied := errors.New("authorization changed")
	result, err := profile.observe(t.Context(), func(context.Context, bool) error {
		if requests.Load() != 0 {
			return denied
		}
		return nil
	})
	if result != nil || !errors.Is(err, denied) || requests.Load() != 1 {
		t.Fatalf("probe continued after authorization changed: requests=%d result=%+v error=%v", requests.Load(), result, err)
	}
}

func fixtureTLSTraffic(t *testing.T, handler http.HandlerFunc) LoadBalancerTLSTrafficProfile {
	t.Helper()
	server := httptest.NewUnstartedServer(handler)
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS12}
	server.StartTLS()
	t.Cleanup(server.Close)
	peer := server.Certificate()
	key := sha256.Sum256(peer.RawSubjectPublicKeyInfo)
	body := sha256.Sum256([]byte("ready"))
	return LoadBalancerTLSTrafficProfile{CAPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: peer.Raw})),
		Plan: operations.LoadBalancerTLSTrafficPlan{Endpoint: netip.MustParseAddrPort(server.Listener.Addr().String()), ServerName: "example.com",
			Versions: []string{"TLS1.2", "TLS1.3"}, LeafSPKISHA256: hex.EncodeToString(key[:]),
			HTTPS: &operations.LoadBalancerTLSHTTPSCheck{Path: "/readyz", Status: http.StatusOK, BodySHA256: hex.EncodeToString(body[:])}}}
}
