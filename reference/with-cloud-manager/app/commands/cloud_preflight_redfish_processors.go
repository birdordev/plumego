package commands

import (
	"cmp"
	"slices"

	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/redfish"
)

type redfishProcessorPreflightSpec struct {
	Systems []redfishProcessorSystemSpec `json:"systems"`
}

type redfishProcessorSystemSpec struct {
	UUID                string `json:"uuid"`
	ExpectedInstalled   int    `json:"expected_installed_cpus"`
	MaximumWarning      int    `json:"maximum_warning_cpus,omitempty"`
	MaximumCritical     int    `json:"maximum_critical_cpus,omitempty"`
	RequireFaultSockets bool   `json:"require_fault_sockets,omitempty"`
}

type redfishProcessorPreflightResult struct {
	Systems []redfishProcessorSystemObservation `json:"systems"`
}

type redfishProcessorSystemObservation struct {
	SystemSHA256 string                       `json:"system_sha256"`
	Processors   *redfishProcessorObservation `json:"processors,omitempty"`
}

type redfishProcessorObservation struct {
	Members       int  `json:"members"`
	Installed     int  `json:"installed"`
	Absent        int  `json:"absent"`
	Other         int  `json:"other"`
	Unclassified  int  `json:"unclassified"`
	Healthy       int  `json:"healthy"`
	Warning       int  `json:"warning"`
	Critical      int  `json:"critical"`
	UnknownHealth int  `json:"unknown_health"`
	LocatedFaults int  `json:"located_faults"`
	SummaryCount  *int `json:"summary_count,omitempty"`
}

func (c cloudPreflightCase) validRedfishProcessorScope(version int) bool {
	spec := c.RedfishProcessors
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
			system.ExpectedInstalled < 1 || system.ExpectedInstalled > provider.MaxBareMetalProcessorMembers ||
			system.MaximumCritical < 0 || system.MaximumCritical > system.ExpectedInstalled ||
			system.MaximumWarning < 0 || system.MaximumWarning > system.ExpectedInstalled {
			return false
		}
		seen[system.UUID] = struct{}{}
	}
	return true
}

type redfishProcessorPreflightCollector struct {
	expected map[string]struct{}
	result   redfishProcessorPreflightResult
}

func newRedfishProcessorPreflightCollector(spec *redfishProcessorPreflightSpec) redfishProcessorPreflightCollector {
	if spec == nil {
		return redfishProcessorPreflightCollector{}
	}
	c := redfishProcessorPreflightCollector{expected: make(map[string]struct{}, len(spec.Systems)),
		result: redfishProcessorPreflightResult{Systems: make([]redfishProcessorSystemObservation, 0, len(spec.Systems))}}
	for _, system := range spec.Systems {
		c.expected[system.UUID] = struct{}{}
	}
	return c
}

func (c *redfishProcessorPreflightCollector) observe(item provider.Object) {
	if _, expected := c.expected[item.ID]; !expected {
		return
	}
	row := redfishProcessorSystemObservation{SystemSHA256: releaseSHA256([]byte(item.ID))}
	if item.Status != "absent" && item.BareMetal != nil && item.BareMetal.Processors != nil {
		p := item.BareMetal.Processors
		row.Processors = &redfishProcessorObservation{Members: p.Members, Installed: p.Installed, Absent: p.Absent, Other: p.Other,
			Unclassified: p.Unclassified, Healthy: p.Healthy, Warning: p.Warning, Critical: p.Critical, UnknownHealth: p.UnknownHealth,
			LocatedFaults: len(p.FaultSockets), SummaryCount: item.BareMetal.ProcessorCount}
	}
	c.result.Systems = append(c.result.Systems, row)
}

func (c *redfishProcessorPreflightCollector) completed() *redfishProcessorPreflightResult {
	if c.expected == nil {
		return nil
	}
	slices.SortFunc(c.result.Systems, func(a, b redfishProcessorSystemObservation) int {
		return cmp.Compare(a.SystemSHA256, b.SystemSHA256)
	})
	return &c.result
}

func redfishProcessorPreflightVerified(spec *redfishProcessorPreflightSpec, result *redfishProcessorPreflightResult, objects int) bool {
	if spec == nil {
		return result == nil
	}
	if result == nil || objects != len(spec.Systems) || len(result.Systems) != objects {
		return false
	}
	expected := make(map[string]redfishProcessorSystemSpec, len(spec.Systems))
	for _, system := range spec.Systems {
		expected[releaseSHA256([]byte(system.UUID))] = system
	}
	for _, row := range result.Systems {
		system, found := expected[row.SystemSHA256]
		if !found || !row.Processors.meets(system) {
			return false
		}
		delete(expected, row.SystemSHA256)
	}
	return len(expected) == 0
}

func (p *redfishProcessorObservation) meets(spec redfishProcessorSystemSpec) bool {
	if p == nil || p.Members < 1 || p.Members > provider.MaxBareMetalProcessorMembers ||
		p.Installed != spec.ExpectedInstalled || p.Unclassified != 0 || p.UnknownHealth != 0 ||
		(p.SummaryCount != nil && *p.SummaryCount != p.Installed) ||
		p.Warning > spec.MaximumWarning || p.Critical > spec.MaximumCritical {
		return false
	}
	for _, count := range [...]int{p.Installed, p.Absent, p.Other, p.Healthy, p.Warning, p.Critical, p.LocatedFaults} {
		if count < 0 || count > p.Members {
			return false
		}
	}
	faults := p.Warning + p.Critical
	return p.Installed+p.Absent+p.Other == p.Members && p.Healthy+faults == p.Installed &&
		p.LocatedFaults <= faults && (!spec.RequireFaultSockets || p.LocatedFaults == faults)
}
