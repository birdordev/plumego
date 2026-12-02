package cloudtest

import (
	"database/sql"
	"testing"
	"time"

	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func selectDatabaseRecoveryBackup(t *testing.T, assets inventory.Store, key inventory.Key, client provider.DatabaseBackupReader,
	input *operations.DatabaseRecoveryInput, backupID string) {
	t.Helper()
	ctx := t.Context()
	if err := assets.RefreshDatabaseBackups(ctx, key, input.SourceID, 1, client); err != nil {
		t.Fatal(err)
	}
	snapshot, err := assets.ReadDatabaseBackups(ctx, recoveryActor, inventory.BackupSnapshotQuery{
		Tenant: "tenant", Project: "project", Account: input.Account, Region: input.Region, ID: input.SourceID, Limit: 10,
	})
	if err != nil || len(snapshot.Backups) != 1 || !snapshot.Backups[0].RecoveryEligible || snapshot.Backups[0].ID != backupID {
		t.Fatalf("backup is not offered as a recovery source: %+v %v", snapshot, err)
	}
	input.BackupID, input.ObservedAt, input.RestoreTime = backupID, snapshot.ObservedAt, time.Time{}
}

func assertBackupRecoveryQueue(t *testing.T, db *sql.DB, operation string) {
	t.Helper()
	var topic string
	var attempts int
	if err := db.QueryRowContext(t.Context(), "SELECT topic,max_attempts FROM cmp_operation_tasks WHERE id=$1", operation).
		Scan(&topic, &attempts); err != nil || topic != "cmp.database-recovery.backup.v1" || attempts != 601 {
		t.Fatalf("unexpected backup recovery task %s, %d attempts: %v", topic, attempts, err)
	}
	if _, err := db.ExecContext(t.Context(), "UPDATE cmp_operation_tasks SET topic='cmp.instance.v1' WHERE id=$1", operation); err == nil {
		t.Fatal("old workers could claim a backup recovery")
	}
}
