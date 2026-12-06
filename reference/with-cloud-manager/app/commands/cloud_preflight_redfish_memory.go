package commands

import (
	"cmp"
	"slices"

	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/redfish"
)

type redfishMemoryPreflightSpec struct {
	Systems []redfishMemorySystemSpec `json:"systems"`
}

type redfishMemorySystemSpec struct {
	UUID                    string `json:"uuid"`
	MinimumInstalledModules int    `json:"minimum_installed_modules"`
	MinimumInstalledMiB     uint64 `json:"minimum_installed_mib"`
	RequireFaultLocations   bool   `json:"require_fault_locations,omitempty"`
}

type redfishMemoryPreflightResult struct {
	Systems []redfishMemorySystemObservation `json:"systems"`
}

type redfishMemorySystemObservation struct {
	SystemSHA256 string                          `json:"system_sha256"`
	Memory       *redfishMemoryModuleObservation `json:"memory,omitempty"`
}

type redfishMemoryModuleObservation struct {
	Slots         int     `json:"slots"`
	Installed     int     `json:"installed"`
	Absent        int     `json:"absent"`
	Healthy       int     `json:"healthy"`
	Warning       int     `json:"warning"`
	Critical      int     `json:"critical"`
	LocatedFaults int     `json:"located_faults"`
	InstalledMiB  *uint64 `json:"installed_mib,omitempty"`
}

func (c cloudPreflightCase) validRedfishMemoryScope(version int) bool {
	spec := c.RedfishMemory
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
			system.MinimumInstalledModules < 1 || system.MinimumInstalledModules > provider.MaxBareMetalMemorySlots ||
			system.MinimumInstalledMiB < uint64(system.MinimumInstalledModules) || system.MinimumInstalledMiB > provider.MaxBareMetalMemoryMiB {
			return false
		}
		seen[system.UUID] = struct{}{}
	}
	return true
}

type redfishMemoryPreflightCollector struct {
	expected map[string]struct{}
	result   redfishMemoryPreflightResult
}

func newRedfishMemoryPreflightCollector(spec *redfishMemoryPreflightSpec) redfishMemoryPreflightCollector {
	if spec == nil {
		return redfishMemoryPreflightCollector{}
	}
	c := redfishMemoryPreflightCollector{expected: make(map[string]struct{}, len(spec.Systems)),
		result: redfishMemoryPreflightResult{Systems: make([]redfishMemorySystemObservation, 0, len(spec.Systems))}}
	for _, system := range spec.Systems {
		c.expected[system.UUID] = struct{}{}
	}
	return c
}

func (c *redfishMemoryPreflightCollector) observe(item provider.Object) {
	if _, expected := c.expected[item.ID]; !expected {
		return
	}
	row := redfishMemorySystemObservation{SystemSHA256: releaseSHA256([]byte(item.ID))}
	if item.Status != "absent" && item.BareMetal != nil && item.BareMetal.Memory != nil {
		m := item.BareMetal.Memory
		row.Memory = &redfishMemoryModuleObservation{Slots: m.Slots, Installed: m.Installed, Absent: m.Absent, Healthy: m.Healthy,
			Warning: m.Warning, Critical: m.Critical, LocatedFaults: len(m.FaultLocations), InstalledMiB: m.InstalledMiB}
	}
	c.result.Systems = append(c.result.Systems, row)
}

func (c *redfishMemoryPreflightCollector) completed() *redfishMemoryPreflightResult {
	if c.expected == nil {
		return nil
	}
	slices.SortFunc(c.result.Systems, func(a, b redfishMemorySystemObservation) int { return cmp.Compare(a.SystemSHA256, b.SystemSHA256) })
	return &c.result
}

func redfishMemoryPreflightVerified(spec *redfishMemoryPreflightSpec, result *redfishMemoryPreflightResult, objects int) bool {
	if spec == nil {
		return result == nil
	}
	if result == nil || objects != len(spec.Systems) || len(result.Systems) != objects {
		return false
	}
	expected := make(map[string]redfishMemorySystemSpec, len(spec.Systems))
	for _, system := range spec.Systems {
		expected[releaseSHA256([]byte(system.UUID))] = system
	}
	for _, row := range result.Systems {
		system, found := expected[row.SystemSHA256]
		if !found || !row.Memory.meets(system) {
			return false
		}
		delete(expected, row.SystemSHA256)
	}
	return len(expected) == 0
}

func (m *redfishMemoryModuleObservation) meets(spec redfishMemorySystemSpec) bool {
	if m == nil || m.Slots < 1 || m.Slots > provider.MaxBareMetalMemorySlots || m.Installed < spec.MinimumInstalledModules ||
		m.InstalledMiB == nil || *m.InstalledMiB < spec.MinimumInstalledMiB || *m.InstalledMiB > provider.MaxBareMetalMemoryMiB {
		return false
	}
	for _, count := range [...]int{m.Installed, m.Absent, m.Healthy, m.Warning, m.Critical, m.LocatedFaults} {
		if count < 0 || count > m.Slots {
			return false
		}
	}
	faults := m.Warning + m.Critical
	return *m.InstalledMiB >= uint64(m.Installed) && m.Installed+m.Absent == m.Slots &&
		m.Healthy+faults == m.Installed && m.LocatedFaults <= faults &&
		(!spec.RequireFaultLocations || m.LocatedFaults == faults)
}
