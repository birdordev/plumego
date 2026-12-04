package redfish

import (
	"context"
	"encoding/json"
	"maps"
	"net/url"
	"slices"
	"strings"

	"with-cloud-manager/internal/provider"
)

type inventoryChassis struct {
	inventoryResource
	Thermal          json.RawMessage `json:"Thermal"`
	ThermalSubsystem json.RawMessage `json:"ThermalSubsystem"`
	Sensors          json.RawMessage `json:"Sensors"`
	Power            json.RawMessage `json:"Power"`
	PowerSubsystem   json.RawMessage `json:"PowerSubsystem"`
	Links            struct {
		ComputerSystems []link `json:"ComputerSystems"`
	} `json:"Links"`
}

func (c *Client) discoverChassisHealth(ctx context.Context, systemPath *url.URL, machine system) (*provider.BareMetalChassisHealth, error) {
	references, err := c.linkedSystemChassis(machine.Links.Chassis)
	if err != nil || len(references) > provider.MaxBareMetalChassis {
		return nil, invalidResponse()
	}
	if len(references) == 0 {
		return nil, nil
	}
	summary := &provider.BareMetalChassisHealth{}
	var fans, supplies chassisComponentCounter
	var temperatures chassisTemperatureCounter
	for _, key := range slices.Sorted(maps.Keys(references)) {
		chassisPath := references[key]
		var chassis inventoryChassis
		if err := c.get(ctx, chassisPath, &chassis); err != nil {
			return nil, err
		}
		if !c.inventoryResourceMatches(chassis.inventoryResource, chassisPath, "Chassis") {
			return nil, invalidResponse()
		}
		verified, err := c.chassisExclusivelyContains(chassis.Links.ComputerSystems, systemPath)
		if err != nil {
			return nil, err
		}
		if !verified {
			summary.UnverifiedChassis++
			continue
		}
		summary.VerifiedChassis++
		if err := c.readChassisThermal(ctx, chassisPath, chassis, &fans, &temperatures); err != nil {
			return nil, err
		}
		if c.config.InventoryChassisHealth {
			if err := c.readChassisComponents(ctx, chassisPath, chassis.PowerSubsystem, chassis.Power, "Power", "PowerSupply", "PowerSupplies", &supplies); err != nil {
				return nil, err
			}
		}
	}
	summary.Fans, summary.PowerSupplies = fans.summary, supplies.summary
	summary.TemperatureSensors = temperatures.summary
	return summary, nil
}

func (c *Client) chassisExclusivelyContains(systems []link, system *url.URL) (bool, error) {
	if len(systems) > provider.MaxPageObjects {
		return false, invalidResponse()
	}
	current := strings.TrimSuffix(system.Path, "/")
	collection := strings.TrimSuffix(c.systems, "/")
	seen := make(map[string]bool, len(systems))
	for _, entry := range systems {
		path, err := c.sameOriginLink(entry.ID)
		if err != nil || path.RawQuery != "" || !inventoryChild(path.Path, collection) {
			return false, invalidResponse()
		}
		key := strings.TrimSuffix(path.Path, "/")
		if seen[key] {
			return false, invalidResponse()
		}
		seen[key] = true
	}
	return len(seen) == 1 && seen[current], nil
}
