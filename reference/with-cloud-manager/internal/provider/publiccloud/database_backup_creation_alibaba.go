package publiccloud

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"time"

	"with-cloud-manager/internal/provider"
)

func (c *Client) prepareAlibabaDatabaseBackup(ctx context.Context, scope provider.Scope, target provider.DatabaseBackupCreate) (func(context.Context) (provider.DatabaseBackupReceipt, error), error) {
	source, err := c.readAlibabaRDSInstance(ctx, scope.Region, target.ID)
	if provider.IsFailure(err, provider.Absent) {
		return nil, &provider.Failure{Kind: provider.PreconditionFailed}
	}
	if err != nil {
		return nil, err
	}
	method := alibabaDatabaseBackupMethod(source.DBInstanceStorageType)
	if target.Engine == "mariadb" {
		method = "Snapshot"
	}
	if source.DBInstanceType != "Primary" || !databaseReady(provider.AlibabaRDS, source.DBInstanceStatus) ||
		!strings.EqualFold(source.Engine, target.Engine) || method == "" {
		return nil, &provider.Failure{Kind: provider.PreconditionFailed}
	}
	params := url.Values{"DBInstanceId": {target.ID}, "BackupMethod": {method}}
	switch target.Engine {
	case "sqlserver":
		if method == "Physical" {
			params.Set("BackupType", "FullBackup")
			params.Set("BackupStrategy", "instance")
		}
	case "mariadb":
		// The native API uses Physical for a MariaDB snapshot.
		params.Set("BackupMethod", "Physical")
	}
	return func(ctx context.Context) (provider.DatabaseBackupReceipt, error) {
		if err := c.beforeWrite(ctx); err != nil {
			return provider.DatabaseBackupReceipt{}, err
		}
		var result struct {
			RequestId   string
			BackupJobId json.Number
		}
		if err := c.alibabaRDSRPC(ctx, scope.Region, "CreateBackup", params, &result); err != nil {
			return provider.DatabaseBackupReceipt{}, err
		}
		receipt := provider.DatabaseBackupReceipt{RequestID: result.RequestId, JobID: result.BackupJobId.String(), Method: method}
		if !resourceID.MatchString(receipt.RequestID) || !receipt.ValidFor(provider.AlibabaECS, target.Engine) {
			return provider.DatabaseBackupReceipt{}, &provider.Failure{Kind: provider.OutcomeUnknown}
		}
		return receipt, nil
	}, nil
}

func alibabaDatabaseBackupMethod(storage string) string {
	switch storage {
	case "local_ssd", "ephemeral_ssd":
		return "Physical"
	case "cloud_ssd", "general_essd", "cloud_essd0", "cloud_essd", "cloud_essd2", "cloud_essd3":
		return "Snapshot"
	default:
		return ""
	}
}

func (c *Client) observeAlibabaDatabaseBackup(ctx context.Context, scope provider.Scope, target provider.DatabaseBackupCreate,
	dispatched, now time.Time, receipt provider.DatabaseBackupReceipt) (provider.ActionResult, string, error) {
	status, id, err := c.readAlibabaDatabaseBackupJob(ctx, scope.Region, target.ID, receipt.JobID)
	if err != nil || status != provider.ActionSucceeded {
		return status, "", err
	}
	confirmed, err := c.readAlibabaDatabaseBackupSet(ctx, scope.Region, target, id, receipt.Method, dispatched, now)
	if err != nil {
		return "", "", err
	}
	if !confirmed {
		return provider.ActionPending, "", nil
	}
	return provider.ActionSucceeded, id, nil
}

