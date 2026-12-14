package delivery

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestGatewayAccessRejectsInvalidRangesAndProbeBlocks(t *testing.T) {
	for _, policy := range []*GatewayAccessPolicy{
		{AllowCIDRs: []string{"192.0.2.5/24"}},
		{DenyCIDRs: []string{"::ffff:192.0.2.1/128"}},
		{DenyPathPrefixes: []string{"/admin/*"}},
		{DenyPathPrefixes: []string{"/admin/../service"}},
	} {
		if err := policy.validate(false); err == nil {
			t.Errorf("accepted invalid gateway policy: %+v", policy)
		}
	}
	for _, policy := range []*GatewayAccessPolicy{
		{AllowCIDRs: []string{"192.0.2.0/24"}},
		{DenyCIDRs: []string{"127.0.0.0/8"}},
		{DenyPathPrefixes: []string{"/READYZ"}},
	} {
		if policy.permitsHealthProbe("/readyz") {
			t.Errorf("accepted a policy which blocks the health probe: %+v", policy)
		}
	}
	if err := (&GatewayAccessPolicy{DenyCIDRs: []string{"192.0.2.0/24"}}).validate(true); err == nil {
		t.Fatal("accepted peer CIDRs for a Unix-socket backend")
	}
	if err := (&GatewayAccessPolicy{DenyPathPrefixes: []string{"/admin"}}).validate(true); err != nil {
		t.Fatal(err)
	}
}

func TestGatewayRetirementAcceptsOnlyOriginFreeAccessGuard(t *testing.T) {
	site := gatewaySite{bundle: ComposeBundle{Target: ComposeTarget{Port: 18080}}}
	gateway := Gateway{profile: GatewayProfile{Name: "sites"}, retiring: site.bundle}
	handlers, err := gatewaySiteHandlers(site, nil, &GatewayAccessPolicy{
		DenyPathPrefixes: []string{"/admin"}, AllowCIDRs: []string{"127.0.0.1/32"}, LogBlocks: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	route := gatewayRoute{ID: gateway.routePrefix() + "app.example.com", Terminal: true,
		Match: []map[string][]string{{"host": {"app.example.com"}}}, Handle: handlers}
	body, err := json.Marshal(route)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(body, &route); err != nil {
		t.Fatal(err)
	}
	if !gateway.retirementRouteMatches(route) {
		t.Fatal("access policy prevents retirement of the approved origin")
	}
	route.Handle[0]["routes"] = []map[string]any{{"match": []map[string]any{{"path": []string{"/admin"}}},
		"handle": []map[string]any{gatewayProxyHandler(18081)}}}
	if gateway.retirementRouteMatches(route) {
		t.Fatal("retirement accepted a guard with an alternate upstream")
	}
}

func assertLiveGatewayAccessPolicy(t *testing.T, ctx context.Context, original *Gateway, profilePath, logFile string) {
	t.Helper()
	var profile GatewayProfile
	if err := DecodeFile(profilePath, &profile); err != nil {
		t.Fatal(err)
	}
	originalProfile := profile
	originalProfile.Sites = append([]SiteBinding(nil), profile.Sites...)
	domain := profile.Sites[0].Domain
	sibling := profile.Sites[0]
	sibling.Domain = "sibling.example.com"
	profile.Sites = append(profile.Sites, sibling)
	profile.Version = "access-v2"
	profile.AccessPolicy = &GatewayAccessPolicy{DenyPathPrefixes: []string{"/maintenance"}}
	profile.Sites[0].AccessPolicy = &GatewayAccessPolicy{AllowCIDRs: []string{"127.0.0.1/32"},
		DenyPathPrefixes: []string{"/private"}, LogBlocks: true}

	apply := func(p GatewayProfile) {
		t.Helper()
		fixtureJSON(t, profilePath, p)
		gateway, err := LoadGateway(profilePath)
		if err != nil {
			t.Fatal(err)
		}
		plan, err := gateway.Plan(ctx)
		if err != nil {
			t.Fatal(err)
		}
		ready, written, err := gateway.Execute(ctx, plan, true, func(context.Context) error { return nil })
		if err != nil || !ready || !written {
			t.Fatalf("guarded gateway did not complete: %v %v %v", ready, written, err)
		}
	}
	status := func(host, peer, path string, want int) {
		t.Helper()
		port := strconv.Itoa(profile.TLSPort)
		transport := &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12, RootCAs: original.ca, ServerName: host,
		}, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "tcp", net.JoinHostPort(peer, port))
		}}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+host+":"+port+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Forwarded-For", "127.0.0.1")
		res, err := (&http.Client{Transport: transport, Timeout: 4 * time.Second}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if err := res.Body.Close(); err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != want {
			t.Fatalf("%s%s on %s: got %d, want %d", host, path, peer, res.StatusCode, want)
		}
	}
	apply(profile)
	status(domain, "127.0.0.1", "/private", 403)
	status(domain, "127.0.0.1", "/private/report", 403)
	status(domain, "127.0.0.1", "/private-other", 204)
	status(domain, "127.0.0.1", "/origin-denied", 403)
	assertCaddyBlockedLog(t, ctx, logFile)
	status(sibling.Domain, "127.0.0.1", "/private", 204)
	status(domain, "127.0.0.1", "/maintenance", 403)
	status(sibling.Domain, "127.0.0.1", "/maintenance", 403)
	status(domain, "::1", "/public", 403)
	status(sibling.Domain, "::1", "/public", 204)
	profile.Version = "access-v3"
	profile.Sites[0].AccessPolicy.AllowCIDRs = nil
	profile.Sites[0].AccessPolicy.DenyCIDRs = []string{"::1/128"}
	apply(profile)
	status(domain, "::1", "/public", 403)
	status(domain, "127.0.0.1", "/public", 204)
	status(sibling.Domain, "::1", "/public", 204)
	apply(originalProfile)
	status(domain, "127.0.0.1", "/private", 204)
	status(domain, "::1", "/public", 204)
}

func assertCaddyBlockedLog(t *testing.T, ctx context.Context, file string) {
	t.Helper()
	for {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var marked, origin bool
		for _, line := range strings.Split(string(data), "\n") {
			var record struct {
				Status  int    `json:"status"`
				Marker  string `json:"plumego_access_decision"`
				Request struct {
					URI string `json:"uri"`
				} `json:"request"`
			}
			if json.Unmarshal([]byte(line), &record) != nil || record.Status != 403 {
				continue
			}
			switch record.Request.URI {
			case "/private":
				marked = record.Marker == GatewayBlockLogValue
			case "/origin-denied":
				if record.Marker != "" {
					t.Fatal("origin 403 was attributed to the gateway policy")
				}
				origin = true
			}
		}
		if marked && origin {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("incomplete Caddy evidence: marked=%t origin=%t", marked, origin)
		case <-time.After(20 * time.Millisecond):
		}
	}
}
