package commands

import (
	"cmp"
	"slices"

	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/redfish"
)

type redfishStoragePreflightSpec struct {
	Systems []redfishStorageSystemSpec `json:"systems"`
}

type redfishStorageSystemSpec struct {
	UUID                    string `json:"uuid"`
	ExpectedInstalledDrives int    `json:"expected_installed_drives"`
	MinimumRawCapacityBytes uint64 `json:"minimum_raw_capacity_bytes,string"`
	MaximumWarningDrives    int    `json:"maximum_warning_drives,omitempty"`
	MaximumCriticalDrives   int    `json:"maximum_critical_drives,omitempty"`
}

type redfishStoragePreflightResult struct {
	Systems []redfishStorageSystemObservation `json:"systems"`
}

type redfishStorageSystemObservation struct {
	SystemSHA256 string                     `json:"system_sha256"`
	Storage      *provider.BareMetalStorage `json:"storage,omitempty"`
}

func (c cloudPreflightCase) validRedfishStorageScope(version int) bool {
	spec := c.RedfishStorage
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
			system.ExpectedInstalledDrives < 1 || system.ExpectedInstalledDrives > provider.MaxBareMetalDrives ||
			system.MinimumRawCapacityBytes == 0 || system.MaximumWarningDrives < 0 || system.MaximumCriticalDrives < 0 ||
			system.MaximumWarningDrives > system.ExpectedInstalledDrives || system.MaximumCriticalDrives > system.ExpectedInstalledDrives {
			return false
		}
		seen[system.UUID] = struct{}{}
	}
	return true
}

type redfishStoragePreflightCollector struct {
	expected map[string]struct{}
	result   redfishStoragePreflightResult
}

func newRedfishStoragePreflightCollector(spec *redfishStoragePreflightSpec) redfishStoragePreflightCollector {
	if spec == nil {
		return redfishStoragePreflightCollector{}
	}
	c := redfishStoragePreflightCollector{expected: make(map[string]struct{}, len(spec.Systems)),
		result: redfishStoragePreflightResult{Systems: make([]redfishStorageSystemObservation, 0, len(spec.Systems))}}
	for _, system := range spec.Systems {
		c.expected[system.UUID] = struct{}{}
	}
	return c
}

func (c *redfishStoragePreflightCollector) observe(item provider.Object) {
	if _, expected := c.expected[item.ID]; !expected {
		return
	}
	row := redfishStorageSystemObservation{SystemSHA256: releaseSHA256([]byte(item.ID))}
	if item.Status != "absent" && item.BareMetal != nil {
		row.Storage = item.BareMetal.Storage
	}
	c.result.Systems = append(c.result.Systems, row)
}

func (c *redfishStoragePreflightCollector) completed() *redfishStoragePreflightResult {
	if c.expected == nil {
		return nil
	}
	slices.SortFunc(c.result.Systems, func(a, b redfishStorageSystemObservation) int {
		return cmp.Compare(a.SystemSHA256, b.SystemSHA256)
	})
	return &c.result
}

func redfishStoragePreflightVerified(spec *redfishStoragePreflightSpec, result *redfishStoragePreflightResult, objects int) bool {
	if spec == nil {
		return result == nil
	}
	if result == nil || objects != len(spec.Systems) || len(result.Systems) != objects {
		return false
	}
	expected := make(map[string]redfishStorageSystemSpec, len(spec.Systems))
	for _, system := range spec.Systems {
		expected[releaseSHA256([]byte(system.UUID))] = system
	}
	for _, row := range result.Systems {
		system, found := expected[row.SystemSHA256]
		if !found || !system.meets(row.Storage) {
			return false
		}
		delete(expected, row.SystemSHA256)
	}
	return len(expected) == 0
}

func (p redfishStorageSystemSpec) meets(s *provider.BareMetalStorage) bool {
	if s == nil || s.SubsystemCount < 1 || s.SubsystemCount > provider.MaxBareMetalStorageSubsystems ||
		s.DriveCount != p.ExpectedInstalledDrives || s.RawCapacityBytes == nil || *s.RawCapacityBytes < p.MinimumRawCapacityBytes ||
		s.WarningDrives < 0 || s.WarningDrives > p.MaximumWarningDrives || s.CriticalDrives < 0 || s.CriticalDrives > p.MaximumCriticalDrives ||
		s.HealthyDrives < 0 || s.HealthyDrives > s.DriveCount {
		return false
	}
	return s.HealthyDrives+s.WarningDrives+s.CriticalDrives == s.DriveCount
}
