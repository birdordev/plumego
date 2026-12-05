package redfish

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"with-cloud-manager/internal/provider"
)

const chassisSensors = chassisInventoryRack + "/Sensors"

func TestAcceptanceRedfishChassisTemperature(t *testing.T) {
	for _, tc := range []struct {
		name          string
		health, temp  bool
		sensors, body string
		legacyReads   int32
		want          provider.BareMetalComponentHealth
		measured      int
		unclassified  int
		max           int
		invalid       bool
	}{
		{name: "modern paginated collection", temp: true, sensors: chassisSensors,
			want:     provider.BareMetalComponentHealth{ReportingChassis: 1, Count: 3, Healthy: 1, Critical: 1},
			measured: 1, unclassified: 1, max: -3},
		{name: "one legacy read for fans and temperatures", health: true, temp: true, legacyReads: 1,
			body: `"Fans":[{"MemberId":"1","Status":{"Health":"OK"}}],"Temperatures":[{"MemberId":"1","ReadingCelsius":0,"Status":{"Health":"Warning"}}]`,
			want: provider.BareMetalComponentHealth{ReportingChassis: 1, Count: 1, Warning: 1}, measured: 1},
		{name: "temperature only ignores unused fan payload", temp: true, legacyReads: 1,
			body: `"Fans":{},"Temperatures":[]`, want: provider.BareMetalComponentHealth{ReportingChassis: 1}},
		{name: "fan only ignores temperature payload and link", health: true, legacyReads: 1, sensors: chassisInventoryShared + "/Sensors",
			body: `"Fans":[],"Temperatures":{}`},
		{name: "legacy null is unreported", temp: true, legacyReads: 1, body: `"Temperatures":null`},
		{name: "foreign chassis collection", temp: true, sensors: chassisInventoryShared + "/Sensors", invalid: true},
		{name: "legacy duplicate", temp: true, body: `"Temperatures":[{"MemberId":"1"},{"MemberId":"1"}]`, legacyReads: 1, invalid: true},
		{name: "legacy incomplete collection", temp: true, body: `"Temperatures":[],"Temperatures@odata.nextLink":"more"`, legacyReads: 1, invalid: true},
		{name: "invalid modern continuation", temp: true, sensors: chassisSensors, invalid: true},
		{name: "invalid modern member", temp: true, sensors: chassisSensors, invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var legacyReads atomic.Int32
			const service = "6dfa9bd0-98bf-49a1-ad93-a98567937e16"
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				path := r.URL.Path
				var body string
				switch {
				case path == chassisInventoryRack:
					links := fmt.Sprintf(`"Links":{"ComputerSystems":[{"@odata.id":%q}]},"Thermal":{"@odata.id":%q}`, fixtureSystem, path+"/Thermal")
					if tc.sensors != "" {
						links += fmt.Sprintf(`,"Sensors":{"@odata.id":%q}`, tc.sensors)
					}
					body = chassisInventoryResource(path, "Chassis", links)
				case path == chassisInventoryRack+"/Thermal":
					legacyReads.Add(1)
					body = chassisInventoryResource(path, "Thermal", tc.body)
				case strings.HasPrefix(path, chassisSensors):
					body = temperatureSensorDocument(r.URL.RequestURI(), tc.name)
				default:
					body, _ = chassisInventoryFixture(r.URL.RequestURI(), service, "mixed")
				}
				if r.Method != http.MethodGet || body == "" || body == "{}" {
					t.Errorf("unexpected temperature inventory request: %s %s", r.Method, r.URL.RequestURI())
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				if _, err := fmt.Fprint(w, body); err != nil {
					t.Error(err)
				}
			}))
			t.Cleanup(server.Close)
			cfg := Config{Endpoint: server.URL, UUID: service, Site: "rack", User: "reader", Password: "fixture",
				InventoryChassisHealth: tc.health, InventoryChassisTemperature: tc.temp}
			client, err := Connect(t.Context(), cfg, server.Client().Transport)
			if err != nil {
				t.Fatal(err)
			}
			page, err := client.Discover(t.Context(), provider.Scope{Provider: provider.Redfish, RemoteIdentity: cfg.Identity(),
				Region: cfg.Site, Kind: provider.BareMetal}, "")
			if legacyReads.Load() != tc.legacyReads {
				t.Fatalf("legacy reads = %d, want %d", legacyReads.Load(), tc.legacyReads)
			}
			if tc.invalid {
				if !provider.IsFailure(err, provider.InvalidResponse) || len(page.Objects) != 0 {
					t.Fatalf("invalid temperature evidence published: %+v, %v", page, err)
				}
				return
			}
			if err != nil || len(page.Objects) != 1 {
				t.Fatalf("temperature discovery: %+v, %v", page, err)
			}
			if page.Objects[0].BareMetal == nil || page.Objects[0].BareMetal.ChassisHealth == nil {
				t.Fatal("discovery returned no chassis health coverage")
			}
			chassis := page.Objects[0].BareMetal.ChassisHealth
			if chassis.VerifiedChassis != 1 || chassis.UnverifiedChassis != 1 || (chassis.Fans != nil) != tc.health {
				t.Fatalf("wrong chassis or fan coverage: %+v", chassis)
			}
			got := chassis.TemperatureSensors
			if tc.want.ReportingChassis == 0 {
				if got != nil {
					t.Fatalf("unreported temperature produced %+v", got)
				}
				return
			}
			if got == nil || got.BareMetalComponentHealth != tc.want || got.Unclassified != tc.unclassified ||
				got.Measured != tc.measured || (tc.measured != 0 && (got.MaxCelsius == nil || *got.MaxCelsius != tc.max)) ||
				(tc.measured == 0 && got.MaxCelsius != nil) {
				t.Fatalf("wrong temperature summary: %+v", got)
			}
		})
	}
}

