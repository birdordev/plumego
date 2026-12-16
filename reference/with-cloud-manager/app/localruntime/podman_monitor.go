package localruntime

import (
	"context"
	"database/sql"

	"with-cloud-manager/internal/dbschema"
)

const PodmanContainerMonitorMigration = "0483_podman_container_monitor"

func MigratePodmanContainerMonitor(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, PodmanContainerMonitorMigration)
}
