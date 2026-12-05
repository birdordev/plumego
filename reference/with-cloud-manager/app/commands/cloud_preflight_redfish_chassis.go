package commands

import "with-cloud-manager/internal/provider"

type redfishChassisPreflightSpec struct {
	MinimumCompleteSystems        int `json:"minimum_complete_systems"`
	MinimumFansPerSystem          int `json:"minimum_fans_per_system"`
	MinimumPowerSuppliesPerSystem int `json:"minimum_power_supplies_per_system"`
}

type redfishChassisPreflightResult struct {
	SystemsWithCompleteCoverage int `json:"systems_with_complete_coverage"`
	SystemsMeetingMinimums      int `json:"systems_meeting_minimums"`
}

func (c cloudPreflightCase) validRedfishChassisScope(version int) bool {
	spec := c.RedfishChassis
	return spec == nil || (version == 3 && c.Provider == provider.Redfish && c.Kind == provider.BareMetal &&
		spec.MinimumCompleteSystems > 0 && spec.MinimumCompleteSystems <= provider.MaxPageObjects &&
		spec.MinimumFansPerSystem > 0 && spec.MinimumFansPerSystem <= provider.MaxBareMetalChassisComponents &&
		spec.MinimumPowerSuppliesPerSystem > 0 && spec.MinimumPowerSuppliesPerSystem <= provider.MaxBareMetalChassisComponents)
}

func (r *redfishChassisPreflightResult) observe(spec *redfishChassisPreflightSpec, item provider.Object) {
	chassis := exclusivePreflightChassis(item)
	if chassis == nil ||
		!completeChassisComponent(chassis.Fans, chassis.VerifiedChassis) ||
		!completeChassisComponent(chassis.PowerSupplies, chassis.VerifiedChassis) {
		return
	}
	r.SystemsWithCompleteCoverage++
	if chassis.Fans.Count >= spec.MinimumFansPerSystem && chassis.PowerSupplies.Count >= spec.MinimumPowerSuppliesPerSystem {
		r.SystemsMeetingMinimums++
	}
}

func exclusivePreflightChassis(item provider.Object) *provider.BareMetalChassisHealth {
	if item.BareMetal == nil || item.Status == "absent" {
		return nil
	}
	chassis := item.BareMetal.ChassisHealth
	if chassis == nil || chassis.VerifiedChassis == 0 || chassis.UnverifiedChassis != 0 {
		return nil
	}
	return chassis
}

func completeChassisComponent(component *provider.BareMetalComponentHealth, verifiedChassis int) bool {
	return component != nil && component.ReportingChassis == verifiedChassis &&
		component.Healthy+component.Warning+component.Critical == component.Count
}

func redfishChassisPreflightVerified(spec *redfishChassisPreflightSpec, result *redfishChassisPreflightResult, objects int) bool {
	if spec == nil {
		return result == nil
	}
	return result.meetsMinimum(spec.MinimumCompleteSystems, objects)
}

func (r *redfishChassisPreflightResult) meetsMinimum(minimum, objects int) bool {
	return r != nil && r.SystemsMeetingMinimums >= minimum &&
		r.SystemsMeetingMinimums <= r.SystemsWithCompleteCoverage &&
		r.SystemsWithCompleteCoverage <= objects && objects <= provider.MaxPageObjects
}
