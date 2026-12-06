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

const memoryFixturePath = fixtureSystem + "/Memory"

func TestAcceptanceRedfishMemoryInventory(t *testing.T) {
	for _, test := range []struct {
		name      string
		enabled   bool
		reads     int32
		expected  string
		capacity  bool
		wantError provider.FailureKind
	}{
		{name: "disabled", reads: 2},
		{name: "unadvertised", enabled: true, reads: 2},
		{name: "empty", enabled: true, reads: 3, expected: `"memory":{"slots":0,"installed":0,"absent":0,"unclassified":0,"healthy":0,"warning":0,"critical":0,"unknown_health":0,"installed_mib":0}`, capacity: true},
		{name: "paged", enabled: true, reads: 8, expected: `"slots":4,"installed":3,"absent":1,"unclassified":0,"healthy":1,"warning":1,"critical":1,"unknown_health":0,"installed_mib":81920`, capacity: true},
		{name: "missing-capacity", enabled: true, reads: 8, expected: `"installed":3,"absent":1,"unclassified":0`},
		{name: "unknown-state", enabled: true, reads: 8, expected: `"installed":2,"absent":1,"unclassified":1`},
		{name: "unknown-health", enabled: true, reads: 8, expected: `"warning":0,"critical":1,"unknown_health":1`, capacity: true},
		{name: "duplicate-coordinate", enabled: true, wantError: provider.InvalidResponse},
		{name: "wrong-collection", enabled: true, wantError: provider.InvalidResponse},
		{name: "wrong-member", enabled: true, wantError: provider.InvalidResponse},
		{name: "wrong-self-link", enabled: true, wantError: provider.InvalidResponse},
		{name: "excessive-capacity", enabled: true, wantError: provider.InvalidResponse},
		{name: "throttled", enabled: true, wantError: provider.Throttled},
	} {
		t.Run(test.name, func(t *testing.T) {
			const service = "6dfa9bd0-98bf-49a1-ad93-a98567937e16"
			var reads atomic.Int32
			fixture := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Error("memory inventory used a non-read method")
				}
				body, status := memoryInventoryFixture(r.URL.RequestURI(), service, test.name)
				if status == http.StatusNotFound {
					t.Error("memory inventory followed an unrelated link")
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				_, _ = w.Write([]byte(body))
			}))
			t.Cleanup(fixture.Close)
			cfg := Config{Endpoint: fixture.URL, Site: "rack", UUID: service, User: "reader", Password: "fixture", InventoryMemory: test.enabled}
			client, err := ConnectWithReadBudget(t.Context(), cfg, fixture.Client().Transport, func(_ context.Context, identity bool) error {
				if !identity {
					reads.Add(1)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			page, err := client.Discover(t.Context(), provider.Scope{Provider: provider.Redfish, RemoteIdentity: cfg.Identity(), Region: "rack", Kind: provider.BareMetal}, "")
			if test.wantError != "" {
				if !provider.IsFailure(err, test.wantError) || len(page.Objects) != 0 {
					t.Fatalf("wanted %s with an empty page, got %v and %+v", test.wantError, err, page)
				}
				return
			}
			if err != nil || len(page.Objects) != 1 || reads.Load() != test.reads {
				t.Fatalf("invalid discovery with %d guarded reads: %+v and %v", reads.Load(), page, err)
			}
			data, err := json.Marshal(page.Objects[0])
			if err != nil {
				t.Fatal(err)
			}
			body := string(data)
			if strings.Contains(body, `"memory":`) != (test.expected != "") || (test.expected != "" && !strings.Contains(body, test.expected)) ||
				strings.Contains(body, `"installed_mib":`) != test.capacity || strings.Contains(body, "private-dimm-serial") || strings.Contains(body, memoryFixturePath) {
				t.Fatalf("unexpected module inventory projection: %s", body)
			}
			if test.name == "paged" && !strings.Contains(body, `"fault_locations":[{"socket":0,"controller":0,"channel":0,"slot":2,"health":"warning"},{"socket":0,"controller":0,"channel":0,"slot":9,"health":"critical"}]`) {
				t.Fatalf("fault positions were not sorted or retained: %s", body)
			}
		})
	}
}

