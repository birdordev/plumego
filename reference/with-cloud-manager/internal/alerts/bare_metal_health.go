package alerts

import (
	"context"
	"database/sql"

	"with-cloud-manager/internal/dbschema"
)

const BareMetalHealthMigration = "0336_redfish_hardware_alerts"

func MigrateBareMetalHealth(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, BareMetalHealthMigration)
}
