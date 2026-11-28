package alerts

import (
	"context"
	"database/sql"

	"with-cloud-manager/internal/dbschema"
)

const InstancePowerDriftMigration = "0193_instance_power_drift_alerts"

func MigrateInstancePowerDrift(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, InstancePowerDriftMigration)
}