func memoryInventoryFixture(path, service, scenario string) (string, int) {
	const sc = http.StatusOK
	const collectionType = "#MemoryCollection.MemoryCollection"
	switch path {
	case rootPath:
		return `{"UUID":"` + service + `","Systems":{"@odata.id":"/redfish/v1/Systems"}}`, sc
	case "/redfish/v1/Systems":
		return `{"Members@odata.count":1,"Members":[{"@odata.id":"` + fixtureSystem + `"}]}`, sc
	case fixtureSystem:
		location := fmt.Sprintf(`{"@odata.id":%q}`, memoryFixturePath)
		switch scenario {
		case "unadvertised":
			location = "null"
		case "wrong-collection":
			location = `{"@odata.id":"/redfish/v1/Systems/other/Memory"}`
		}
		return `{"@odata.id":"` + fixtureSystem + `","UUID":"10101010-2121-4343-8282-545454545454","Name":"Fixture","SystemType":"Physical","Memory":` + location + `}`, sc
	case memoryFixturePath:
		header := fmt.Sprintf(`{"@odata.id":%q,"@odata.type":%q,`, memoryFixturePath, collectionType)
		if scenario == "empty" {
			return header + `"Members@odata.count":0,"Members":[]}`, sc
		}
		target := memoryFixturePath + "/module9"
		if scenario == "wrong-member" {
			target = "/redfish/v1/Systems/other/Memory/module9"
		}
		return header + fmt.Sprintf(`"Members@odata.count":4,"Members":[{"@odata.id":%q}],"Members@odata.nextLink":%q}`, target, memoryFixturePath+"?$skip=1"), sc
	case memoryFixturePath + "?$skip=1":
		return fmt.Sprintf(`{"@odata.id":%q,"@odata.type":%q,"Members@odata.count":4,"Members":[{"@odata.id":%q},{"@odata.id":%q},{"@odata.id":%q}]}`,
			memoryFixturePath, collectionType, memoryFixturePath+"/module2", memoryFixturePath+"/module3", memoryFixturePath+"/empty"), sc
	}
	return memoryFixtureMember(path, scenario)
}

func memoryFixtureMember(path, scenario string) (string, int) {
	var state, health, capacity string
	var slot int
	switch path {
	case memoryFixturePath + "/module9":
		if scenario == "throttled" {
			return "", http.StatusTooManyRequests
		}
		state, health, capacity, slot = "UnavailableOffline", "Critical", "32768", 9
		if scenario == "wrong-self-link" {
			path = "/redfish/v1/Systems/other/Memory/module9"
		}
	case memoryFixturePath + "/module2":
		state, health, capacity, slot = "Degraded", "Warning", "32768", 2
		if scenario == "duplicate-coordinate" {
			slot = 9
		}
		if scenario == "unknown-health" {
			health = ""
		}
	case memoryFixturePath + "/module3":
		state, health, capacity, slot = "Enabled", "OK", "16384", 3
		switch scenario {
		case "missing-capacity":
			capacity = "null"
		case "unknown-state":
			state = ""
		case "excessive-capacity":
			capacity = "9007199254740991"
		}
	case memoryFixturePath + "/empty":
		state, capacity, slot = "Absent", "null", 4
	default:
		return "", http.StatusNotFound
	}
	return fmt.Sprintf(`{"@odata.id":%q,"@odata.type":"#Memory.v1_24_0.Memory","Status":{"State":%q,"Health":%q},"CapacityMiB":%s,
		"MemoryLocation":{"Socket":0,"MemoryController":0,"Channel":0,"Slot":%d},"SerialNumber":"private-dimm-serial"}`, path, state, health, capacity, slot), http.StatusOK
}
