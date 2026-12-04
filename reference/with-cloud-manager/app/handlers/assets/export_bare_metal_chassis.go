package assets

import (
	"strconv"

	"with-cloud-manager/internal/provider"
)

var bareMetalChassisColumns = [...]string{
	"chassis_verified", "chassis_unverified",
	"fan_reporting_chassis", "fan_count", "fan_healthy", "fan_warning", "fan_critical", "fan_unknown",
	"power_supply_reporting_chassis", "power_supply_count", "power_supply_healthy", "power_supply_warning", "power_supply_critical", "power_supply_unknown",
}

func bareMetalChassisCSVFields(details *provider.BareMetalDetails) []string {
	var fields [len(bareMetalChassisColumns)]string
	if details == nil || details.ChassisHealth == nil {
		return fields[:]
	}
	chassis := details.ChassisHealth
	fields[0], fields[1] = strconv.Itoa(chassis.VerifiedChassis), strconv.Itoa(chassis.UnverifiedChassis)
	writeChassisComponentCSV(fields[2:8], chassis.Fans)
	writeChassisComponentCSV(fields[8:], chassis.PowerSupplies)
	return fields[:]
}

func writeChassisComponentCSV(fields []string, health *provider.BareMetalComponentHealth) {
	if health == nil {
		return
	}
	counters := [...]int{health.ReportingChassis, health.Count, health.Healthy, health.Warning, health.Critical,
		health.Count - health.Healthy - health.Warning - health.Critical}
	for index, value := range counters {
		fields[index] = strconv.Itoa(value)
	}
}
