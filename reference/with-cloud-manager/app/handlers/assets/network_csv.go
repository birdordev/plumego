package assets

import (
	"strconv"

	"with-cloud-manager/internal/provider"
)

var bareMetalNetworkColumns = [...]string{"network_interface_count", "network_link_up", "network_link_down",
	"network_no_link", "network_disabled", "network_unknown", "network_link_up_speed_mbps"}

func bareMetalNetworkCSVFields(details *provider.BareMetalDetails) []string {
	if details == nil || details.Network == nil {
		return make([]string, len(bareMetalNetworkColumns))
	}
	network := details.Network
	speed := ""
	if network.LinkUpSpeedMbps != nil {
		speed = strconv.FormatUint(*network.LinkUpSpeedMbps, 10)
	}
	return []string{strconv.Itoa(network.InterfaceCount), strconv.Itoa(network.LinkUp), strconv.Itoa(network.LinkDown),
		strconv.Itoa(network.NoLink), strconv.Itoa(network.Disabled), strconv.Itoa(network.Unknown), speed}
}
