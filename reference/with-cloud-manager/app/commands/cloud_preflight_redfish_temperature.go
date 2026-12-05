package commands

import "with-cloud-manager/internal/provider"

type redfishTemperaturePreflightSpec struct {
	MinimumCompleteSystems   int `json:"minimum_complete_systems"`
	MinimumSensorsPerSystem  int `json:"minimum_sensors_per_system"`
	MinimumMeasuredPerSystem int `json:"minimum_measured_per_system,omitempty"`
}

func (c cloudPreflightCase) validRedfishTemperatureScope(version int) bool {
	spec := c.RedfishTemperature
	return spec == nil || (version == 3 && c.Provider == provider.Redfish && c.Kind == provider.BareMetal &&
		spec.MinimumCompleteSystems > 0 && spec.MinimumCompleteSystems <= provider.MaxPageObjects &&
		spec.MinimumSensorsPerSystem > 0 && spec.MinimumSensorsPerSystem <= provider.MaxBareMetalChassisComponents &&
		spec.MinimumMeasuredPerSystem >= 0 && spec.MinimumMeasuredPerSystem <= spec.MinimumSensorsPerSystem)
}

func (r *redfishChassisPreflightResult) observeTemperature(spec *redfishTemperaturePreflightSpec, item provider.Object) {
	chassis := exclusivePreflightChassis(item)
	if chassis == nil || chassis.TemperatureSensors == nil {
		return
	}
	sensors := chassis.TemperatureSensors
	if sensors.Unclassified != 0 || !completeChassisComponent(&sensors.BareMetalComponentHealth, chassis.VerifiedChassis) {
		return
	}
	r.SystemsWithCompleteCoverage++
	if sensors.Count >= spec.MinimumSensorsPerSystem && sensors.Measured >= spec.MinimumMeasuredPerSystem {
		r.SystemsMeetingMinimums++
	}
}

func redfishTemperaturePreflightVerified(spec *redfishTemperaturePreflightSpec, result *redfishChassisPreflightResult, objects int) bool {
	if spec == nil {
		return result == nil
	}
	return result.meetsMinimum(spec.MinimumCompleteSystems, objects)
}
