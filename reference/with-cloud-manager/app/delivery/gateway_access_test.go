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
		DenyRequests: []GatewayRequestRule{{ID: "forms", PathPrefix: "/forms", Methods: []string{"POST"}, BodyContains: "marker={preview}*"}},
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
	routes := route.Handle[0]["routes"].([]any)
	bodyRoutes := routes[len(routes)-1].(map[string]any)["handle"].([]any)[0].(map[string]any)["routes"].([]any)
	bodyRoutes[1].(map[string]any)["handle"] = []map[string]any{gatewayProxyHandler(18081)}
	if gateway.retirementRouteMatches(route) {
		t.Fatal("retirement accepted an alternate upstream inside the body guard")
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
	profile.AccessPolicy = &GatewayAccessPolicy{DenyPathPrefixes: []string{"/maintenance"}, LogBlocks: true,
		DenyRequests: []GatewayRequestRule{{ID: "disable-method", PathPrefix: "/legacy", Methods: []string{"DELETE"}}}}
	profile.Sites[0].AccessPolicy = &GatewayAccessPolicy{AllowCIDRs: []string{"127.0.0.1/32"},
		DenyPathPrefixes: []string{"/private"}, LogBlocks: true,
		DenyRequests: []GatewayRequestRule{
			{ID: "close-preview", PathPrefix: "/forms", Methods: []string{"POST"},
				Headers: map[string]string{"x-release-mode": "preview"}, Query: map[string]string{"channel": "beta"}},
			{ID: "body-marker", PathPrefix: "/body-check", Methods: []string{"POST"}, BodyContains: liveGatewayBodyMarker},
		}}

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
	requestStatus := func(host, peer, method, path, mode string, want int) {
		t.Helper()
		port := strconv.Itoa(profile.TLSPort)
		transport := &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12, RootCAs: original.ca, ServerName: host,
		}, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "tcp", net.JoinHostPort(peer, port))
		}}
		req, err := http.NewRequestWithContext(ctx, method, "https://"+host+":"+port+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Forwarded-For", "127.0.0.1")
		if mode != "" {
			req.Header.Set("X-Release-Mode", mode)
		}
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
	status := func(host, peer, path string, want int) {
		t.Helper()
		requestStatus(host, peer, http.MethodGet, path, "", want)
	}
	apply(profile)
	status(domain, "127.0.0.1", "/private", 403)
	status(domain, "127.0.0.1", "/private/report", 403)
	status(domain, "127.0.0.1", "/private-other", 204)
	status(domain, "127.0.0.1", "/origin-denied", 403)
	requestStatus(domain, "127.0.0.1", http.MethodPost, "/forms/submit?channel=stable&channel=beta", "preview", 403)
	requestStatus(domain, "127.0.0.1", http.MethodGet, "/forms/submit?channel=beta", "preview", 204)
	requestStatus(domain, "127.0.0.1", http.MethodPost, "/forms/submit?channel=beta", "released", 204)
	requestStatus(domain, "127.0.0.1", http.MethodPost, "/forms/submit?channel=stable", "preview", 204)
	requestStatus(domain, "127.0.0.1", http.MethodPost, "/forms-other?channel=beta", "preview", 204)
	requestStatus(sibling.Domain, "127.0.0.1", http.MethodPost, "/forms/submit?channel=beta", "preview", 204)
	requestStatus(sibling.Domain, "127.0.0.1", http.MethodDelete, "/legacy", "", 403)
	assertCaddyBlockedLog(t, ctx, logFile)
	status(sibling.Domain, "127.0.0.1", "/private", 204)
	status(domain, "127.0.0.1", "/maintenance", 403)
	status(sibling.Domain, "127.0.0.1", "/maintenance", 403)
	status(domain, "::1", "/public", 403)
	status(sibling.Domain, "::1", "/public", 204)
	assertLiveGatewayBodyPolicy(t, ctx, original, domain, sibling.Domain, logFile)
	profile.Version = "access-v3"
	profile.Sites[0].AccessPolicy.AllowCIDRs = nil
	profile.Sites[0].AccessPolicy.DenyCIDRs = []string{"::1/128"}
	apply(profile)
	status(domain, "::1", "/public", 403)
	status(domain, "127.0.0.1", "/public", 204)
	status(sibling.Domain, "::1", "/public", 204)
	apply(originalProfile)
	status(domain, "127.0.0.1", "/private", 204)
	requestStatus(domain, "127.0.0.1", http.MethodPost, "/forms/submit?channel=beta", "preview", 204)
	assertLiveGatewayBodyRequest(t, ctx, original, domain, http.MethodPost, "/body-check", liveGatewayBodyMarker, "", false, 204)
	status(domain, "::1", "/public", 204)
}

func assertCaddyBlockedLog(t *testing.T, ctx context.Context, file string) {
	t.Helper()
	for {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var marked, origin, namedSite, namedGateway bool
		for _, line := range strings.Split(string(data), "\n") {
			var record struct {
				Status  int    `json:"status"`
				Marker  string `json:"plumego_access_decision"`
				Rule    string `json:"plumego_access_rule"`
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
				if record.Marker != "" || record.Rule != "" {
					t.Fatal("origin 403 was attributed to the gateway policy")
				}
				origin = true
			case "/forms/submit?channel=stable&channel=beta":
				namedSite = record.Marker == GatewayBlockLogValue && record.Rule == "site/close-preview"
			case "/legacy":
				namedGateway = record.Marker == GatewayBlockLogValue && record.Rule == "gateway/disable-method"
			}
		}
		if marked && origin && namedSite && namedGateway {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("incomplete Caddy evidence: marked=%t origin=%t site=%t gateway=%t", marked, origin, namedSite, namedGateway)
		case <-time.After(20 * time.Millisecond):
		}
	}
}
