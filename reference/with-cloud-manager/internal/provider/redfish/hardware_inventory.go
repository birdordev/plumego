package redfish

import (
	"encoding/json"
	"strings"

	"with-cloud-manager/internal/provider"
)

type systemHardware struct {
	Manufacturer json.RawMessage `json:"Manufacturer"`
	Model        json.RawMessage `json:"Model"`
	Processors   json.RawMessage `json:"ProcessorSummary"`
	Memory       json.RawMessage `json:"MemorySummary"`
}

func (s system) hardwareSummary() (*provider.BareMetalDetails, error) {
	var details provider.BareMetalDetails
	var processors struct {
		Count                 *int
		CoreCount             *int
		LogicalProcessorCount *int
	}
	var memory struct{ TotalSystemMemoryGiB *float64 }
	var health, rollup string
	for _, field := range []struct {
		data   json.RawMessage
		target any
	}{
		{s.Manufacturer, &details.Manufacturer}, {s.Model, &details.Model},
		{s.Processors, &processors}, {s.Memory, &memory},
		{s.Status.HealthRollup, &rollup}, {s.Status.Health, &health},
	} {
		if len(field.data) != 0 && json.Unmarshal(field.data, field.target) != nil {
			return nil, invalidResponse()
		}
	}
	details.Manufacturer = strings.TrimSpace(details.Manufacturer)
	details.Model = strings.TrimSpace(details.Model)
	details.ProcessorCount, details.CoreCount = processors.Count, processors.CoreCount
	details.LogicalProcessorCount, details.MemoryGiB = processors.LogicalProcessorCount, memory.TotalSystemMemoryGiB
	details.Health = hardwareHealth(rollup, health)
	if details == (provider.BareMetalDetails{}) {
		return nil, nil
	}
	return &details, nil
}

func hardwareHealth(rollup, local string) string {
	if rollup == "" {
		rollup = local
	}
	switch rollup {
	case "OK", "Warning", "Critical":
		return strings.ToLower(rollup)
	default:
		return ""
	}
}
