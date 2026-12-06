package commands

import (
	"fmt"
	"net/http"
	"strings"
)

const fixtureRedfishDriveBytes uint64 = 960_000_000_000

func (f *sitePreflightFixture) redfishStorageProbe() bool {
	return strings.HasPrefix(f.failure, "session storage") || strings.HasPrefix(f.failure, "session processors and memory and storage")
}

func withFixtureStorage(system, path string) string {
	return strings.TrimSuffix(system, "}") + fmt.Sprintf(`,"Storage":{"@odata.id":%q}}`, path+"/Storage")
}

func (f *sitePreflightFixture) serveRedfishStorage(w http.ResponseWriter, r *http.Request) bool {
	const first = "/redfish/v1/Systems/one/Storage"
	const second = "/redfish/v1/Systems/two/Storage"
	var body string
	switch path := r.URL.Path; path {
	case first, second:
		body = fmt.Sprintf(`{"@odata.id":%q,"@odata.type":"#StorageCollection.StorageCollection","Members@odata.count":1,"Members":[{"@odata.id":%q}]}`,
			path, path+"/controller")
	case first + "/controller", second + "/controller":
		drives := fmt.Sprintf(`{"@odata.id":%q}`, path+"/Drives/one")
		count := 1
		if path == second+"/controller" {
			drives += fmt.Sprintf(`,{"@odata.id":%q}`, path+"/Drives/two")
			count++
		}
		body = fmt.Sprintf(`{"@odata.id":%q,"@odata.type":"#Storage.v1_12_0.Storage","Drives@odata.count":%d,"Drives":[%s]}`, path, count, drives)
	case first + "/controller/Drives/one", second + "/controller/Drives/one":
		body = fixtureStorageDrive(path, "Enabled", "OK", true)
	case second + "/controller/Drives/two":
		state, health := "Enabled", "Warning"
		switch f.failure {
		case "session storage critical":
			health = "Critical"
		case "session storage unknown health":
			health = ""
		case "session storage absent drive":
			state = "Absent"
		}
		body = fixtureStorageDrive(path, state, health, f.failure != "session storage missing capacity")
	default:
		return false
	}
	if _, err := fmt.Fprint(w, body); err != nil {
		f.t.Error(err)
	}
	return true
}

func fixtureStorageDrive(path, state, health string, capacity bool) string {
	body := fmt.Sprintf(`{"@odata.id":%q,"@odata.type":"#Drive.v1_17_0.Drive","Status":{"State":%q,"Health":%q},
		"SerialNumber":"private-drive-serial"`, path, state, health)
	if capacity {
		body += fmt.Sprintf(`,"CapacityBytes":%d`, fixtureRedfishDriveBytes)
	}
	return body + "}"
}
