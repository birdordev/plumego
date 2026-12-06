package commands

import (
	"fmt"
	"net/http"
	"strings"
)

func (f *sitePreflightFixture) redfishNetworkProbe() bool {
	return strings.HasPrefix(f.failure, "session network") || strings.HasPrefix(f.failure, "session processors and memory and storage and network")
}

func withFixtureNetwork(system, path string) string {
	return strings.TrimSuffix(system, "}") + fmt.Sprintf(`,"EthernetInterfaces":{"@odata.id":%q}}`, path+"/EthernetInterfaces")
}

func (f *sitePreflightFixture) serveRedfishNetwork(w http.ResponseWriter, r *http.Request) bool {
	const first = "/redfish/v1/Systems/one/EthernetInterfaces"
	const second = "/redfish/v1/Systems/two/EthernetInterfaces"
	var body string
	switch path := r.URL.Path; path {
	case first, second:
		members := fmt.Sprintf(`{"@odata.id":%q}`, path+"/one")
		count := 1
		if path == second {
			members += fmt.Sprintf(`,{"@odata.id":%q}`, path+"/two")
			count++
		}
		body = fmt.Sprintf(`{"@odata.id":%q,"@odata.type":"#EthernetInterfaceCollection.EthernetInterfaceCollection","Members@odata.count":%d,"Members":[%s]}`,
			path, count, members)
	case first + "/one":
		body = fixtureNetworkInterface(path, "Enabled", "LinkUp", new(1000))
	case second + "/one":
		body = fixtureNetworkInterface(path, "Enabled", "LinkUp", new(10000))
	case second + "/two":
		state, link, speed := "Enabled", "LinkUp", new(1000)
		switch f.failure {
		case "session network link down":
			link = "LinkDown"
		case "session network unknown link":
			link = ""
		case "session network no speed":
			speed = nil
		case "session network disabled":
			state = "Disabled"
		case "session network absent interface":
			state = "Absent"
		}
		body = fixtureNetworkInterface(path, state, link, speed)
	default:
		return false
	}
	if _, err := fmt.Fprint(w, body); err != nil {
		f.t.Error(err)
	}
	return true
}

func fixtureNetworkInterface(path, state, link string, speed *int) string {
	body := fmt.Sprintf(`{"@odata.id":%q,"@odata.type":"#EthernetInterface.v1_12_0.EthernetInterface","Status":{"State":%q},"LinkStatus":%q,
		"MACAddress":"02:30:40:50:60:70","IPv4Addresses":[{"Address":"192.0.2.91"}],"VLAN":{"VLANId":2321}`, path, state, link)
	if speed != nil {
		body += fmt.Sprintf(`,"SpeedMbps":%d`, *speed)
	}
	return body + "}"
}
