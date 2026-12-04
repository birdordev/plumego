package alerts

import (
	"context"
	"database/sql"

	"with-cloud-manager/internal/dbschema"
)

const InventoryResolutionMigration = "0338_inventory_alert_resolution"

func MigrateInventoryResolution(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, InventoryResolutionMigration)
}
