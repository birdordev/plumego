package commands

import (
	"fmt"
	"net/http"
	"strings"

	"with-cloud-manager/internal/provider"
)

const fixtureFirmwareProtocol = "1.15.0"
const fixtureFirmwareBIOSOne = "P79 v1.45 (12/06/2017)"
const fixtureFirmwareBIOSTwo = "P99 v2.20"
const fixtureFirmwareBMCOne = "1.45.455b66-rev4"
const fixtureFirmwareBMCTwo = "2.20.10"
const fixtureFirmwareManagers = "/redfish/v1/Managers"

func fixtureRedfishFirmwareSpec() *redfishFirmwarePreflightSpec {
	return &redfishFirmwarePreflightSpec{Systems: []redfishFirmwareSystemSpec{
		{UUID: fixtureRedfishSystemOne, Firmware: provider.BareMetalFirmware{
			RedfishVersion: fixtureFirmwareProtocol, BIOSVersion: fixtureFirmwareBIOSOne, BMCFirmware: []string{fixtureFirmwareBMCOne},
		}},
		{UUID: fixtureRedfishSystemTwo, Firmware: provider.BareMetalFirmware{
			RedfishVersion: fixtureFirmwareProtocol, BIOSVersion: fixtureFirmwareBIOSTwo, BMCFirmware: []string{fixtureFirmwareBMCTwo},
		}},
	}}
}

func (f *sitePreflightFixture) redfishFirmwareProbe() bool {
	return strings.Contains(f.failure, " firmware")
}

func (f *sitePreflightFixture) withFixtureFirmware(body, system string) string {
	bios, manager := fixtureFirmwareBIOSOne, fixtureFirmwareManagers+"/bmc-one"
	if system == "/redfish/v1/Systems/two" {
		bios, manager = fixtureFirmwareBIOSTwo, fixtureFirmwareManagers+"/bmc-two"
		switch f.failure {
		case "session firmware missing bios":
			bios = ""
		case "session firmware bios drift":
			bios = "P99 v2.21"
		case "session firmware missing bmc":
			manager = ""
		}
	}
	body = strings.TrimSuffix(body, "}") + fmt.Sprintf(`,"BiosVersion":%q}`, bios)
	if manager == "" {
		return body
	}
	link := fmt.Sprintf(`"ManagedBy":[{"@odata.id":%q}]`, manager)
	if strings.Contains(body, `"Links":{`) {
		return strings.Replace(body, `"Links":{`, `"Links":{`+link+",", 1)
	}
	return strings.TrimSuffix(body, "}") + `,"Links":{` + link + "}}"
}

func (f *sitePreflightFixture) serveRedfishFirmware(w http.ResponseWriter, r *http.Request) bool {
	path := r.URL.Path
	var system, version string
	switch path {
	case fixtureFirmwareManagers + "/bmc-one":
		system, version = "/redfish/v1/Systems/one", fixtureFirmwareBMCOne
	case fixtureFirmwareManagers + "/bmc-two":
		system, version = "/redfish/v1/Systems/two", fixtureFirmwareBMCTwo
	default:
		return false
	}
	if _, err := fmt.Fprintf(w, `{"@odata.id":%q,"@odata.type":"#Manager.v1_14_0.Manager","ManagerType":"BMC",
		"FirmwareVersion":%q,"Links":{"ManagerForServers":[{"@odata.id":%q}]}}`, path, version, system); err != nil {
		f.t.Error(err)
	}
	return true
}
