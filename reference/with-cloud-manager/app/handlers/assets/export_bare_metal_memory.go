package assets

import (
	"fmt"
	"strconv"
	"strings"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/provider"
)

var bareMetalMemoryColumns = [...]string{
	"memory_slots", "memory_installed", "memory_absent", "memory_unclassified", "memory_healthy", "memory_warning",
	"memory_critical", "memory_unknown_health", "memory_installed_mib", "memory_fault_locations",
}

func bareMetalMemoryCSVFields(details *provider.BareMetalDetails) []string {
	var row [len(bareMetalMemoryColumns)]string
	if details == nil || details.Memory == nil {
		return row[:]
	}
	m := details.Memory
	for index, count := range [...]int{m.Slots, m.Installed, m.Absent, m.Unclassified, m.Healthy, m.Warning, m.Critical, m.UnknownHealth} {
		row[index] = strconv.Itoa(count)
	}
	if m.InstalledMiB != nil {
		row[8] = strconv.FormatUint(*m.InstalledMiB, 10)
	}
	labels := make([]string, len(m.FaultLocations))
	for index, fault := range m.FaultLocations {
		labels[index] = fmt.Sprintf("%s:%d/%d/%d/%d", fault.Health, fault.Socket, fault.Controller, fault.Channel, fault.Slot)
	}
	row[9] = models.SafeCSVCell(strings.Join(labels, " "))
	return row[:]
}
