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

func MigrateBareMetalHealth(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, BareMetalHealthMigration)
}

func MigrateBareMetalStorageHealth(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, BareMetalStorageHealthMigration)
}

func MigrateBareMetalChassisHealth(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, BareMetalChassisHealthMigration)
}
