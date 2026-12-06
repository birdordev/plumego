package commands

import (
	"cmp"
	"slices"
	"strings"

	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/redfish"
)

type redfishFirmwarePreflightSpec struct {
	Systems []redfishFirmwareSystemSpec `json:"systems"`
}

type redfishFirmwareSystemSpec struct {
	UUID     string                     `json:"uuid"`
	Firmware provider.BareMetalFirmware `json:"firmware"`
}

type redfishFirmwarePreflightResult struct {
	Systems []redfishFirmwareSystemObservation `json:"systems"`
}

type redfishFirmwareSystemObservation struct {
	SystemSHA256   string `json:"system_sha256"`
	FirmwareSHA256 string `json:"firmware_sha256,omitempty"`
}

func (c cloudPreflightCase) validRedfishFirmwareScope(version int) bool {
	spec := c.RedfishFirmware
	if spec == nil {
		return true
	}
	if version != 3 || c.Provider != provider.Redfish || c.Kind != provider.BareMetal || len(spec.Systems) == 0 ||
		len(spec.Systems) > provider.MaxPageObjects || c.MinimumObjects == nil || *c.MinimumObjects > len(spec.Systems) {
		return false
	}
	seen := make(map[string]struct{}, len(spec.Systems))
	for _, system := range spec.Systems {
		if _, duplicate := seen[system.UUID]; duplicate || !redfish.ValidUUID(system.UUID) || !redfishFirmwareComplete(&system.Firmware) {
			return false
		}
		seen[system.UUID] = struct{}{}
	}
	return true
}

type redfishFirmwarePreflightCollector struct {
	expected map[string]struct{}
	result   redfishFirmwarePreflightResult
}

func newRedfishFirmwarePreflightCollector(spec *redfishFirmwarePreflightSpec) redfishFirmwarePreflightCollector {
	if spec == nil {
		return redfishFirmwarePreflightCollector{}
	}
	collector := redfishFirmwarePreflightCollector{expected: make(map[string]struct{}, len(spec.Systems)),
		result: redfishFirmwarePreflightResult{Systems: make([]redfishFirmwareSystemObservation, 0, len(spec.Systems))}}
	for _, system := range spec.Systems {
		collector.expected[system.UUID] = struct{}{}
	}
	return collector
}

func (c *redfishFirmwarePreflightCollector) observe(item provider.Object) {
	if _, expected := c.expected[item.ID]; !expected {
		return
	}
	row := redfishFirmwareSystemObservation{SystemSHA256: releaseSHA256([]byte(item.ID))}
	if item.Status != "absent" && item.BareMetal != nil && redfishFirmwareComplete(item.BareMetal.Firmware) {
		row.FirmwareSHA256 = redfishFirmwareDigest(*item.BareMetal.Firmware)
	}
	c.result.Systems = append(c.result.Systems, row)
}

func (c *redfishFirmwarePreflightCollector) completed() *redfishFirmwarePreflightResult {
	if c.expected == nil {
		return nil
	}
	slices.SortFunc(c.result.Systems, func(a, b redfishFirmwareSystemObservation) int {
		return cmp.Compare(a.SystemSHA256, b.SystemSHA256)
	})
	return &c.result
}

func redfishFirmwarePreflightVerified(spec *redfishFirmwarePreflightSpec, result *redfishFirmwarePreflightResult, objects int) bool {
	if spec == nil {
		return result == nil
	}
	if result == nil || objects != len(spec.Systems) || len(result.Systems) != objects {
		return false
	}
	expected := make(map[string]string, len(spec.Systems))
	for _, system := range spec.Systems {
		expected[releaseSHA256([]byte(system.UUID))] = redfishFirmwareDigest(system.Firmware)
	}
	for _, row := range result.Systems {
		digest, found := expected[row.SystemSHA256]
		if !found || digest != row.FirmwareSHA256 {
			return false
		}
		delete(expected, row.SystemSHA256)
	}
	return len(expected) == 0
}

func redfishFirmwareComplete(f *provider.BareMetalFirmware) bool {
	return f != nil && f.RedfishVersion != "" && f.BIOSVersion != "" && len(f.BMCFirmware) != 0 && f.Valid()
}

func redfishFirmwareDigest(f provider.BareMetalFirmware) string {
	// 版本格式禁止 NUL，因此分隔符能明确区分各字段及 BMC 条目。
	versions := slices.Concat([]string{f.RedfishVersion, f.BIOSVersion}, f.BMCFirmware)
	return releaseSHA256([]byte(strings.Join(versions, "\x00")))
}
