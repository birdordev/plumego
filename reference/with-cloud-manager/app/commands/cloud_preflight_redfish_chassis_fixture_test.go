package commands

import (
	"encoding/json"
	"net/http"
	"strings"
)

const (
	fixtureRack              = "/redfish/v1/Chassis/private-rack"
	fixtureSharedRack        = "/redfish/v1/Chassis/private-shared-rack"
	fixturePowerSerial       = "private-power-serial"
	fixtureTemperatures      = fixtureRack + "/Sensors"
	fixtureTemperatureSensor = fixtureTemperatures + "/private-temperature-probe"
)

func (f *sitePreflightFixture) redfishChassisProbe() bool {
	return strings.HasPrefix(f.failure, "session chassis")
}

func (f *sitePreflightFixture) redfishTemperatureProbe() bool {
	return strings.HasPrefix(f.failure, "session chassis temperature")
}

func withFixtureChassis(body, chassis string) string {
	return strings.TrimSuffix(body, "}") + `,"Links":{"Chassis":[{"@odata.id":"` + chassis + `"}]}}`
}

func (f *sitePreflightFixture) serveRedfishChassis(w http.ResponseWriter, r *http.Request) bool {
	path := r.URL.Path
	link := func(id string) map[string]string { return map[string]string{"@odata.id": id} }
	document := map[string]any{"@odata.id": path}
	switch path {
	case fixtureRack:
		document["@odata.type"] = "#Chassis.v1_27_0.Chassis"
		document["Links"] = map[string]any{"ComputerSystems": []map[string]string{link("/redfish/v1/Systems/one")}}
		document["Thermal"] = link(fixtureRack + "/Thermal")
		if f.redfishTemperatureProbe() {
			document["Sensors"] = link(fixtureTemperatures)
		}
		if f.failure != "session chassis missing power" {
			document["Power"] = link(fixtureRack + "/Power")
		}
	case fixtureSharedRack:
		document["@odata.type"] = "#Chassis.v1_27_0.Chassis"
		document["Links"] = map[string]any{"ComputerSystems": []map[string]string{
			link("/redfish/v1/Systems/one"), link("/redfish/v1/Systems/two"),
		}}
	case fixtureRack + "/Thermal":
		document["@odata.type"] = "#Thermal.v1_7_3.Thermal"
		document["Fans"] = []map[string]any{{"MemberId": "1", "Status": map[string]string{"State": "Enabled", "Health": "OK"}}}
	case fixtureRack + "/Power":
		document["@odata.type"] = "#Power.v1_7_3.Power"
		status := map[string]string{"State": "Enabled"}
		if f.failure != "session chassis unknown power" {
			status["Health"] = "Warning"
		}
		document["PowerSupplies"] = []map[string]any{{"MemberId": "1", "SerialNumber": fixturePowerSerial, "Status": status}}
	case fixtureTemperatures:
		document["@odata.type"] = "#SensorCollection.SensorCollection"
		document["Members@odata.count"] = 1
		document["Members"] = []map[string]string{link(fixtureTemperatureSensor)}
	case fixtureTemperatureSensor:
		document["@odata.type"] = "#Sensor.v1_0_0.Sensor"
		if f.failure != "session chassis temperature unclassified" {
			document["ReadingType"] = "Temperature"
		}
		if f.failure != "session chassis temperature missing reading" {
			document["ReadingUnits"], document["Reading"] = "Cel", 87.4
		}
		document["Status"] = map[string]string{"State": "Enabled", "Health": "Warning"}
	default:
		return false
	}
	if err := json.NewEncoder(w).Encode(document); err != nil {
		f.t.Error(err)
	}
	return true
}

func fixtureRedfishChassisSpec() *redfishChassisPreflightSpec {
	return &redfishChassisPreflightSpec{MinimumCompleteSystems: 1, MinimumFansPerSystem: 1, MinimumPowerSuppliesPerSystem: 1}
}
