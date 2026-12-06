package commands

import (
	"cmp"
	"slices"

	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/redfish"
)

type redfishNetworkPreflightSpec struct {
	Systems []redfishNetworkSystemSpec `json:"systems"`
}

type redfishNetworkSystemSpec struct {
	UUID                   string `json:"uuid"`
	ExpectedInterfaces     int    `json:"expected_interfaces"`
	MinimumLinkUp          int    `json:"minimum_link_up"`
	MinimumLinkUpSpeedMbps uint64 `json:"minimum_link_up_speed_mbps,string"`
}

type redfishNetworkPreflightResult struct {
	Systems []redfishNetworkSystemObservation `json:"systems"`
}

type redfishNetworkSystemObservation struct {
	SystemSHA256 string                     `json:"system_sha256"`
	Network      *provider.BareMetalNetwork `json:"network,omitempty"`
}

func (c cloudPreflightCase) validRedfishNetworkScope(version int) bool {
	spec := c.RedfishNetwork
	if spec == nil {
		return true
	}
	if version != 3 || c.Provider != provider.Redfish || c.Kind != provider.BareMetal || len(spec.Systems) == 0 ||
		len(spec.Systems) > provider.MaxPageObjects || c.MinimumObjects == nil || *c.MinimumObjects > len(spec.Systems) {
		return false
	}
	seen := make(map[string]struct{}, len(spec.Systems))
	for _, system := range spec.Systems {
		if _, found := seen[system.UUID]; found || !redfish.ValidUUID(system.UUID) ||
			system.ExpectedInterfaces < 1 || system.ExpectedInterfaces > provider.MaxBareMetalNetworkInterfaces ||
			system.MinimumLinkUp < 1 || system.MinimumLinkUp > system.ExpectedInterfaces || system.MinimumLinkUpSpeedMbps == 0 {
			return false
		}
		seen[system.UUID] = struct{}{}
	}
	return true
}

type redfishNetworkPreflightCollector struct {
	expected map[string]struct{}
	result   redfishNetworkPreflightResult
}

func newRedfishNetworkPreflightCollector(spec *redfishNetworkPreflightSpec) redfishNetworkPreflightCollector {
	if spec == nil {
		return redfishNetworkPreflightCollector{}
	}
	c := redfishNetworkPreflightCollector{expected: make(map[string]struct{}, len(spec.Systems)),
		result: redfishNetworkPreflightResult{Systems: make([]redfishNetworkSystemObservation, 0, len(spec.Systems))}}
	for _, system := range spec.Systems {
		c.expected[system.UUID] = struct{}{}
	}
	return c
}

func (c *redfishNetworkPreflightCollector) observe(item provider.Object) {
	if _, expected := c.expected[item.ID]; !expected {
		return
	}
	row := redfishNetworkSystemObservation{SystemSHA256: releaseSHA256([]byte(item.ID))}
	if item.Status != "absent" && item.BareMetal != nil {
		row.Network = item.BareMetal.Network
	}
	c.result.Systems = append(c.result.Systems, row)
}

func (c *redfishNetworkPreflightCollector) completed() *redfishNetworkPreflightResult {
	if c.expected == nil {
		return nil
	}
	slices.SortFunc(c.result.Systems, func(a, b redfishNetworkSystemObservation) int {
		return cmp.Compare(a.SystemSHA256, b.SystemSHA256)
	})
	return &c.result
}

func redfishNetworkPreflightVerified(spec *redfishNetworkPreflightSpec, result *redfishNetworkPreflightResult, objects int) bool {
	if spec == nil {
		return result == nil
	}
	if result == nil || objects != len(spec.Systems) || len(result.Systems) != objects {
		return false
	}
	expected := make(map[string]redfishNetworkSystemSpec, len(spec.Systems))
	for _, system := range spec.Systems {
		expected[releaseSHA256([]byte(system.UUID))] = system
	}
	for _, row := range result.Systems {
		system, found := expected[row.SystemSHA256]
		if !found || !system.meets(row.Network) {
			return false
		}
		delete(expected, row.SystemSHA256)
	}
	return len(expected) == 0
}

func (p redfishNetworkSystemSpec) meets(n *provider.BareMetalNetwork) bool {
	return n != nil && n.Valid() && n.InterfaceCount == p.ExpectedInterfaces && n.Unknown == 0 &&
		n.LinkUp >= p.MinimumLinkUp && n.LinkUpSpeedMbps != nil && *n.LinkUpSpeedMbps >= p.MinimumLinkUpSpeedMbps
}