func (c *Client) readAlibabaDatabaseBackupJob(ctx context.Context, region, instance, job string) (provider.ActionResult, string, error) {
	params := url.Values{"DBInstanceId": {instance}, "BackupJobId": {job}, "BackupMode": {"Manual"}}
	var result struct {
		Items struct {
			BackupJob []struct {
				BackupJobId                                     json.Number
				BackupId                                        json.RawMessage
				JobMode, TaskAction, BackupStatus, DBInstanceId string
				BackupProgressStatus                            string
			}
		}
	}
	if err := c.alibabaRDSRPC(ctx, region, "DescribeBackupTasks", params, &result); err != nil {
		return "", "", err
	}
	rows := result.Items.BackupJob
	if rows != nil && len(rows) == 0 {
		return provider.ActionPending, "", nil
	}
	if len(rows) != 1 {
		return "", "", &provider.Failure{Kind: provider.InvalidResponse}
	}
	row := rows[0]
	if row.BackupJobId.String() != job || row.JobMode != "Manual" || row.TaskAction != "NormalBackupTask" ||
		(row.DBInstanceId != "" && row.DBInstanceId != instance) {
		return "", "", &provider.Failure{Kind: provider.InvalidResponse}
	}
	switch row.BackupStatus {
	case "Finished":
		var id json.Number
		if json.Unmarshal(row.BackupId, &id) == nil && provider.ValidManualDatabaseBackupID(provider.AlibabaECS, id.String()) {
			return provider.ActionSucceeded, id.String(), nil
		}
	case "Failed":
		return provider.ActionFailed, "", nil
	case "NoStart", "Checking", "Preparing", "Waiting", "Uploading":
		return provider.ActionPending, "", nil
	case "":
		if row.BackupProgressStatus == "NoStart" {
			return provider.ActionPending, "", nil
		}
	}
	return "", "", &provider.Failure{Kind: provider.InvalidResponse}
}

func (c *Client) readAlibabaDatabaseBackupSet(ctx context.Context, region string, target provider.DatabaseBackupCreate,
	id, method string, dispatched, now time.Time) (bool, error) {
	const minute = "2006-01-02T15:04Z"
	start := dispatched.UTC().Truncate(time.Minute)
	params := url.Values{"DBInstanceId": {target.ID}, "BackupId": {id}, "BackupMode": {"Manual"},
		"StartTime": {start.Format(minute)}, "EndTime": {now.Add(time.Minute).Format(minute)}, "PageNumber": {"1"}, "PageSize": {"30"}}
	var result struct {
		Items struct {
			Backup []struct {
				alibabaBackup
				BackupMethod string
				IsAvail      *int
			}
		}
		PageNumber, PageRecordCount, TotalRecordCount json.Number
	}
	if err := c.alibabaRDSRPC(ctx, region, "DescribeBackups", params, &result); err != nil {
		return false, err
	}
	rows := result.Items.Backup
	if rows != nil && len(rows) == 0 && result.TotalRecordCount.String() == "0" && result.PageRecordCount.String() == "0" && result.PageNumber.String() == "1" {
		return false, nil
	}
	if len(rows) != 1 || result.TotalRecordCount.String() != "1" || result.PageRecordCount.String() != "1" || result.PageNumber.String() != "1" {
		return false, &provider.Failure{Kind: provider.InvalidResponse}
	}
	row := rows[0]
	if row.BackupId.String() != id || row.DBInstanceId != target.ID || !strings.EqualFold(row.Engine, target.Engine) ||
		row.BackupMode != "Manual" || row.BackupType != "FullBackup" || row.BackupMethod != method ||
		row.BackupStatus != "Success" || row.IsAvail == nil || (*row.IsAvail != 0 && *row.IsAvail != 1) {
		return false, &provider.Failure{Kind: provider.InvalidResponse}
	}
	begin, beginErr := backupTime(row.BackupStartTime, time.UTC)
	end, endErr := backupTime(row.BackupEndTime, time.UTC)
	if beginErr != nil || endErr != nil || begin.Before(start) || end.Before(begin) || end.After(now) {
		return false, &provider.Failure{Kind: provider.InvalidResponse}
	}
	return *row.IsAvail == 1, nil
}
