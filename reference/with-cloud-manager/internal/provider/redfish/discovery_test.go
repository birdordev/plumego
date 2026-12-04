package redfish

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"with-cloud-manager/internal/provider"
)

func TestEndpointNetworkPolicyRejectsUncontrolledTransport(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("custom transport bypassed the network policy")
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(server.Close)
	cfg := Config{Endpoint: server.URL, Site: "site-a", UUID: "6dfa9bd0-98bf-49a1-ad93-a98567937e16",
		User: "reader", Password: "fixture-token", EndpointNetworks: []string{"127.0.0.1/32", "::1/128"}}
	if _, err := Connect(t.Context(), cfg, server.Client().Transport); err == nil {
		t.Fatal("endpoint policy accepted an uncontrolled injected transport")
	}
}

func TestDiscoverRedfishEmptySystemSlots(t *testing.T) {
	const systems = "/redfish/v1/Systems"
	const slot = systems + "/blade-1"
	const server = systems + "/blade-2"
	const management = "6dfa9bd0-98bf-49a1-ad93-a98567937e16"
	const activeID = "10101010-2121-4343-8282-545454545454"
	const slotID = "20202020-3131-4444-8383-656565656565"
	const reserved = `"Status":{"State":"Absent"}`
	const identified = `"Name":"Blade 1","SystemType":"Physical","UUID":"` + slotID + `"`
	for _, tc := range []struct {
		name, fields, slotStatus string
		duplicate, wrongLink     bool
		allEmpty                 bool
		invalid                  bool
	}{
		{name: "empty slot without identifier", fields: reserved},
		{name: "physical slot with null identifier", fields: reserved + `,"SystemType":"Physical","UUID":null,"Name":null`},
		{name: "physical slot with zero UUID", fields: reserved + `,"SystemType":"Physical","UUID":"00000000-0000-0000-0000-000000000000"`},
		{name: "all slots empty", fields: reserved, allEmpty: true},
		{name: "identified absent blade", fields: identified + "," + reserved, slotStatus: "absent"},
		{name: "installed blade", fields: identified + `,"PowerState":"Off","Status":{"State":"Enabled"}`, slotStatus: "off"},
		{name: "present blade without identifier", fields: `"Status":{"State":"Enabled"},"SystemType":"Physical","UUID":null`, invalid: true},
		{name: "disabled blade without identifier", fields: `"Status":{"State":"Disabled"},"SystemType":"Physical"`, invalid: true},
		{name: "malformed absent identifier", fields: reserved + `,"SystemType":"Physical","UUID":"invalid"`, invalid: true},
		{name: "unknown system type", fields: reserved + `,"SystemType":"Unknown"`, invalid: true},
		{name: "duplicate absent path", fields: reserved, duplicate: true, invalid: true},
		{name: "mismatched absent self link", fields: reserved, wrongLink: true, invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				var body string
				switch r.URL.RequestURI() {
				case rootPath:
					body = `{"UUID":"` + management + `","Systems":{"@odata.id":"` + systems + `"}}`
				case systems:
					body = `{"Members@odata.count":2,"Members":[{"@odata.id":"` + slot + `"}],"Members@odata.nextLink":"` + systems + `?page=2"}`
				case systems + "?page=2":
					member := server
					if tc.duplicate {
						member = slot + "/"
					}
					body = `{"Members@odata.count":2,"Members":[{"@odata.id":"` + member + `"}]}`
				case slot:
					self := slot
					if tc.wrongLink {
						self = server
					}
					body = `{"@odata.id":"` + self + `",` + tc.fields + `}`
				case server:
					fields := `"SystemType":"Physical","UUID":"` + activeID + `","Name":"Blade 2","PowerState":"On"`
					if tc.allEmpty {
						fields = reserved
					}
					body = `{"@odata.id":"` + server + `",` + fields + `}`
				default:
					t.Error("unexpected Redfish fixture request")
					w.WriteHeader(http.StatusNotFound)
					return
				}
				_, _ = w.Write([]byte(body))
			}))
			t.Cleanup(fixture.Close)
			cfg := Config{Endpoint: fixture.URL, UUID: management, Site: "test-blades", User: "reader", Password: "fixture", AllowPower: true}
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
			if tc.invalid {
				if !provider.IsFailure(err, provider.InvalidResponse) || len(page.Objects) != 0 {
					t.Fatalf("invalid collection published objects: %+v, %v", page, err)
				}
				return
			}
			if err != nil || page.Next != "" {
				t.Fatalf("complete Systems collection was rejected: %+v, %v", page, err)
			}
			if tc.allEmpty {
				if len(page.Objects) != 0 {
					t.Fatalf("empty chassis published assets: %+v", page)
				}
				return
			}
			items := make(map[string]string, len(page.Objects))
			for _, item := range page.Objects {
				items[item.ID] = item.Status
			}
			want := 1
			if tc.slotStatus != "" {
				want++
				if items[slotID] != tc.slotStatus {
					t.Fatalf("incorrect inventory for identified blade: %+v", page)
				}
			}
			if len(page.Objects) != want || items[activeID] != "on" {
				t.Fatalf("unexpected physical inventory after following the second page: %+v", page)
			}
			if tc.slotStatus == "absent" {
				power := PowerOperator{Client: client}
				dispatch, err := power.PrepareBareMetalPower(t.Context(), scope, slotID, "power-on-bare-metal")
				if dispatch != nil || !provider.IsFailure(err, provider.PreconditionFailed) {
					t.Fatalf("power preparation accepted an absent blade: %v", err)
				}
			}
		})
	}
}
