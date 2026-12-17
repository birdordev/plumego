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
	if err := localruntime.MigrateRecoveryOverdue(ctx, db); err != nil {
		return fmt.Errorf("恢复逾期告警迁移失败: %w", err)
	}
	if err := localruntime.MigrateRepositoryAlerts(ctx, db); err != nil {
		return fmt.Errorf("仓库检查告警迁移失败: %w", err)
	}
	if err := localruntime.MigrateProtectionDiagnostics(ctx, db); err != nil {
		return fmt.Errorf("备份诊断时间线迁移失败: %w", err)
	}
	if err := localruntime.MigrateArchiveDiagnostics(ctx, db); err != nil {
		return fmt.Errorf("数据库归档诊断迁移失败: %w", err)
	}
	return nil
}
