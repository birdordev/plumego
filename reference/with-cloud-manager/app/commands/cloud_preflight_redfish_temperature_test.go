package commands

import (
	"encoding/json"
	"strings"
	"testing"

	"with-cloud-manager/internal/provider"
)

func fixtureRedfishTemperatureSpec() *redfishTemperaturePreflightSpec {
	return &redfishTemperaturePreflightSpec{MinimumCompleteSystems: 1, MinimumSensorsPerSystem: 1, MinimumMeasuredPerSystem: 1}
}

func TestAcceptanceRedfishTemperaturePreflight(t *testing.T) {
	const insufficient = "minimum_redfish_temperature_coverage_not_met"
	for _, tc := range []struct {
		name, mode, issue                 string
		budget, requests, complete, meets int
		allowsMissingReading, combined    bool
	}{
		{name: "independent healthy-state coverage", mode: "session chassis temperature", budget: 11, requests: 11, complete: 1, meets: 1},
		{name: "combined with fan and power", mode: "session chassis temperature", budget: 13, requests: 13, complete: 1, meets: 1, combined: true},
		{name: "no Celsius reading", mode: "session chassis temperature missing reading", budget: 11, requests: 11, complete: 1, issue: insufficient},
		{name: "Celsius is optional at zero minimum", mode: "session chassis temperature missing reading", budget: 11, requests: 11, complete: 1, meets: 1, allowsMissingReading: true},
		{name: "unclassified sensor", mode: "session chassis temperature unclassified", budget: 11, requests: 11, issue: insufficient},
		{name: "session cleanup retains budget", mode: "session chassis temperature", budget: 10, requests: 10, issue: "request_budget_exhausted"},
		{name: "temperature must be enabled", budget: 11, issue: "redfish_temperature_inventory_disabled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bmc, entry, path := newSitePreflightFixture(t, provider.Redfish, tc.mode)
			entry.RedfishTemperature = fixtureRedfishTemperatureSpec()
			entry.MaxRequests = tc.budget
			if tc.allowsMissingReading {
				entry.RedfishTemperature.MinimumMeasuredPerSystem = 0
			}
			profile := readPreflightProfile(path, entry)
			if tc.combined {
				entry.RedfishChassis = fixtureRedfishChassisSpec()
				profile.redfish.InventoryChassisHealth = true
			}
			result := checkCloudPreflight(t.Context(), profile, entry, nil)
			completed := tc.requests > 0 && tc.issue != "request_budget_exhausted"
			if result.Completed != completed || result.Passed != (tc.issue == "") || result.Issue != tc.issue ||
				result.Requests != tc.requests || int(bmc.requests.Load()) != tc.requests {
				t.Fatalf("unexpected temperature preflight: %+v, BMC requests %d", result, bmc.requests.Load())
			}
			if (result.RedfishChassis != nil) != tc.combined {
				t.Fatalf("unexpected fan and power coverage: %+v", result.RedfishChassis)
			}
			coverage := result.RedfishTemperature
			if (!completed && coverage != nil) || (completed && (result.Objects != 2 || coverage == nil ||
				coverage.SystemsWithCompleteCoverage != tc.complete || coverage.SystemsMeetingMinimums != tc.meets)) {
				t.Fatalf("unexpected thermal coverage: %+v", coverage)
			}
			if tc.requests > 0 && (bmc.logins.Load() != 1 || bmc.logouts.Load() != 1) {
				t.Fatal("the temperature request budget failed to reserve session cleanup")
			}
			body, err := json.Marshal(result)
			if err != nil {
				t.Fatal(err)
			}
			for _, marker := range []string{"private-temperature-probe", fixtureSessionToken, "87.4"} {
				if strings.Contains(string(body), marker) {
					t.Fatalf("temperature report exposed %q", marker)
				}
			}
		})
	}
}

func TestRedfishTemperaturePreflightManifest(t *testing.T) {
	for _, tc := range []struct {
		name              string
		version           int
		vendor            string
		sensors, measured int
		want              bool
	}{
		{name: "owner-bound temperature coverage", version: 3, vendor: provider.Redfish, sensors: 1, measured: 1, want: true},
		{name: "health coverage only", version: 3, vendor: provider.Redfish, sensors: 1, want: true},
		{name: "unbound manifests", version: 2, vendor: provider.Redfish, sensors: 1},
		{name: "other provider", version: 3, vendor: provider.VSphere, sensors: 1},
		{name: "missing minimum", version: 3, vendor: provider.Redfish},
		{name: "count outside sensor limit", version: 3, vendor: provider.Redfish, sensors: provider.MaxBareMetalChassisComponents + 1},
		{name: "measured count exceeds approved sensor count", version: 3, vendor: provider.Redfish, sensors: 1, measured: 2},
		{name: "negative measured count", version: 3, vendor: provider.Redfish, sensors: 1, measured: -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entry := cloudPreflightCase{Name: "rack", Provider: tc.vendor, ExpectedIdentity: "fixture", Region: "rack",
				CredentialRef: "private-ref", Kind: provider.BareMetal, MaxRequests: 12, MinimumObjects: new(1),
				RedfishTemperature: &redfishTemperaturePreflightSpec{MinimumCompleteSystems: 1, MinimumSensorsPerSystem: tc.sensors, MinimumMeasuredPerSystem: tc.measured}}
			if tc.vendor == provider.VSphere {
				entry.Kind = provider.Instance
			}
			manifest := cloudPreflightManifest{Version: tc.version, Cases: []cloudPreflightCase{entry}}
			if tc.version == 3 {
				manifest.Tenant, manifest.Project, manifest.Cases[0].Account = "lab", "compute", "rack"
			}
			_, err := readCloudPreflightManifest(marshalReleasePreflightFixture(t, manifest))
			if (err == nil) != tc.want {
				t.Fatalf("unexpected temperature manifest validation: %v", err)
			}
		})
	}
}
