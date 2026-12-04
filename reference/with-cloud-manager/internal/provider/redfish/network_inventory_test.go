package redfish

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"with-cloud-manager/internal/provider"
)

const fixtureEthernet = fixtureSystem + "/EthernetInterfaces"

func TestAcceptanceRedfishNetworkInventory(t *testing.T) {
	for _, scenario := range []struct {
		name    string
		enabled bool
		want    string
		failure provider.FailureKind
	}{
		{name: "disabled"},
		{name: "unadvertised", enabled: true},
		{name: "empty", enabled: true, want: `"network":{"interface_count":0,"link_up":0,"link_down":0,"no_link":0,"disabled":0,"unknown":0,"link_up_speed_mbps":"0"}`},
		{name: "partitioned", enabled: true, want: `"network":{"interface_count":6,"link_up":2,"link_down":1,"no_link":1,"disabled":1,"unknown":1,"link_up_speed_mbps":"11000"}`},
		{name: "missing speed", enabled: true, want: `"network":{"interface_count":6,"link_up":2,"link_down":1,"no_link":1,"disabled":1,"unknown":1}`},
		{name: "management collection", enabled: true, failure: provider.InvalidResponse},
		{name: "cross collection member", enabled: true, failure: provider.InvalidResponse},
		{name: "cross collection continuation", enabled: true, failure: provider.InvalidResponse},
		{name: "incomplete collection", enabled: true, failure: provider.InvalidResponse},
		{name: "throttle", enabled: true, failure: provider.Throttled},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			var guarded atomic.Int32
			const service = "6dfa9bd0-98bf-49a1-ad93-a98567937e16"
			fixture := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				body, status := networkInventoryFixture(r.URL.RequestURI(), service, scenario.name)
				if status == http.StatusNotFound {
					t.Error("unexpected request for an untrusted or unadvertised interface")
				}
				w.WriteHeader(status)
				_, _ = w.Write([]byte(body))
			}))
			t.Cleanup(fixture.Close)
			cfg := Config{Endpoint: fixture.URL, UUID: service, Site: "rack", User: "reader", Password: "fixture"}
			if err := json.Unmarshal([]byte(fmt.Sprintf(`{"inventory_network":%t}`, scenario.enabled)), &cfg); err != nil {
				t.Fatal(err)
			}
			client, err := ConnectWithReadBudget(t.Context(), cfg, fixture.Client().Transport, func(_ context.Context, identity bool) error {
				if !identity {
					guarded.Add(1)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			page, err := client.Discover(t.Context(), provider.Scope{Provider: provider.Redfish, RemoteIdentity: cfg.Identity(), Region: "rack", Kind: provider.BareMetal}, "")
			if scenario.failure != "" {
				if !provider.IsFailure(err, scenario.failure) || len(page.Objects) != 0 {
					t.Fatalf("want %s and an empty page, got %v, %v", scenario.failure, page, err)
				}
				return
			}
			if err != nil || len(page.Objects) != 1 {
				t.Fatalf("discover: %+v, %v", page, err)
			}
			data, err := json.Marshal(page.Objects[0])
			if err != nil {
				t.Fatal(err)
			}
			if scenario.want == "" {
				if guarded.Load() != 2 || strings.Contains(string(data), `"network"`) {
					t.Fatalf("unexpected optional inventory: %s", data)
				}
				return
			}
			expectedReads := int32(11)
			if scenario.name == "empty" {
				expectedReads = 3
			}
			if guarded.Load() != expectedReads || !strings.Contains(string(data), scenario.want) ||
				strings.Contains(string(data), "00:11:22:33:44:55") || strings.Contains(string(data), "192.0.2.10") {
				t.Fatalf("unexpected summary or guarded reads (%d): %s", guarded.Load(), data)
			}
		})
	}
}

func networkInventoryFixture(uri, service, scenario string) (string, int) {
	switch uri {
	case rootPath:
		return `{"UUID":"` + service + `","Systems":{"@odata.id":"/redfish/v1/Systems"}}`, http.StatusOK
	case "/redfish/v1/Systems":
		return `{"Members@odata.count":1,"Members":[{"@odata.id":"` + fixtureSystem + `"}]}`, http.StatusOK
	case fixtureSystem:
		var advertised string
		switch scenario {
		case "unadvertised":
			advertised = "null"
		case "management collection":
			advertised = `{"@odata.id":"/redfish/v1/Managers/1/EthernetInterfaces"}`
		default:
			advertised = `{"@odata.id":"` + fixtureEthernet + `"}`
		}
		return `{"@odata.id":"` + fixtureSystem + `","UUID":"10101010-2121-4343-8282-545454545454","Name":"Fixture","SystemType":"Physical","EthernetInterfaces":` + advertised + `}`, http.StatusOK
	case fixtureEthernet:
		header := `{"@odata.id":"` + fixtureEthernet + `","@odata.type":"#EthernetInterfaceCollection.EthernetInterfaceCollection",`
		if scenario == "empty" {
			return header + `"Members@odata.count":0,"Members":[]}`, http.StatusOK
		}
		member := fixtureEthernet + "/1"
		next := fixtureEthernet + "?$skiptoken=n%2B2"
		switch scenario {
		case "cross collection member":
			member = "/redfish/v1/Managers/1/EthernetInterfaces/1"
		case "cross collection continuation":
			next = fixtureSystem + "/NetworkInterfaces?$skiptoken=n%2B2"
		case "incomplete collection":
			return header + `"Members@odata.count":2,"Members":[{"@odata.id":"` + member + `"}]}`, http.StatusOK
		}
		return header + `"Members@odata.count":7,"Members":[{"@odata.id":"` + member + `"}],"Members@odata.nextLink":"` + next + `"}`, http.StatusOK
	case fixtureEthernet + "?$skiptoken=n%2B2":
		members := make([]string, 0, 6)
		for id := 2; id <= 7; id++ {
			members = append(members, fmt.Sprintf(`{"@odata.id":"%s/%d"}`, fixtureEthernet, id))
		}
		return `{"@odata.id":"` + fixtureEthernet + `","@odata.type":"#EthernetInterfaceCollection.EthernetInterfaceCollection","Members@odata.count":7,"Members":[` + strings.Join(members, ",") + `]}`, http.StatusOK
	}
	fields := map[string]string{
		"1": `"LinkStatus":"LinkUp","SpeedMbps":10000,"MACAddress":"00:11:22:33:44:55","IPv4Addresses":[{"Address":"192.0.2.10"}]`,
		"2": `"LinkStatus":"LinkDown","SpeedMbps":1000`,
		"3": `"LinkStatus":"NoLink"`,
		"4": `"InterfaceEnabled":false,"LinkStatus":"LinkUp","SpeedMbps":99999`,
		"5": `"LinkStatus":null`,
		"6": `"Status":{"State":"Absent"}`,
		"7": `"LinkStatus":"LinkUp","SpeedMbps":1000`,
	}
	if scenario == "missing speed" {
		fields["7"] = `"LinkStatus":"LinkUp","SpeedMbps":null`
	}
	if uri == fixtureEthernet+"/1" && scenario == "throttle" {
		return "", http.StatusTooManyRequests
	}
	if id, ok := strings.CutPrefix(uri, fixtureEthernet+"/"); ok && fields[id] != "" {
		return `{"@odata.id":"` + uri + `","@odata.type":"#EthernetInterface.v1_12_4.EthernetInterface",` + fields[id] + `}`, http.StatusOK
	}
	return "", http.StatusNotFound
}
