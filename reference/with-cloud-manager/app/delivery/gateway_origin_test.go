package delivery

import (
	"net/http"
	"testing"
)

func TestGatewaySiteBindingSelectsExactlyOneOrigin(t *testing.T) {
	native := NativeLNMPReleaseBundle{Profile: "/site.json", Bundle: "/site-bundle", SHA256: "pinned"}
	for _, tc := range []struct {
		name    string
		binding SiteBinding
		valid   bool
	}{
		{"compose", SiteBinding{Bundle: "/compose.json"}, true},
		{"native", SiteBinding{NativeLNMP: &native}, true},
		{"missing", SiteBinding{}, false},
		{"ambiguous", SiteBinding{Bundle: "/compose.json", NativeLNMP: &native}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			profile := GatewayProfile{Name: "sites", Version: "v1", AdminSocket: "/private/caddy.sock", TLSPort: 443, Sites: []SiteBinding{tc.binding}}
			if err := profile.validate(); (err == nil) != tc.valid {
				t.Fatalf("origin enrollment valid=%t, got %v", tc.valid, err)
			}
		})
	}
}

func TestNativeGatewayOriginsShareAnAliasButRejectPortConflicts(t *testing.T) {
	binding := NativeLNMPReleaseBundle{Profile: "/site.json", Bundle: "/site-bundle", SHA256: "pinned"}
	active := gatewaySite{native: &gatewayNativeLNMP{bundle: binding,
		site: NativeLNMPProfile{Name: "native", Version: "v1", WebPort: 8080, MySQLPort: 3306, NginxReload: true}}}
	copy := *active.native
	if active.conflicts(gatewaySite{native: &copy}) {
		t.Fatal("two domains could not share the same native release")
	}
	copy.bundle.SHA256, copy.site.Name = "other", "other"
	copy.site.WebPort, copy.site.MySQLPort = active.native.site.MySQLPort, 13306
	if !active.conflicts(gatewaySite{native: &copy}) {
		t.Fatal("a second origin can claim the first site's MySQL listener")
	}
	compose := gatewaySite{bundle: ComposeBundle{Target: ComposeTarget{Port: active.native.site.WebPort}}}
	if !active.conflicts(compose) || !compose.conflicts(active) {
		t.Fatal("Compose and native sites can share an upstream port")
	}
	header := make(http.Header)
	if active.matchesOriginRevision(header) {
		t.Fatal("native readiness accepted a missing revision")
	}
	header.Set(lnmpNginxRevisionHeader, active.native.site.nginxRevision())
	if !active.matchesOriginRevision(header) {
		t.Fatal("native readiness rejected the approved revision")
	}
	header.Add(lnmpNginxRevisionHeader, "other")
	if active.matchesOriginRevision(header) {
		t.Fatal("native readiness accepted an ambiguous revision")
	}
}
