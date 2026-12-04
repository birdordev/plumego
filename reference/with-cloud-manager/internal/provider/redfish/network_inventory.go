package redfish

import (
	"context"
	"encoding/json"
	"math"
	"net/url"
	"strings"

	"with-cloud-manager/internal/provider"
)

type ethernetInterface struct {
	inventoryResource
	Enabled    *bool   `json:"InterfaceEnabled"`
	LinkStatus string  `json:"LinkStatus"`
	SpeedMbps  *uint64 `json:"SpeedMbps"`
	Status     struct {
		State string `json:"State"`
	} `json:"Status"`
}

func (c *Client) discoverNetwork(ctx context.Context, systemPath *url.URL, advertised json.RawMessage) (*provider.BareMetalNetwork, error) {
	if len(advertised) == 0 || string(advertised) == "null" {
		return nil, nil
	}
	var ref link
	if json.Unmarshal(advertised, &ref) != nil {
		return nil, invalidResponse()
	}
	root, err := c.sameOriginLink(ref.ID)
	if err != nil || root.RawQuery != "" || strings.TrimSuffix(root.Path, "/") != strings.TrimSuffix(systemPath.Path, "/")+"/EthernetInterfaces" {
		return nil, invalidResponse()
	}
	members, err := c.inventoryMembers(ctx, root, "EthernetInterfaceCollection", provider.MaxBareMetalNetworkInterfaces)
	if err != nil {
		return nil, err
	}
	summary := &provider.BareMetalNetwork{}
	var speed uint64
	completeSpeed := true
	for _, target := range members {
		var iface ethernetInterface
		if err := c.get(ctx, target, &iface); err != nil {
			return nil, err
		}
		if !c.inventoryResourceMatches(iface.inventoryResource, target, "EthernetInterface") {
			return nil, invalidResponse()
		}
		if iface.Status.State == "Absent" {
			continue
		}
		summary.InterfaceCount++
		switch {
		case iface.Status.State == "Disabled" || (iface.Enabled != nil && !*iface.Enabled):
			summary.Disabled++
		case iface.LinkStatus == "LinkUp":
			summary.LinkUp++
			if iface.SpeedMbps == nil || *iface.SpeedMbps == 0 {
				completeSpeed = false
			} else if speed > math.MaxUint64-*iface.SpeedMbps {
				return nil, invalidResponse()
			} else {
				speed += *iface.SpeedMbps
			}
		case iface.LinkStatus == "LinkDown":
			summary.LinkDown++
		case iface.LinkStatus == "NoLink":
			summary.NoLink++
		default:
			summary.Unknown++
		}
	}
	if completeSpeed {
		summary.LinkUpSpeedMbps = &speed
	}
	return summary, nil
}
