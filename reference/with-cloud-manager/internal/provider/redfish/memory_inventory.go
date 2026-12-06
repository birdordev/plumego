package redfish

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"

	"with-cloud-manager/internal/provider"
)

type memoryModule struct {
	inventoryResource
	CapacityMiB *uint64 `json:"CapacityMiB"`
	Status      struct {
		State        string `json:"State"`
		Health       string `json:"Health"`
		HealthRollup string `json:"HealthRollup"`
	} `json:"Status"`
	Location struct {
		Socket     *int `json:"Socket"`
		Controller *int `json:"MemoryController"`
		Channel    *int `json:"Channel"`
		Slot       *int `json:"Slot"`
	} `json:"MemoryLocation"`
}

func (m memoryModule) position() *provider.BareMetalMemoryLocation {
	l := m.Location
	if l.Socket == nil || l.Controller == nil || l.Channel == nil || l.Slot == nil {
		return nil
	}
	return &provider.BareMetalMemoryLocation{Socket: *l.Socket, Controller: *l.Controller, Channel: *l.Channel, Slot: *l.Slot}
}

func (c *Client) discoverMemory(ctx context.Context, parent *url.URL, advertised json.RawMessage) (*provider.BareMetalMemory, error) {
	root, err := c.inventoryChildResource(parent, advertised, "Memory")
	if err != nil || root == nil {
		return nil, err
	}
	members, err := c.inventoryMembers(ctx, root, "MemoryCollection", provider.MaxBareMetalMemorySlots)
	if err != nil {
		return nil, err
	}
	summary := &provider.BareMetalMemory{Slots: len(members)}
	positions := make(map[provider.BareMetalMemoryLocation]struct{}, len(members))
	var capacity uint64
	capacityComplete := true
	for _, target := range members {
		var module memoryModule
		if err := c.get(ctx, target, &module); err != nil {
			return nil, err
		}
		if !c.inventoryResourceMatches(module.inventoryResource, target, "Memory") {
			return nil, invalidResponse()
		}
		position := module.position()
		if position != nil {
			if _, found := positions[*position]; found || !position.Valid() {
				return nil, invalidResponse()
			}
			positions[*position] = struct{}{}
		}
		switch module.Status.State {
		case "Absent":
			summary.Absent++
		case "Enabled", "Disabled", "StandbyOffline", "StandbySpare", "InTest", "Starting", "UnavailableOffline", "Deferring", "Quiesced", "Updating", "Qualified", "Degraded":
			summarizeInstalledMemory(summary, module, position)
			if module.CapacityMiB == nil || *module.CapacityMiB == 0 {
				capacityComplete = false
			} else if *module.CapacityMiB > provider.MaxBareMetalMemoryMiB-capacity {
				return nil, invalidResponse()
			} else {
				capacity += *module.CapacityMiB
			}
		default:
			summary.Unclassified++
			capacityComplete = false
		}
	}
	if capacityComplete {
		summary.InstalledMiB = &capacity
	}
	slices.SortFunc(summary.FaultLocations, func(a, b provider.BareMetalMemoryFault) int {
		return provider.CompareBareMetalMemoryLocations(a.BareMetalMemoryLocation, b.BareMetalMemoryLocation)
	})
	return summary, nil
}

func summarizeInstalledMemory(summary *provider.BareMetalMemory, module memoryModule, position *provider.BareMetalMemoryLocation) {
	summary.Installed++
	health := hardwareHealth(module.Status.Health, module.Status.HealthRollup)
	switch health {
	case "ok":
		summary.Healthy++
	case "warning":
		summary.Warning++
	case "critical":
		summary.Critical++
	default:
		summary.UnknownHealth++
	}
	if (health == "warning" || health == "critical") && position != nil {
		summary.FaultLocations = append(summary.FaultLocations, provider.BareMetalMemoryFault{BareMetalMemoryLocation: *position, Health: health})
	}
}
