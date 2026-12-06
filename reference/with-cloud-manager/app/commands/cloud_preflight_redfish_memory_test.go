package commands

import (
	"encoding/json"
	"strings"
	"testing"

	"with-cloud-manager/internal/provider"
)

func fixtureRedfishMemorySpec() *redfishMemoryPreflightSpec {
	return &redfishMemoryPreflightSpec{Systems: []redfishMemorySystemSpec{
		{UUID: fixtureRedfishSystemOne, MinimumInstalledModules: 1, MinimumInstalledMiB: 16384},
		{UUID: fixtureRedfishSystemTwo, MinimumInstalledModules: 1, MinimumInstalledMiB: 32768, RequireFaultLocations: true},
	}}
}

func TestAcceptanceRedfishMemoryPreflight(t *testing.T) {
	const unverified = "redfish_memory_coverage_unverified"
	for _, tc := range []struct {
		name, mode, issue string
		budget, requests  int
		edit              func(*redfishMemoryPreflightSpec)
	}{
		{name: "two systems with health coverage", mode: "session memory", budget: 11, requests: 11},
		{name: "unreported modules on second system", mode: "session memory unreported", budget: 11, requests: 9, issue: unverified},
		{name: "missing capacity", mode: "session memory missing capacity", budget: 11, requests: 11, issue: unverified},
		{name: "missing required location", mode: "session memory missing location", budget: 11, requests: 11, issue: unverified},
		{name: "location requirement optional", mode: "session memory missing location", budget: 11, requests: 11,
			edit: func(spec *redfishMemoryPreflightSpec) { spec.Systems[1].RequireFaultLocations = false }},
		{name: "unrecognized module health", mode: "session memory unknown health", budget: 11, requests: 11, issue: unverified},
		{name: "unapproved replacement", mode: "session memory", budget: 11, requests: 11, issue: unverified,
			edit: func(spec *redfishMemoryPreflightSpec) { spec.Systems[1].UUID = fixtureRedfishUUID }},
		{name: "unapproved extra system", mode: "session memory", budget: 11, requests: 11, issue: unverified,
			edit: func(spec *redfishMemoryPreflightSpec) { spec.Systems = spec.Systems[:1] }},
		{name: "insufficient module capacity", mode: "session memory", budget: 11, requests: 11, issue: unverified,
			edit: func(spec *redfishMemoryPreflightSpec) { spec.Systems[0].MinimumInstalledMiB = 32768 }},
		{name: "budget reserves logout", mode: "session memory", budget: 10, requests: 10, issue: "request_budget_exhausted"},
		{name: "inventory disabled", budget: 11, issue: "redfish_memory_inventory_disabled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bmc, entry, path := newSitePreflightFixture(t, provider.Redfish, tc.mode)
			entry.RedfishMemory, entry.MaxRequests = fixtureRedfishMemorySpec(), tc.budget
			if tc.edit != nil {
				tc.edit(entry.RedfishMemory)
			}
			result := checkCloudPreflight(t.Context(), readPreflightProfile(path, entry), entry, nil)
			completed := tc.requests != 0 && tc.issue != "request_budget_exhausted"
			if result.Passed != (tc.issue == "") || result.Issue != tc.issue || result.Completed != completed ||
				result.Requests != tc.requests || int(bmc.requests.Load()) != tc.requests || (result.RedfishMemory != nil) != completed {
				t.Fatalf("unexpected memory evidence: %+v (BMC requests %d)", result, bmc.requests.Load())
			}
			if tc.requests != 0 && (bmc.logins.Load() != 1 || bmc.logouts.Load() != 1) {
				t.Fatal("memory preflight did not reserve session cleanup")
			}
			body, err := json.Marshal(result)
			if err != nil {
				t.Fatal(err)
			}
			for _, private := range []string{fixtureRedfishSystemOne, fixtureRedfishSystemTwo, "private-dimm-serial", "private-node-one", fixtureSessionToken, "/redfish/v1/"} {
				if strings.Contains(string(body), private) {
					t.Fatal("memory report exposed private Redfish metadata")
				}
			}
		})
	}
}

func TestRedfishMemoryPreflightManifest(t *testing.T) {
	for _, tc := range []struct {
		name  string
		edit  func(*cloudPreflightManifest)
		valid bool
	}{
		{name: "approved roster", valid: true},
		{name: "previous version", edit: func(m *cloudPreflightManifest) { m.Version, m.Tenant, m.Project, m.Cases[0].Account = 2, "", "", "" }},
		{name: "duplicate system", edit: func(m *cloudPreflightManifest) { m.Cases[0].RedfishMemory.Systems[1].UUID = fixtureRedfishSystemOne }},
		{name: "unknown identifier", edit: func(m *cloudPreflightManifest) { m.Cases[0].RedfishMemory.Systems[1].UUID = "server2" }},
		{name: "no capacity minimum", edit: func(m *cloudPreflightManifest) { m.Cases[0].RedfishMemory.Systems[1].MinimumInstalledMiB = 0 }},
		{name: "slot minimum is impossible", edit: func(m *cloudPreflightManifest) { m.Cases[0].RedfishMemory.Systems[1].MinimumInstalledModules = 257 }},
		{name: "request ceiling", edit: func(m *cloudPreflightManifest) { m.Cases[0].MaxRequests = 4097 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entry := cloudPreflightCase{Name: "rack", Provider: provider.Redfish, Account: "rack", CredentialRef: "fixture/rack",
				ExpectedIdentity: "redfish:" + fixtureRedfishUUID + ":rack", Region: "rack", Kind: provider.BareMetal,
				MinimumObjects: new(2), MaxRequests: 512, RedfishMemory: fixtureRedfishMemorySpec()}
			manifest := cloudPreflightManifest{Version: 3, Tenant: "lab", Project: "compute", Cases: []cloudPreflightCase{entry}}
			if tc.edit != nil {
				tc.edit(&manifest)
			}
			_, err := readCloudPreflightManifest(marshalReleasePreflightFixture(t, manifest))
			if (err == nil) != tc.valid {
				t.Fatalf("unexpected manifest result: %v", err)
			}
		})
	}
}
