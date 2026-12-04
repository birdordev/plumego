package redfish

import (
	"context"
	"encoding/json"
	"math"
	"net/url"
	"strings"

	"with-cloud-manager/internal/provider"
)

type chassisSensor struct {
	inventoryResource
	ReadingType  string                 `json:"ReadingType"`
	ReadingUnits string                 `json:"ReadingUnits"`
	Reading      json.RawMessage        `json:"Reading"`
	Status       chassisComponentStatus `json:"Status"`
}

type legacyChassisTemperature struct {
	MemberID string                 `json:"MemberId"`
	Reading  *float64               `json:"ReadingCelsius"`
	Status   chassisComponentStatus `json:"Status"`
}

type chassisTemperatureCounter struct {
	read    int
	summary *provider.BareMetalTemperatureHealth
}

func (c *Client) readChassisThermal(ctx context.Context, chassisPath *url.URL, chassis inventoryChassis,
	fans *chassisComponentCounter, temperatures *chassisTemperatureCounter,
) error {
	legacyFans := false
	if c.config.InventoryChassisHealth {
		found, err := c.readModernChassisComponents(ctx, chassisPath, chassis.ThermalSubsystem, "Thermal", "Fan", "Fans", fans)
		if err != nil {
			return err
		}
		legacyFans = !found
	}
	legacyTemperatures := false
	if c.config.InventoryChassisTemperature {
		sensors, err := c.chassisChildResource(chassisPath, chassis.Sensors, "Sensors")
		if err != nil {
			return err
		}
		legacyTemperatures = sensors == nil
		if sensors != nil {
			if err := c.readTemperatureSensors(ctx, sensors, temperatures); err != nil {
				return err
			}
		}
	}
	if !legacyFans && !legacyTemperatures {
		return nil
	}
	path, err := c.chassisChildResource(chassisPath, chassis.Thermal, "Thermal")
	if err != nil || path == nil {
		return err
	}
	legacy, err := c.readLegacyChassisSubsystem(ctx, path, "Thermal")
	if err != nil {
		return err
	}
	if legacyFans {
		if err := addLegacyChassisComponents(legacy, "Thermal", fans); err != nil {
			return err
		}
	}
	if legacyTemperatures {
		return addLegacyTemperatures(legacy, temperatures)
	}
	return nil
}

func (c *Client) readTemperatureSensors(ctx context.Context, path *url.URL, counter *chassisTemperatureCounter) error {
	members, err := c.inventoryMembers(ctx, path, "SensorCollection", provider.MaxBareMetalChassisComponents-counter.read)
	if err != nil {
		return err
	}
	counter.startChassis(len(members))
	for _, resource := range members {
		var sensor chassisSensor
		if err := c.get(ctx, resource, &sensor); err != nil {
			return err
		}
		if !c.inventoryResourceMatches(sensor.inventoryResource, resource, "Sensor") {
			return invalidResponse()
		}
		if sensor.Status.State == "Absent" {
			continue
		}
		switch sensor.ReadingType {
		case "":
			counter.summary.Unclassified++
		case "Temperature":
			var reading *float64
			if sensor.ReadingUnits == "Cel" && len(sensor.Reading) != 0 && json.Unmarshal(sensor.Reading, &reading) != nil {
				return invalidResponse()
			}
			counter.add(sensor.Status, reading)
		}
	}
	return nil
}

func addLegacyTemperatures(subsystem legacyChassisSubsystem, counter *chassisTemperatureCounter) error {
	var members []legacyChassisTemperature
	var count *int
	var next string
	if (len(subsystem.Temperatures) != 0 && json.Unmarshal(subsystem.Temperatures, &members) != nil) ||
		(len(subsystem.TemperatureCount) != 0 && json.Unmarshal(subsystem.TemperatureCount, &count) != nil) ||
		(len(subsystem.TemperatureNext) != 0 && json.Unmarshal(subsystem.TemperatureNext, &next) != nil) ||
		next != "" || (count != nil && (members == nil || *count != len(members))) ||
		len(members) > provider.MaxBareMetalChassisComponents-counter.read {
		return invalidResponse()
	}
	if members == nil {
		return nil
	}
	counter.startChassis(len(members))
	seen := make(map[string]bool, len(members))
	for _, sensor := range members {
		id := strings.TrimSpace(sensor.MemberID)
		if id == "" || len(id) > 128 || seen[id] {
			return invalidResponse()
		}
		seen[id] = true
		if sensor.Status.State != "Absent" {
			counter.add(sensor.Status, sensor.Reading)
		}
	}
	return nil
}

func (counter *chassisTemperatureCounter) startChassis(read int) {
	counter.read += read
	if counter.summary == nil {
		counter.summary = &provider.BareMetalTemperatureHealth{}
	}
	counter.summary.ReportingChassis++
}

func (counter *chassisTemperatureCounter) add(status chassisComponentStatus, reading *float64) {
	summary := counter.summary
	summary.Count++
	available := status.State == "" || status.State == "Enabled"
	switch hardwareHealth(status.HealthRollup, status.Health) {
	case "ok":
		if available {
			summary.Healthy++
		}
	case "warning":
		summary.Warning++
	case "critical":
		summary.Critical++
	}
	if available && reading != nil && *reading >= -273.15 && *reading <= 1000 {
		summary.Measured++
		rounded := int(math.Round(*reading))
		if summary.MaxCelsius == nil || rounded > *summary.MaxCelsius {
			summary.MaxCelsius = &rounded
		}
	}
}
