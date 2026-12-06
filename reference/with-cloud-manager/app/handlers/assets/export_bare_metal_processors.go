package assets

import (
	"strconv"
	"strings"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/provider"
)

var bareMetalProcessorColumns = [...]string{
	"processor_members", "cpu_installed", "cpu_absent", "processor_other", "processor_unclassified",
	"cpu_healthy", "cpu_warning", "cpu_critical", "cpu_unknown_health", "cpu_fault_sockets",
}

func bareMetalProcessorCSVFields(details *provider.BareMetalDetails) []string {
	var row [len(bareMetalProcessorColumns)]string
	if details == nil || details.Processors == nil {
		return row[:]
	}
	p := details.Processors
	for index, count := range [...]int{p.Members, p.Installed, p.Absent, p.Other, p.Unclassified, p.Healthy, p.Warning, p.Critical, p.UnknownHealth} {
		row[index] = strconv.Itoa(count)
	}
	faults := make([]string, len(p.FaultSockets))
	for index, fault := range p.FaultSockets {
		faults[index] = fault.Health + ":" + fault.Socket
	}
	row[9] = models.SafeCSVCell(strings.Join(faults, " | "))
	return row[:]
}
