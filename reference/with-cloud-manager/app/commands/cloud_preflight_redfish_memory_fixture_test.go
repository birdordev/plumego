package commands

import (
	"fmt"
	"net/http"
	"strings"
)

const fixtureRedfishSystemOne = "10101010-2121-4343-8282-545454545454"
const fixtureRedfishSystemTwo = "20202020-3131-4444-8383-656565656565"

func (f *sitePreflightFixture) redfishMemoryProbe() bool {
	return strings.HasPrefix(f.failure, "session memory") || strings.HasPrefix(f.failure, "session processors and memory")
}

func withFixtureMemory(system, path string) string {
	return strings.TrimSuffix(system, "}") + fmt.Sprintf(`,"Memory":{"@odata.id":%q}}`, path+"/Memory")
}

func (f *sitePreflightFixture) serveRedfishMemory(w http.ResponseWriter, r *http.Request) bool {
	const first = "/redfish/v1/Systems/one/Memory"
	const second = "/redfish/v1/Systems/two/Memory"
	var body string
	switch path := r.URL.Path; path {
	case first, second:
		body = fmt.Sprintf(`{"@odata.id":%q,"@odata.type":"#MemoryCollection.MemoryCollection","Members@odata.count":1,"Members":[{"@odata.id":%q}]}`, path, path+"/slot")
	case first + "/slot", second + "/slot":
		health, capacity := "OK", "16384"
		location := `,"MemoryLocation":{"Socket":0,"MemoryController":0,"Channel":0,"Slot":2}`
		if path == second+"/slot" {
			health, capacity = "Warning", "32768"
			switch f.failure {
			case "session memory missing capacity":
				capacity = "null"
			case "session memory missing location":
				location = ""
			case "session memory unknown health":
				health = ""
			}
		}
		body = fmt.Sprintf(`{"@odata.id":%q,"@odata.type":"#Memory.v1_24_0.Memory","Status":{"State":"Enabled","Health":%q},"CapacityMiB":%s%s,"SerialNumber":"private-dimm-serial"}`,
			path, health, capacity, location)
	default:
		return false
	}
	if _, err := fmt.Fprint(w, body); err != nil {
		f.t.Error(err)
	}
	return true
}
