package delivery

import (
	"encoding/json"
	"testing"
)

func TestGatewayLifecyclePreservesOtherRoutes(t *testing.T) {
	bind := func(id, host, upstream string) gatewayRoute {
		return gatewayRoute{ID: id, Match: []map[string][]string{{"host": {host}}},
			Handle: []map[string]any{{"handler": "reverse_proxy", "upstreams": []map[string]string{{"dial": upstream}}}}, Terminal: true}
	}
	encode := func(routes ...gatewayRoute) []byte {
		t.Helper()
		raw, err := json.Marshal(routes)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	first := bind("plumego-site-sites-a", "a.example.test", "127.0.0.1:8080")
	second := bind("plumego-site-sites-b", "b.example.test", "127.0.0.1:8081")
	otherUpstream := bind(second.ID, second.host(), "127.0.0.1:9000")
	g := Gateway{profile: GatewayProfile{Name: "sites", Lifecycle: "retire", RetireDomains: []string{first.host()}},
		routes: encode(second)}
	if !g.allowsLifecycle(encode(first, second)) || g.allowsLifecycle(encode(first, otherUpstream)) {
		t.Fatal("retirement accepted a change to a retained site")
	}
	g.profile.Lifecycle, g.profile.RetireDomains = "adopt", nil
	g.routes = encode(first, second)
	external := first
	external.ID = "manually-managed"
	if !g.allowsLifecycle(encode(external, second)) || g.allowsLifecycle(encode(external, otherUpstream)) ||
		g.allowsLifecycle(encode(external)) {
		t.Fatal("adoption scope was not preserved")
	}
}
