package publiccloud

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"with-cloud-manager/internal/provider"
)

func (c *Client) prepareTencentCacheBackup(ctx context.Context, scope provider.Scope, target provider.CacheBackupCreate) (func(context.Context) (string, error), error) {
	if err := c.checkTencentCacheBackupSource(ctx, scope, target, true); err != nil {
		return nil, err
	}
	body, err := json.Marshal(struct{ InstanceId, Remark string }{target.ID, target.Marker})
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) (string, error) {
		if err := c.beforeWrite(ctx); err != nil {
			return "", err
		}
		var receipt struct{ TaskId int64 }
		if err := c.tencent(ctx, "redis", scope.Region, "ManualBackupInstance", "2018-04-12", body, &receipt); err != nil {
			return "", err
		}
		if receipt.TaskId <= 0 {
			return "", &provider.Failure{Kind: provider.OutcomeUnknown}
		}
		return strconv.FormatInt(receipt.TaskId, 10), nil
	}, nil
}

func (c *Client) checkTencentCacheBackupSource(ctx context.Context, scope provider.Scope, target provider.CacheBackupCreate, prepare bool) error {
	if scope.Kind != provider.CacheInstance || !target.ValidFor(provider.TencentCVM) {
		return &provider.Failure{Kind: provider.Unsupported}
	}
	item, err := c.observeCache(ctx, scope, target.ID)
	if err != nil {
		return err
	}
	if item.ID != target.ID || item.Cache == nil || item.Cache.Product != provider.TencentRedis || item.Cache.Engine != "redis" ||
		(prepare && !cacheReady(provider.TencentRedis, item.Status)) {
		return &provider.Failure{Kind: provider.PreconditionFailed}
	}
	return nil
}

func (c *Client) observeTencentCacheBackup(ctx context.Context, scope provider.Scope, target provider.CacheBackupCreate, query cacheBackupQuery, receipt string) (provider.ActionResult, string, error) {
	if err := c.checkTencentCacheBackupSource(ctx, scope, target, false); err != nil {
		return "", "", err
	}
	query.start = query.start.Truncate(time.Second)
	status := provider.ActionSucceeded
	if receipt != "" {
		var err error
		status, err = c.readTencentCacheBackupTask(ctx, query, receipt)
		if err != nil || status == provider.ActionPending {
			return status, "", err
		}
	}
	row, err := c.findTencentCacheBackup(ctx, query, target.Marker)
	if err != nil {
		return "", "", err
	}
	if status == provider.ActionFailed {
		if row.BackupId != "" {
			return "", "", &provider.Failure{Kind: provider.InvalidResponse}
		}
		return status, "", nil
	}
	if row.BackupId == "" || *row.Status == 1 || *row.Locked == 1 {
		return provider.ActionPending, "", nil
	}
	if err := validateTencentCacheBackupReady(row); err != nil {
		return "", "", err
	}
	if err := c.checkTencentCacheBackupSource(ctx, scope, target, false); err != nil {
		return "", "", err
	}
	return provider.ActionSucceeded, row.BackupId, nil
}

func (c *Client) readTencentCacheBackupTask(ctx context.Context, query cacheBackupQuery, receipt string) (provider.ActionResult, error) {
	id, ok := provider.TencentCacheBackupTaskID(receipt)
	if !ok {
		return "", &provider.Failure{Kind: provider.InvalidResponse}
	}
	body, err := json.Marshal(struct{ TaskId int64 }{id})
	if err != nil {
		return "", err
	}
	var task struct{ InstanceId, Status, StartTime string }
	if err := c.tencent(ctx, "redis", query.region, "DescribeTaskInfo", "2018-04-12", body, &task); err != nil {
		return "", err
	}
	if task.InstanceId != query.id {
		return "", &provider.Failure{Kind: provider.InvalidResponse}
	}
	status := strings.ToLower(task.Status)
	if status == "preparing" || status == "running" {
		return provider.ActionPending, nil
	}
	started, err := backupTime(task.StartTime, databaseBackupChinaZone)
	if err != nil || started.Before(query.start) || started.After(time.Now()) {
		return "", &provider.Failure{Kind: provider.InvalidResponse}
	}
	if started.After(query.end) {
		return provider.ActionPending, nil
	}
	switch status {
	case "succeed":
		return provider.ActionSucceeded, nil
	case "failed", "error":
		return provider.ActionFailed, nil
	default:
		return "", &provider.Failure{Kind: provider.InvalidResponse}
	}
}

func (c *Client) findTencentCacheBackup(ctx context.Context, query cacheBackupQuery, marker string) (tencentCacheBackupRow, error) {
	var match tencentCacheBackupRow
	total := -1
	seen := make(map[string]struct{})
	for offset := 0; ; offset += cacheBackupPageSize {
		page, err := c.readTencentCacheBackupPage(ctx, query, offset)
		if err != nil {
			return tencentCacheBackupRow{}, err
		}
		if page.TotalCount == nil || *page.TotalCount < offset || *page.TotalCount > provider.MaxCacheBackups ||
			(total != -1 && total != *page.TotalCount) || len(page.BackupSet) != min(cacheBackupPageSize, *page.TotalCount-offset) {
			return tencentCacheBackupRow{}, &provider.Failure{Kind: provider.InvalidResponse}
		}
		total = *page.TotalCount
		for _, row := range page.BackupSet {
			if _, duplicate := seen[row.BackupId]; duplicate || row.InstanceId != query.id || row.Region != query.region ||
				!provider.ValidCacheBackupID(provider.TencentCVM, row.BackupId) {
				return tencentCacheBackupRow{}, &provider.Failure{Kind: provider.InvalidResponse}
			}
			seen[row.BackupId] = struct{}{}
			if row.Remark != marker {
				continue
			}
			if match.BackupId != "" || row.BackupType != "0" || row.Status == nil || row.Locked == nil ||
				(*row.Locked != 0 && *row.Locked != 1) || !validTencentCacheBackupStart(row.StartTime, query) {
				return tencentCacheBackupRow{}, &provider.Failure{Kind: provider.InvalidResponse}
			}
			match = row
		}
		if len(seen) == total {
			return match, nil
		}
	}
}

func validTencentCacheBackupStart(value string, query cacheBackupQuery) bool {
	stamp, err := backupTime(value, databaseBackupChinaZone)
	return err == nil && !stamp.Before(query.start) && !stamp.After(query.end)
}

func validateTencentCacheBackupReady(row tencentCacheBackupRow) error {
	if *row.Status != 2 || !strings.HasPrefix(row.FileType, "RDB-Redis ") {
		return &provider.Failure{Kind: provider.InvalidResponse}
	}
	started, err := backupTime(row.StartTime, databaseBackupChinaZone)
	if err != nil {
		return err
	}
	ended, err := backupTime(row.EndTime, databaseBackupChinaZone)
	if err != nil || ended.Before(started) || ended.After(time.Now()) {
		return &provider.Failure{Kind: provider.InvalidResponse}
	}
	expires, err := backupTime(row.ExpireTime, databaseBackupChinaZone)
	if err != nil || !expires.After(ended) || !expires.After(time.Now()) {
		return &provider.Failure{Kind: provider.InvalidResponse}
	}
	return nil
}
