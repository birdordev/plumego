package alerts

import (
	"context"
	"database/sql"

	"with-cloud-manager/internal/dbschema"
)

const BareMetalHealthMigration = "0336_redfish_hardware_alerts"
const BareMetalStorageHealthMigration = "0340_redfish_storage_health_alerts"
const BareMetalStorageHealthRule = "bare_metal_storage_health"
const BareMetalChassisHealthMigration = "0347_redfish_chassis_health_alerts"
const BareMetalFanHealthRule = "bare_metal_fan_health"
const BareMetalPowerSupplyHealthRule = "bare_metal_power_supply_health"
const BareMetalTemperatureHealthMigration = "0351_redfish_temperature_alerts"
const BareMetalTemperatureHealthRule = "bare_metal_temperature_health"
const BareMetalMemoryHealthMigration = "0372_redfish_memory_health_alerts"
const BareMetalMemoryHealthRule = "bare_metal_memory_health"
const BareMetalProcessorHealthMigration = "0375_redfish_processor_health_alerts"
const BareMetalProcessorHealthRule = "bare_metal_processor_health"

func MigrateBareMetalHealth(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, BareMetalHealthMigration)
}

func MigrateBareMetalStorageHealth(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, BareMetalStorageHealthMigration)
}

func MigrateBareMetalChassisHealth(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, BareMetalChassisHealthMigration)
}

func MigrateBareMetalTemperatureHealth(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, BareMetalTemperatureHealthMigration)
}

func MigrateBareMetalMemoryHealth(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, BareMetalMemoryHealthMigration)
}

func MigrateBareMetalProcessorHealth(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, BareMetalProcessorHealthMigration)
}
