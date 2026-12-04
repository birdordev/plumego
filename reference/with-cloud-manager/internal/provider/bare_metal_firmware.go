package provider

import (
	"regexp"
	"slices"
	"strings"
)

const MaxBareMetalManagers = 8

var redfishProtocolVersion = regexp.MustCompile(`^[0-9]{1,4}\.[0-9]{1,4}\.[0-9]{1,4}$`)
var bmcFirmwareVersion = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._+()-]{0,95}$`)
var biosReleaseDate = regexp.MustCompile(`^ \(([0-9]{1,2}/[0-9]{1,2}/[0-9]{4}|[0-9]{4}/[0-9]{1,2}/[0-9]{1,2})\)$`)

type BareMetalFirmware struct {
	RedfishVersion string   `json:"redfish_version,omitempty"`
	BIOSVersion    string   `json:"bios_version,omitempty"`
	BMCFirmware    []string `json:"bmc_firmware_versions,omitempty"`
}

func (f BareMetalFirmware) Valid() bool {
	if (f.RedfishVersion == "" && f.BIOSVersion == "" && len(f.BMCFirmware) == 0) ||
		(f.RedfishVersion != "" && !ValidRedfishProtocolVersion(f.RedfishVersion)) || !validBIOSVersion(f.BIOSVersion) ||
		len(f.BMCFirmware) > MaxBareMetalManagers || !slices.IsSorted(f.BMCFirmware) {
		return false
	}
	for _, version := range f.BMCFirmware {
		if !ValidBMCFirmwareVersion(version) {
			return false
		}
	}
	return true
}

func ValidRedfishProtocolVersion(value string) bool {
	return redfishProtocolVersion.MatchString(value)
}

func ValidBMCFirmwareVersion(value string) bool {
	return bmcFirmwareVersion.MatchString(value)
}

func validBIOSVersion(value string) bool {
	if len(value) > 96 {
		return false
	}
	if value == "" || ValidBMCFirmwareVersion(value) {
		return true
	}
	start := strings.LastIndex(value, " (")
	return start > 0 && ValidBMCFirmwareVersion(value[:start]) && biosReleaseDate.MatchString(value[start:])
}
