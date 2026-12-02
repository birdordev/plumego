package publiccloud

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strconv"
	"time"

	"with-cloud-manager/internal/provider"
)

func checkRecoveryWindow(windows []provider.DatabaseRestoreWindow, at time.Time, err error) error {
	if err != nil {
		return err
	}
	if err := provider.NormalizeDatabaseRestoreWindows(windows); err != nil {
		return err
	}
	if !slices.ContainsFunc(windows, func(window provider.DatabaseRestoreWindow) bool { return window.Contains(at) }) {
		return &provider.Failure{Kind: provider.CreationBlocked}
	}
	return nil
}

func checkRecoveryBackupTime(start, end string, now time.Time) error {
	begin, beginErr := backupTime(start, time.UTC)
	finish, finishErr := backupTime(end, time.UTC)
	if beginErr != nil || finishErr != nil || begin.Before(now.Add(-provider.DatabaseBackupWindow)) ||
		finish.Before(begin) || finish.After(now) {
		return &provider.Failure{Kind: provider.CreationBlocked}
	}
	return nil
}

func (c *Client) checkHuaweiRecoveryBackup(ctx context.Context, region string, spec provider.DatabaseRecovery, source huaweiRecoveryInstance) error {
	const stamp = "2006-01-02T15:04:05-0700"
	now := time.Now().UTC()
	params := url.Values{"instance_id": {spec.SourceID}, "backup_id": {spec.BackupID}, "limit": {"2"}, "offset": {"0"},
		"begin_time": {now.Add(-provider.DatabaseBackupWindow).Format(stamp)}, "end_time": {now.Format(stamp)}}
	var result struct {
		Rows  []huaweiBackup `json:"backups"`
		Total *int           `json:"total_count"`
	}
	if err := c.readHuawei(ctx, c.huaweiRDSURL(region, "/backups", params), &result); err != nil {
		return err
	}
	if result.Total == nil || *result.Total != 1 || len(result.Rows) != 1 ||
		result.Rows[0].ID != spec.BackupID || !result.Rows[0].recoverableFor(spec.SourceID, spec.RecoveryEngine()) {
		return &provider.Failure{Kind: provider.CreationBlocked}
	}
	row := result.Rows[0]
	switch spec.RecoveryEngine() {
	case "postgresql":
		minimum := *row.MinimumRestoreGiB
		if minimum == 0 {
			minimum = source.Volume.Size
		}
		if minimum > spec.StorageGiB ||
			(row.Datastore.Version != source.Datastore.Version && row.Datastore.Version != source.Datastore.CompleteVersion) {
			return &provider.Failure{Kind: provider.CreationBlocked}
		}
	case "sqlserver":
		if row.Datastore.Version != source.Datastore.Version {
			return &provider.Failure{Kind: provider.CreationBlocked}
		}
	}
	return checkRecoveryBackupTime(row.Start, row.End, now)
}

func (c *Client) checkAlibabaRecoveryBackup(ctx context.Context, region string, spec provider.DatabaseRecovery) error {
	const minute = "2006-01-02T15:04Z"
	now := time.Now().UTC()
	params := url.Values{"DBInstanceId": {spec.SourceID}, "BackupId": {spec.BackupID}, "PageNumber": {"1"}, "PageSize": {"30"},
		"StartTime": {now.Add(-provider.DatabaseBackupWindow).Format(minute)}, "EndTime": {now.Add(time.Minute).Format(minute)}}
	var result struct {
		Items                                         struct{ Backup []alibabaBackup }
		PageNumber, PageRecordCount, TotalRecordCount json.Number
	}
	if err := c.alibabaRDSRPC(ctx, region, "DescribeBackups", params, &result); err != nil {
		return err
	}
	if result.TotalRecordCount.String() != "1" || result.PageNumber.String() != "1" || result.PageRecordCount.String() != "1" ||
		len(result.Items.Backup) != 1 || result.Items.Backup[0].BackupId.String() != spec.BackupID ||
		!result.Items.Backup[0].recoverableFor(spec.SourceID, spec.RecoveryEngine()) {
		return &provider.Failure{Kind: provider.CreationBlocked}
	}
	row := result.Items.Backup[0]
	return checkRecoveryBackupTime(row.BackupStartTime, row.BackupEndTime, now)
}

func (c *Client) checkTencentRecoveryBackup(ctx context.Context, scope provider.Scope, spec provider.DatabaseRecovery) (uint64, error) {
	details := provider.DatabaseDetails{Product: provider.TencentCDB, Engine: "mysql"}
	now := time.Now().UTC()
	rows, err := c.ReadDatabaseBackups(ctx, scope, spec.SourceID, details, now)
	if err != nil {
		return 0, err
	}
	for _, row := range rows {
		if row.ID == spec.BackupID && row.RecoveryEligible && row.EndedAt != nil && !row.EndedAt.After(now) {
			return strconv.ParseUint(row.ID, 10, 64)
		}
	}
	return 0, &provider.Failure{Kind: provider.CreationBlocked}
}

func (c *Client) checkTencentPostgresRecoveryBackup(ctx context.Context, region string, spec provider.DatabaseRecovery) error {
	now := time.Now().UTC()
	zone, err := c.databaseBackupTimeZone(spec.SourceID)
	if err != nil {
		return err
	}
	input := struct {
		MinFinishTime, MaxFinishTime string
		Filters                      []tencentDatabaseFilter
		Limit                        int
	}{
		MinFinishTime: now.Add(-provider.DatabaseBackupWindow).In(zone).Format(time.DateTime),
		MaxFinishTime: now.In(zone).Format(time.DateTime),
		Filters: []tencentDatabaseFilter{
			{"db-instance-id", []string{spec.SourceID}},
			{"base-backup-id", []string{spec.BackupID}},
		},
		Limit: 2,
	}
	var result struct {
		BaseBackupSet []postgresBackup
		TotalCount    *int
	}
	if err := c.tencentJSON(ctx, "postgres", region, "DescribeBaseBackups", tencentPostgresVersion, input, &result); err != nil {
		return err
	}
	if result.TotalCount == nil || *result.TotalCount != 1 || len(result.BaseBackupSet) != 1 ||
		result.BaseBackupSet[0].Id != spec.BackupID || !result.BaseBackupSet[0].recoverableFor(spec.SourceID, now, zone) {
		return &provider.Failure{Kind: provider.CreationBlocked}
	}
	return nil
}
