package app

import (
	"context"
	"database/sql"
	"fmt"
	"with-cloud-manager/app/localruntime"
)

func migrateMonitoring(ctx context.Context, db *sql.DB) error {
	if err := localruntime.MigratePostgresWALAlerts(ctx, db); err != nil {
		return fmt.Errorf("PostgreSQL WAL alert migration: %w", err)
	}
	if err := localruntime.MigrateRecoveryAlerts(ctx, db); err != nil {
		return fmt.Errorf("recovery alert migration: %w", err)
	}
	if err := localruntime.MigratePodmanContainerMonitor(ctx, db); err != nil {
		return fmt.Errorf("Podman monitoring migration: %w", err)
	}
	return nil
}
