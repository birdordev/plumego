package publiccloud

import (
	"context"
	"strings"
	"time"

	"with-cloud-manager/internal/provider"
)

type tencentBackupObservation struct {
	region, source string
	since, now     time.Time
	zone           *time.Location
}

func (c *Client) observeTencentDatabaseBackup(ctx context.Context, scope provider.Scope, target provider.DatabaseBackupCreate,
	since, now time.Time, receipt provider.DatabaseBackupReceipt) (provider.ActionResult, string, error) {
	zone, err := c.databaseBackupTimeZone(target.ID)
	if err != nil {
		return "", "", err
	}
	query := tencentBackupObservation{scope.Region, target.ID, since, now, zone}
	switch target.Engine {
	case "mysql":
		return c.observeTencentMySQLBackup(ctx, query, target.Marker, receipt.Method)
	case "postgresql":
		return c.observeTencentPostgresBackup(ctx, query, receipt.BackupID)
	case "sqlserver":
		return c.observeTencentSQLServerBackup(ctx, query, target.Marker, receipt.JobID)
	default:
		return "", "", &provider.Failure{Kind: provider.Unsupported}
	}
}

func (query tencentBackupObservation) confirm(id, start, finish string, status provider.ActionResult) (provider.ActionResult, string, error) {
	if status == provider.ActionPending {
		return status, "", nil
	}
	begin, err := backupTime(start, query.zone)
	if err != nil || begin.Before(query.since) || begin.After(query.now) {
		return "", "", &provider.Failure{Kind: provider.InvalidResponse}
	}
	if status == provider.ActionFailed {
		return status, "", nil
	}
	if status == provider.ActionSucceeded && id != "" {
		end, err := backupTime(finish, query.zone)
		if err == nil && !end.Before(begin) && !end.After(query.now) {
			return status, id, nil
		}
	}
	return "", "", &provider.Failure{Kind: provider.InvalidResponse}
}

type tencentMySQLManualBackup struct {
	cdbBackup
	InstanceId, Region, ManualBackupName, Type string
}

func (c *Client) observeTencentMySQLBackup(ctx context.Context, query tencentBackupObservation, marker, method string) (provider.ActionResult, string, error) {
	input := struct {
		InstanceId, MinStartTime, MaxStartTime string
		Offset, Limit                          int
	}{query.source, query.since.In(query.zone).Format(time.DateTime), query.now.In(query.zone).Format(time.DateTime), 0, databaseBackupPageSize}
	var match tencentMySQLManualBackup
	total := -1
	for {
		var page struct {
			Items      []tencentMySQLManualBackup
			TotalCount *int
		}
		if err := c.tencentJSON(ctx, "cdb", query.region, "DescribeBackups", "2017-03-20", input, &page); err != nil {
			return "", "", err
		}
		if page.TotalCount == nil || *page.TotalCount < input.Offset || *page.TotalCount > provider.MaxDatabaseBackups ||
			(total >= 0 && total != *page.TotalCount) || page.Items == nil ||
			len(page.Items) != min(input.Limit, *page.TotalCount-input.Offset) {
			return "", "", &provider.Failure{Kind: provider.InvalidResponse}
		}
		total = *page.TotalCount
		for _, backup := range page.Items {
			if backup.ManualBackupName != marker {
				continue
			}
			if match.BackupId != 0 || backup.BackupId == 0 || backup.InstanceId != query.source || backup.Region != query.region ||
				backup.Type != strings.ToLower(method) || backup.Method != "full" || backup.Way != "manual" {
				return "", "", &provider.Failure{Kind: provider.InvalidResponse}
			}
			match = backup
		}
		input.Offset += len(page.Items)
		if input.Offset == total {
			break
		}
	}
	switch match.Status {
	case "RUNNING":
		return provider.ActionPending, "", nil
	case "FAILED":
		return query.confirm("", match.StartTime, "", provider.ActionFailed)
	case "SUCCESS":
		return query.confirm(decimalBackupID(match.BackupId), match.StartTime, match.FinishTime, provider.ActionSucceeded)
	default:
		if match.BackupId == 0 {
			return provider.ActionPending, "", nil
		}
		return "", "", &provider.Failure{Kind: provider.InvalidResponse}
	}
}

func (c *Client) observeTencentPostgresBackup(ctx context.Context, query tencentBackupObservation, backupID string) (provider.ActionResult, string, error) {
	input := struct {
		MinFinishTime, MaxFinishTime string
		Filters                      []tencentDatabaseFilter
		Limit                        int
	}{
		MinFinishTime: query.since.In(query.zone).Format(time.DateTime),
		MaxFinishTime: query.now.In(query.zone).Format(time.DateTime),
		Filters: []tencentDatabaseFilter{
			{"db-instance-id", []string{query.source}},
			{"base-backup-id", []string{backupID}},
		},
		Limit: 2,
	}
	var result struct {
		BaseBackupSet []struct {
			postgresBackup
			BackupMethod string
		}
		TotalCount *int
	}
	if err := c.tencentJSON(ctx, "postgres", query.region, "DescribeBaseBackups", "2017-03-12", input, &result); err != nil {
		return "", "", err
	}
	if result.TotalCount == nil || result.BaseBackupSet == nil || *result.TotalCount != len(result.BaseBackupSet) || *result.TotalCount > 1 {
		return "", "", &provider.Failure{Kind: provider.InvalidResponse}
	}
	if *result.TotalCount == 0 {
		return provider.ActionPending, "", nil
	}
	backup := result.BaseBackupSet[0]
	if backup.DBInstanceId != query.source || backup.Id != backupID || backup.BackupMethod != "physical" || backup.BackupMode != "manual" {
		return "", "", &provider.Failure{Kind: provider.InvalidResponse}
	}
	switch backup.State {
	case "init", "running":
		return provider.ActionPending, "", nil
	case "failed", "canceled":
		return query.confirm("", backup.StartTime, "", provider.ActionFailed)
	case "finished":
		return query.confirm(backup.Id, backup.StartTime, backup.FinishTime, provider.ActionSucceeded)
	default:
		return "", "", &provider.Failure{Kind: provider.InvalidResponse}
	}
}

func (c *Client) observeTencentSQLServerBackup(ctx context.Context, query tencentBackupObservation, marker, flowID string) (provider.ActionResult, string, error) {
	input := struct{ InstanceId, FlowId string }{query.source, flowID}
	var backup struct {
		sqlServerBackup
		InstanceId, BackupName string
		Strategy               *int
	}
	if err := c.tencentJSON(ctx, "sqlserver", query.region, "DescribeBackupByFlowId", "2018-03-28", input, &backup); err != nil {
		return "", "", err
	}
	if (backup.InstanceId != "" && backup.InstanceId != query.source) || backup.BackupName != marker || backup.Status == nil {
		return "", "", &provider.Failure{Kind: provider.InvalidResponse}
	}
	if *backup.Status == 0 {
		return provider.ActionPending, "", nil
	}
	if backup.Strategy == nil || *backup.Strategy != 0 || backup.BackupWay == nil || *backup.BackupWay != 1 {
		return "", "", &provider.Failure{Kind: provider.InvalidResponse}
	}
	switch *backup.Status {
	case 1:
		return query.confirm(decimalBackupID(backup.Id), backup.StartTime, backup.EndTime, provider.ActionSucceeded)
	case 2:
		return query.confirm("", backup.StartTime, "", provider.ActionFailed)
	default:
		return "", "", &provider.Failure{Kind: provider.InvalidResponse}
	}
}