func temperatureSensorDocument(uri, scenario string) string {
	collection := func(fields string) string {
		return fmt.Sprintf(`{"@odata.id":%q,"@odata.type":"#SensorCollection.SensorCollection",%s}`, chassisSensors, fields)
	}
	switch uri {
	case chassisSensors:
		next := chassisSensors + "?$skiptoken=fixture"
		if scenario == "invalid modern continuation" {
			next = chassisInventoryShared + "/Sensors?$skiptoken=fixture"
		}
		return collection(fmt.Sprintf(`"Members@odata.count":6,"Members":[{"@odata.id":%q}],"Members@odata.nextLink":%q`, chassisSensors+"/cool", next))
	case chassisSensors + "?$skiptoken=fixture":
		return collection(fmt.Sprintf(`"Members@odata.count":6,"Members":[{"@odata.id":%q},{"@odata.id":%q},{"@odata.id":%q},{"@odata.id":%q},{"@odata.id":%q}]`,
			chassisSensors+"/failed", chassisSensors+"/unclassified", chassisSensors+"/absent", chassisSensors+"/other", chassisSensors+"/unknown"))
	case chassisSensors + "/cool":
		return chassisInventoryResource(uri, "Sensor", `"ReadingType":"Temperature","Reading":-2.5,"ReadingUnits":"Cel","Status":{"Health":"OK"}`)
	case chassisSensors + "/failed":
		if scenario == "invalid modern member" {
			return chassisInventoryResource(uri, "Fan", `"ReadingType":"Temperature"`)
		}
		return chassisInventoryResource(uri, "Sensor", `"ReadingType":"Temperature","Reading":81,"ReadingUnits":"Cel","Status":{"State":"UnavailableOffline","Health":"Critical"}`)
	case chassisSensors + "/unclassified":
		return chassisInventoryResource(uri, "Sensor", `"Reading":99,"ReadingUnits":"Cel"`)
	case chassisSensors + "/absent":
		return chassisInventoryResource(uri, "Sensor", `"ReadingType":"Temperature","Status":{"State":"Absent","Health":"Critical"}`)
	case chassisSensors + "/other":
		return chassisInventoryResource(uri, "Sensor", `"ReadingType":"Power","Status":{"Health":"Critical"}`)
	case chassisSensors + "/unknown":
		return chassisInventoryResource(uri, "Sensor", `"ReadingType":"Temperature","Reading":99,"ReadingUnits":"[degF]"`)
	default:
		return ""
	}
}
