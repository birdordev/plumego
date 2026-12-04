package alerts

import (
	"context"
	"database/sql"

	"with-cloud-manager/internal/dbschema"
)

const BareMetalHealthMigration = "0336_redfish_hardware_alerts"
const BareMetalStorageHealthMigration = "0340_redfish_storage_health_alerts"
const BareMetalStorageHealthRule = "bare_metal_storage_health"

func MigrateBareMetalHealth(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, BareMetalHealthMigration)
}

func MigrateBareMetalStorageHealth(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, BareMetalStorageHealthMigration)
}
