package publiccloud

import (
	"context"
	"math"
	"strconv"
	"time"

	"with-cloud-manager/internal/provider"
)

type sqlServerBackup struct {
	Id                                                uint64
	GroupId, StartTime, EndTime, BackupFormat, Region string
	Status, BackupWay, Strategy                       *int
	Size                                              *int64
	CrossBackupStatus                                 []sqlServerBackupReplica
}

func (c *Client) tencentSQLServerBackups(ctx context.Context, query databaseBackupQuery, offset int) (databaseBackupPage, error) {
	input := struct {
		InstanceId, StartTime, EndTime string
		Offset, Limit, Group, Type     int
	}{
		InstanceId: query.id, StartTime: query.start.In(query.zone).Format(time.DateTime), EndTime: query.end.In(query.zone).Format(time.DateTime),
		Offset: offset / databaseBackupPageSize, Limit: databaseBackupPageSize, Group: 1, Type: 1,
	}
	var result struct {
		Backups    []sqlServerBackup
		TotalCount *int
	}
	if err := c.tencentJSON(ctx, "sqlserver", query.region, "DescribeBackups", "2018-03-28", input, &result); err != nil {
		return databaseBackupPage{}, err
	}
	return projectDatabaseBackups(result.Backups, result.TotalCount, func(row sqlServerBackup) (provider.DatabaseBackup, error) {
		return row.project(query)
	})
}

func (row sqlServerBackup) project(query databaseBackupQuery) (provider.DatabaseBackup, error) {
	if row.Region != "" && row.Region != query.region {
		return provider.DatabaseBackup{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	id := decimalBackupID(row.Id)
	if id == "" && resourceID.MatchString(row.GroupId) {
		id = "group-" + row.GroupId
	}
	status, mode := "unknown", "unknown"
	if row.Status != nil {
		status = backupStatus(strconv.Itoa(*row.Status))
	}
	if row.BackupWay != nil {
		mode = backupMode(strconv.Itoa(*row.BackupWay))
	}
	size, err := backupBytesFromKiB(row.Size)
	if err != nil {
		return provider.DatabaseBackup{}, err
	}
	backup, err := makeDatabaseBackup(id, "full", mode, status, row.StartTime, row.EndTime, size, query.zone)
	if err != nil {
		return provider.DatabaseBackup{}, err
	}
	if row.Strategy != nil {
		switch *row.Strategy {
		case 0:
			backup.Scope = "instance"
		case 1:
			backup.Scope = "database_set"
		}
	}
	switch row.BackupFormat {
	case "pkg":
		backup.Format = "package"
	case "single":
		backup.Format = "per_database"
	}
	ready := row.Region == query.region &&
		backup.Status == "ready" && !backup.StartedAt.Before(query.start.Truncate(time.Second)) &&
		backup.EndedAt != nil && !backup.EndedAt.Before(backup.StartedAt) && !backup.EndedAt.After(query.end)
	backup.RecoveryEligible = ready && backup.Scope == "instance" && backup.Format == "package" &&
		row.Id > 0 && row.Id <= math.MaxInt64 && row.GroupId == ""
	backup.FileRecoveryEligible = ready && (backup.Scope == "instance" || backup.Scope == "database_set") &&
		backup.Format == "per_database" && row.Id == 0 && provider.TencentSQLServerBackupGroupID(id) != ""
	if row.Region == query.region {
		backup.Replicas = projectSQLServerBackupReplicas(query.region, row.CrossBackupStatus)
	}
	return backup, nil
}
