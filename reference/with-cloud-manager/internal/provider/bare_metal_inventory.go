package provider

import (
	"math"
	"strings"
	"unicode"
	"unicode/utf8"
)

type BareMetalDetails struct {
	Manufacturer          string   `json:"manufacturer,omitempty"`
	Model                 string   `json:"model,omitempty"`
	ProcessorCount        *int     `json:"processor_count,omitempty"`
	CoreCount             *int     `json:"core_count,omitempty"`
	LogicalProcessorCount *int     `json:"logical_processor_count,omitempty"`
	MemoryGiB             *float64 `json:"memory_gib,omitempty"`
	Health                string   `json:"health,omitempty"`
}

func (d BareMetalDetails) Valid() bool {
	for _, text := range []string{d.Manufacturer, d.Model} {
		if len(text) > 256 || !utf8.ValidString(text) || strings.ContainsFunc(text, unicode.IsControl) {
			return false
		}
	}
	for _, count := range []*int{d.ProcessorCount, d.CoreCount, d.LogicalProcessorCount} {
		if count != nil && (*count < 0 || *count > math.MaxInt32) {
			return false
		}
	}
	if d.MemoryGiB != nil && (math.IsNaN(*d.MemoryGiB) || *d.MemoryGiB < 0 || *d.MemoryGiB > 1<<53-1) {
		return false
	}
	switch d.Health {
	case "", "ok", "warning", "critical":
		return d != (BareMetalDetails{})
	default:
		return false
	}
}
