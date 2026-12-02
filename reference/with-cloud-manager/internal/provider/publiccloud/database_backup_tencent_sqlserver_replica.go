package publiccloud

import "with-cloud-manager/internal/provider"

type sqlServerBackupReplica struct {
	CrossRegion string
	CrossStatus *int
}

func projectSQLServerBackupReplicas(source string, rows []sqlServerBackupReplica) []provider.DatabaseBackupReplica {
	if len(rows) == 0 || len(rows) > provider.MaxDatabaseBackupReplicas {
		return nil
	}
	replicas := make([]provider.DatabaseBackupReplica, len(rows))
	for i, row := range rows {
		if row.CrossRegion == source {
			return nil
		}
		status := "unknown"
		if row.CrossStatus != nil {
			switch *row.CrossStatus {
			case 0:
				status = "pending"
			case 1:
				status = "ready"
			case 2:
				status = "failed"
			case 4:
				status = "syncing"
			}
		}
		replicas[i] = provider.DatabaseBackupReplica{Region: row.CrossRegion, Status: status}
	}
	if err := provider.NormalizeDatabaseBackupReplicas(replicas); err != nil {
		return nil
	}
	return replicas
}
