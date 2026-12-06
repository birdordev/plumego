package provider

import "cmp"

const MaxBareMetalMemorySlots = 256
const MaxBareMetalMemoryMiB = 1<<53 - 1
const MaxBareMetalMemoryCoordinate = 65535

type BareMetalMemory struct {
	Slots          int                    `json:"slots"`
	Installed      int                    `json:"installed"`
	Absent         int                    `json:"absent"`
	Unclassified   int                    `json:"unclassified"`
	Healthy        int                    `json:"healthy"`
	Warning        int                    `json:"warning"`
	Critical       int                    `json:"critical"`
	UnknownHealth  int                    `json:"unknown_health"`
	InstalledMiB   *uint64                `json:"installed_mib,omitempty"`
	FaultLocations []BareMetalMemoryFault `json:"fault_locations,omitempty"`
}

type BareMetalMemoryLocation struct {
	Socket     int `json:"socket"`
	Controller int `json:"controller"`
	Channel    int `json:"channel"`
	Slot       int `json:"slot"`
}

type BareMetalMemoryFault struct {
	BareMetalMemoryLocation
	Health string `json:"health"`
}

func (l BareMetalMemoryLocation) Valid() bool {
	for _, number := range [...]int{l.Socket, l.Controller, l.Channel, l.Slot} {
		if number < 0 || number > MaxBareMetalMemoryCoordinate {
			return false
		}
	}
	return true
}

func CompareBareMetalMemoryLocations(a, b BareMetalMemoryLocation) int {
	for _, pair := range [...][2]int{{a.Socket, b.Socket}, {a.Controller, b.Controller}, {a.Channel, b.Channel}, {a.Slot, b.Slot}} {
		if order := cmp.Compare(pair[0], pair[1]); order != 0 {
			return order
		}
	}
	return 0
}

func (m BareMetalMemory) valid() bool {
	if m.Slots < 0 || m.Slots > MaxBareMetalMemorySlots || len(m.FaultLocations) > m.Slots {
		return false
	}
	for _, count := range [...]int{m.Installed, m.Absent, m.Unclassified, m.Healthy, m.Warning, m.Critical, m.UnknownHealth} {
		if count < 0 || count > m.Slots {
			return false
		}
	}
	if m.Installed+m.Absent+m.Unclassified != m.Slots || m.Healthy+m.Warning+m.Critical+m.UnknownHealth != m.Installed ||
		(m.InstalledMiB != nil && (m.Unclassified != 0 || *m.InstalledMiB > MaxBareMetalMemoryMiB || (*m.InstalledMiB == 0) != (m.Installed == 0))) {
		return false
	}
	var warning, critical int
	for index, fault := range m.FaultLocations {
		position := fault.BareMetalMemoryLocation
		if !position.Valid() || (index > 0 && CompareBareMetalMemoryLocations(m.FaultLocations[index-1].BareMetalMemoryLocation, position) >= 0) {
			return false
		}
		switch fault.Health {
		case "warning":
			warning++
		case "critical":
			critical++
		default:
			return false
		}
	}
	return warning <= m.Warning && critical <= m.Critical
}
