package provider

import "regexp"

const MaxBareMetalProcessorMembers = 256

var processorSocket = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._:/-]{0,63}$`)

type BareMetalProcessors struct {
	Members       int                       `json:"members"`
	Installed     int                       `json:"installed"`
	Absent        int                       `json:"absent"`
	Other         int                       `json:"other"`
	Unclassified  int                       `json:"unclassified"`
	Healthy       int                       `json:"healthy"`
	Warning       int                       `json:"warning"`
	Critical      int                       `json:"critical"`
	UnknownHealth int                       `json:"unknown_health"`
	FaultSockets  []BareMetalProcessorFault `json:"fault_sockets,omitempty"`
}

type BareMetalProcessorFault struct {
	Socket string `json:"socket"`
	Health string `json:"health"`
}

func ValidBareMetalProcessorSocket(value string) bool {
	return processorSocket.MatchString(value)
}

func (p BareMetalProcessors) valid() bool {
	if p.Members < 0 || p.Members > MaxBareMetalProcessorMembers || len(p.FaultSockets) > p.Members {
		return false
	}
	for _, count := range [...]int{p.Installed, p.Absent, p.Other, p.Unclassified, p.Healthy, p.Warning, p.Critical, p.UnknownHealth} {
		if count < 0 || count > p.Members {
			return false
		}
	}
	if p.Installed+p.Absent+p.Other+p.Unclassified != p.Members ||
		p.Healthy+p.Warning+p.Critical+p.UnknownHealth != p.Installed {
		return false
	}
	var warning, critical int
	for index, fault := range p.FaultSockets {
		if !ValidBareMetalProcessorSocket(fault.Socket) ||
			(index > 0 && p.FaultSockets[index-1].Socket >= fault.Socket) {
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
	return warning <= p.Warning && critical <= p.Critical
}
