package redfish

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/internal/provider"
)

const fixtureSystem = "/redfish/v1/Systems/system1"
const fixtureStorage = fixtureSystem + "/Storage"
const fixtureDrive = "/redfish/v1/Chassis/chassis1/Drives/disk1"
const fixtureEmptyDrive = "/redfish/v1/Chassis/chassis1/Drives/empty"

func TestAcceptanceRedfishStorageInventory(t *testing.T) {
	const service = "6dfa9bd0-98bf-49a1-ad93-a98567937e16"
	const machine = "10101010-2121-4343-8282-545454545454"
	for _, scenario := range []struct {
		name, fault, capacity string
		enabled               bool
		want                  provider.FailureKind
	}{
		{name: "disabled"},
		{name: "two pages with shared drive and empty bay", enabled: true, capacity: "9007199254740993"},
		{name: "unreported capacity", enabled: true, fault: "unknown bytes"},
		{name: "different system collection", enabled: true, fault: "mismatched storage collection", want: provider.InvalidResponse},
		{name: "different collection continuation", enabled: true, fault: "wrong continuation", want: provider.InvalidResponse},
		{name: "unrelated chassis drive", enabled: true, fault: "wrong chassis", want: provider.InvalidResponse},
		{name: "missing drive list", enabled: true, fault: "missing drives", want: provider.InvalidResponse},
		{name: "different drive self link", enabled: true, fault: "wrong drive", want: provider.InvalidResponse},
		{name: "BMC limits drive reads", enabled: true, fault: "throttle", want: provider.Throttled},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			var drives, guarded atomic.Int32
			fixture := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				var body string
				switch r.URL.RequestURI() {
				case rootPath:
					body = `{"UUID":"` + service + `","Systems":{"@odata.id":"/redfish/v1/Systems"}}`
				case "/redfish/v1/Systems":
					body = `{"Members@odata.count":1,"Members":[{"@odata.id":"` + fixtureSystem + `"}]}`
				case fixtureSystem:
					path := fixtureStorage
					if scenario.fault == "mismatched storage collection" {
						path = "/redfish/v1/Systems/unrelated/Storage"
					}
					body = `{"@odata.id":"` + fixtureSystem + `","UUID":"` + machine + `","Name":"Fixture","SystemType":"Physical",
						"Storage":{"@odata.id":"` + path + `"},"Links":{"Chassis":[{"@odata.id":"/redfish/v1/Chassis/chassis1"}]}}`
				case fixtureStorage:
					next := fixtureStorage + "?$skiptoken=a%2b"
					if scenario.fault == "wrong continuation" {
						next = fixtureSystem + "/Memory?$skiptoken=a%2b"
					}
					body = `{"@odata.type":"#StorageCollection.StorageCollection","@odata.id":"` + fixtureStorage + `",
						"Members@odata.count":2,"Members":[{"@odata.id":"` + fixtureStorage + `/1"}],"Members@odata.nextLink":"` + next + `"}`
				case fixtureStorage + "?$skiptoken=a%2b":
					body = `{"@odata.type":"#StorageCollection.StorageCollection","@odata.id":"` + fixtureStorage + `",
						"Members@odata.count":2,"Members":[{"@odata.id":"` + fixtureStorage + `/2"}]}`
				case fixtureStorage + "/1", fixtureStorage + "/2":
					drive := fixtureDrive
					if scenario.fault == "wrong chassis" {
						drive = "/redfish/v1/Chassis/unrelated/Drives/disk1"
					}
					body = `{"@odata.type":"#Storage.v1_13_0.Storage","@odata.id":"` + r.URL.Path + `",
						"Drives":[{"@odata.id":"` + drive + `"},{"@odata.id":"` + fixtureEmptyDrive + `"}]}`
					if scenario.fault == "missing drives" {
						body = `{"@odata.type":"#Storage.v1_13_0.Storage","@odata.id":"` + r.URL.Path + `"}`
					}
				case fixtureDrive:
					drives.Add(1)
					if scenario.fault == "throttle" {
						w.Header().Set("Retry-After", "5")
						w.WriteHeader(http.StatusTooManyRequests)
						return
					}
					id, capacity := fixtureDrive, "9007199254740993"
					if scenario.fault == "wrong drive" {
						id = fixtureEmptyDrive
					}
					if scenario.fault == "unknown bytes" {
						capacity = "null"
					}
					body = `{"@odata.type":"#Drive.v1_19_0.Drive","@odata.id":"` + id + `",
						"CapacityBytes":` + capacity + `,"SerialNumber":"fixture-private-drive-serial","Status":{"State":"Enabled","Health":"Warning"}}`
				case fixtureEmptyDrive:
					drives.Add(1)
					body = `{"@odata.type":"#Drive.v1_19_0.Drive","@odata.id":"` + fixtureEmptyDrive + `","Status":{"State":"Absent"}}`
				default:
					t.Error("unexpected Redfish request")
					w.WriteHeader(http.StatusNotFound)
					return
				}
				_, _ = w.Write([]byte(body))
			}))
			t.Cleanup(fixture.Close)
			cfg := Config{Endpoint: fixture.URL, UUID: service, Site: "rack", User: "reader", Password: "fixture"}
			if scenario.enabled {
				if err := json.Unmarshal([]byte(`{"inventory_storage":true}`), &cfg); err != nil {
					t.Fatal(err)
				}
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
			if scenario.want != "" {
				if !provider.IsFailure(err, scenario.want) || len(page.Objects) != 0 {
					t.Fatalf("want failure %s without a partial page, got objects=%d error=%v", scenario.want, len(page.Objects), err)
				}
				if scenario.want == provider.Throttled {
					var failure *provider.Failure
					if !errors.As(err, &failure) || failure.RetryAfter != 5*time.Second {
						t.Fatal("storage request lost Retry-After")
					}
				}
				return
			}
			if err != nil || len(page.Objects) != 1 {
				t.Fatalf("unexpected storage discovery: %v", err)
			}
			payload, err := json.Marshal(page.Objects[0])
			if err != nil {
				t.Fatal(err)
			}
			if !scenario.enabled {
				if drives.Load() != 0 || guarded.Load() != 2 || strings.Contains(string(payload), `"storage"`) {
					t.Fatal("disabled profile fetched storage")
				}
				return
			}
			if drives.Load() != 2 || guarded.Load() != 8 || !strings.Contains(string(payload), `"drive_count":1`) ||
				!strings.Contains(string(payload), `"warning_drives":1`) || strings.Contains(string(payload), "fixture-private-drive-serial") {
				t.Fatalf("storage summary or guarded read count is wrong: %s", payload)
			}
			got := strings.Contains(string(payload), `"raw_capacity_bytes":"`+scenario.capacity+`"`)
			if (scenario.capacity == "" && strings.Contains(string(payload), "raw_capacity_bytes")) || (scenario.capacity != "" && !got) {
				t.Fatalf("unexpected raw capacity: %s", payload)
			}
		})
	}
}
