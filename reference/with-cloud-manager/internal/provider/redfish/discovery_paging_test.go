package redfish

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"with-cloud-manager/internal/provider"
)

func TestRedfishSystemsPaginationLinks(t *testing.T) {
	const systems = "/redfish/v1/Systems"
	const management = "6dfa9bd0-98bf-49a1-ad93-a98567937e16"
	const firstID = "10101010-2121-4343-8282-545454545454"
	const secondID = "20202020-3131-4444-8383-656565656565"
	const token = "$skiptoken=opaque%2b%2F%3d%23&mode=a+b"
	var foreignRequests atomic.Int32
	foreign := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		foreignRequests.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(foreign.Close)

	for _, tt := range []struct {
		name, collection, next string
		repeat, redirect       bool
		pages                  int32
		invalid                bool
	}{
		{name: "path reference", collection: systems, next: systems + "?" + token, pages: 2},
		{name: "absolute same origin", collection: systems, next: "https://{bmc}" + systems + "?" + token, pages: 2},
		{name: "authority reference", collection: systems, next: "//{bmc}" + systems + "?" + token, pages: 2},
		{name: "advertised collection with trailing slash", collection: systems + "/", next: systems + "?" + token, pages: 2},
		{name: "other TLS endpoint", collection: systems, next: foreign.URL + systems + "?" + token, pages: 1, invalid: true},
		{name: "other authority reference", collection: systems, next: strings.TrimPrefix(foreign.URL, "https:") + systems + "?" + token, pages: 1, invalid: true},
		{name: "non HTTPS", collection: systems, next: "http://{bmc}" + systems + "?" + token, pages: 1, invalid: true},
		{name: "different collection", collection: systems, next: "https://{bmc}/redfish/v1/Managers?" + token, pages: 1, invalid: true},
		{name: "userinfo", collection: systems, next: "https://fixture@{bmc}" + systems + "?" + token, pages: 1, invalid: true},
		{name: "empty fragment", collection: systems, next: "//{bmc}" + systems + "?" + token + "#", pages: 1, invalid: true},
		{name: "missing query", collection: systems, next: "//{bmc}" + systems, pages: 1, invalid: true},
		{name: "same token through alternate URI", collection: systems, next: "//{bmc}" + systems + "?" + token, pages: 2, repeat: true, invalid: true},
		{name: "subsequent redirect", collection: systems, next: "//{bmc}" + systems + "?" + token, pages: 2, redirect: true, invalid: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var pages atomic.Int32
			fixture := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				var body string
				switch r.URL.RequestURI() {
				case rootPath:
					body = `{"UUID":"` + management + `","Systems":{"@odata.id":"` + tt.collection + `"}}`
				case tt.collection:
					pages.Add(1)
					next := strings.ReplaceAll(tt.next, "{bmc}", r.Host)
					body = `{"Members@odata.count":2,"Members":[{"@odata.id":"` + systems + `/one"}],"Members@odata.nextLink":"` + next + `"}`
				case systems + "?" + token:
					pages.Add(1)
					if tt.redirect {
						http.Redirect(w, r, foreign.URL+systems+"?"+token, http.StatusFound)
						return
					}
					body = `{"Members@odata.count":2,"Members":[{"@odata.id":"` + systems + `/two"}]`
					if tt.repeat {
						body += `,"Members@odata.nextLink":"https://` + r.Host + systems + `/?` + token + `"`
					}
					body += "}"
				case systems + "/one", systems + "/two":
					id := firstID
					if strings.HasSuffix(r.URL.Path, "/two") {
						id = secondID
					}
					body = `{"@odata.id":"` + r.URL.Path + `","UUID":"` + id + `","Name":"Fixture","SystemType":"Physical","PowerState":"On"}`
				default:
					t.Error("unexpected Redfish request path or changed pagination token")
					w.WriteHeader(http.StatusNotFound)
					return
				}
				_, _ = w.Write([]byte(body))
			}))
			t.Cleanup(fixture.Close)
			cfg := Config{Endpoint: fixture.URL, UUID: management, Site: "test-paging", User: "reader", Password: "fixture"}
			client, err := Connect(t.Context(), cfg, fixture.Client().Transport)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := client.Close(t.Context()); err != nil {
					t.Error(err)
				}
			})
			scope := provider.Scope{Provider: provider.Redfish, RemoteIdentity: cfg.Identity(), Region: cfg.Site, Kind: provider.BareMetal}
			page, err := client.Discover(t.Context(), scope, "")
			if pages.Load() != tt.pages || foreignRequests.Load() != 0 {
				t.Fatalf("unexpected requests: collection=%d, foreign=%d", pages.Load(), foreignRequests.Load())
			}
			if tt.invalid {
				if !provider.IsFailure(err, provider.InvalidResponse) || len(page.Objects) != 0 {
					t.Fatalf("invalid pagination published assets: %+v, %v", page, err)
				}
				return
			}
			if err != nil || len(page.Objects) != 2 || page.Objects[0].ID != firstID || page.Objects[1].ID != secondID {
				t.Fatalf("pagination did not return both physical systems: %+v, %v", page, err)
			}
		})
	}
}

func TestRedfishSystemsPaginationDefaultHTTPSPort(t *testing.T) {
	const systems = "/redfish/v1/Systems"
	for _, tc := range []struct{ endpoint, nextAuthority string }{
		{"bmc.example", "BMC.example:443"},
		{"bmc.example:443", "BMC.example"},
		{"[2001:db8::1]", "[2001:DB8::1]:443"},
	} {
		t.Run(tc.endpoint, func(t *testing.T) {
			client := &Client{base: &url.URL{Scheme: "https", Host: tc.endpoint}}
			next, err := client.nextCollectionPage("https://"+tc.nextAuthority+systems+"?$skip=1", systems)
			if err != nil || next.String() != systems+"?$skip=1" {
				t.Fatalf("equivalent HTTPS authority was rejected: %v, %v", next, err)
			}
			if _, err := client.nextCollectionPage("https://"+tc.endpoint+systems+"/?page=2#", systems); !provider.IsFailure(err, provider.InvalidResponse) {
				t.Fatalf("empty fragment accepted: %v", err)
			}
		})
	}
}
