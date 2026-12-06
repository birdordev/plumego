package provider

import (
	"math"
	"strings"
	"unicode"
	"unicode/utf8"
)

type BareMetalDetails struct {
	Manufacturer          string                  `json:"manufacturer,omitempty"`
	Model                 string                  `json:"model,omitempty"`
	ProcessorCount        *int                    `json:"processor_count,omitempty"`
	CoreCount             *int                    `json:"core_count,omitempty"`
	LogicalProcessorCount *int                    `json:"logical_processor_count,omitempty"`
	Processors            *BareMetalProcessors    `json:"processors,omitempty"`
	MemoryGiB             *float64                `json:"memory_gib,omitempty"`
	Memory                *BareMetalMemory        `json:"memory,omitempty"`
	Health                string                  `json:"health,omitempty"`
	Storage               *BareMetalStorage       `json:"storage,omitempty"`
	Network               *BareMetalNetwork       `json:"network,omitempty"`
	Firmware              *BareMetalFirmware      `json:"firmware,omitempty"`
	ChassisHealth         *BareMetalChassisHealth `json:"chassis_health,omitempty"`
}

const MaxBareMetalStorageSubsystems = 64
const MaxBareMetalDrives = 4096

type BareMetalStorage struct {
	SubsystemCount   int     `json:"subsystem_count"`
	DriveCount       int     `json:"drive_count"`
	HealthyDrives    int     `json:"healthy_drives"`
	WarningDrives    int     `json:"warning_drives"`
	CriticalDrives   int     `json:"critical_drives"`
	RawCapacityBytes *uint64 `json:"raw_capacity_bytes,omitempty,string"`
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
	if (d.Processors != nil && !d.Processors.valid()) || (d.Memory != nil && !d.Memory.valid()) ||
		(d.Storage != nil && !d.Storage.valid()) || (d.Network != nil && !d.Network.valid()) ||
		(d.Firmware != nil && !d.Firmware.Valid()) || (d.ChassisHealth != nil && !d.ChassisHealth.valid()) {
		return false
	}
	switch d.Health {
	case "", "ok", "warning", "critical":
		return d != (BareMetalDetails{})
	default:
		return false
	}
}

func (s BareMetalStorage) valid() bool {
	if s.SubsystemCount < 0 || s.SubsystemCount > MaxBareMetalStorageSubsystems ||
		s.DriveCount < 0 || s.DriveCount > MaxBareMetalDrives || (s.SubsystemCount == 0 && s.DriveCount != 0) {
		return false
	}
	for _, count := range [...]int{s.HealthyDrives, s.WarningDrives, s.CriticalDrives} {
		if count < 0 || count > s.DriveCount {
			return false
		}
	}
	return s.HealthyDrives+s.WarningDrives+s.CriticalDrives <= s.DriveCount &&
		(s.DriveCount != 0 || s.RawCapacityBytes == nil || *s.RawCapacityBytes == 0)
}
