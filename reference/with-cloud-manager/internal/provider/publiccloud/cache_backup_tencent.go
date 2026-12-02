package publiccloud

import (
	"context"
	"encoding/json"

	"with-cloud-manager/internal/provider"
)

type tencentCacheBackupRow struct {
	BackupId, InstanceId, Region, BackupType, StartTime, EndTime, ExpireTime string
	Remark, FileType                                                         string
	Status, Locked                                                           *int
}

type tencentCacheBackupList struct {
	TotalCount *int
	BackupSet  []tencentCacheBackupRow
}

func (c *Client) readTencentCacheBackupPage(ctx context.Context, query cacheBackupQuery, offset int) (tencentCacheBackupList, error) {
	zone := databaseBackupChinaZone
	body, err := json.Marshal(struct {
		InstanceId, BeginTime, EndTime string
		Offset, Limit                  int
		Status                         []int
	}{
		InstanceId: query.id, BeginTime: query.start.In(zone).Format("2006-01-02 15:04:05"),
		EndTime: query.end.In(zone).Format("2006-01-02 15:04:05"), Offset: offset, Limit: cacheBackupPageSize, Status: []int{1, 2},
	})
	if err != nil {
		return tencentCacheBackupList{}, err
	}
	var response tencentCacheBackupList
	if err := c.tencent(ctx, "redis", query.region, "DescribeInstanceBackups", "2018-04-12", body, &response); err != nil {
		return tencentCacheBackupList{}, err
	}
	if response.BackupSet == nil {
		return tencentCacheBackupList{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	return response, nil
}

func (c *Client) tencentCacheBackupPage(ctx context.Context, query cacheBackupQuery, offset int) (cacheBackupPage, error) {
	response, err := c.readTencentCacheBackupPage(ctx, query, offset)
	if err != nil {
		return cacheBackupPage{}, err
	}
	rows := make([]provider.CacheBackup, 0, len(response.BackupSet))
	for _, native := range response.BackupSet {
		if native.InstanceId != query.id || native.Region != query.region || native.Status == nil {
			return cacheBackupPage{}, &provider.Failure{Kind: provider.InvalidResponse}
		}
		status, mode := tencentCacheBackupStatus(*native.Status), "unknown"
		switch native.BackupType {
		case "0":
			mode = "manual"
		case "1":
			mode = "automatic"
		case "2":
			mode = "configuration"
		}
		if status == "ready" && native.Locked != nil && *native.Locked != 0 {
			status = "locked"
		}
		row, err := makeCacheBackup(native.BackupId, "instance", mode, status, native.StartTime, native.EndTime, databaseBackupChinaZone)
		if err != nil {
			return cacheBackupPage{}, err
		}
		if native.ExpireTime != "" {
			expires, err := backupTime(native.ExpireTime, databaseBackupChinaZone)
			if err != nil {
				return cacheBackupPage{}, err
			}
			row.ExpiresAt = &expires
			if !expires.After(query.end) {
				row.Status = "expired"
			}
		}
		rows = append(rows, row)
	}
	return cacheBackupPage{rows: rows, total: response.TotalCount}, nil
}

func tencentCacheBackupStatus(status int) string {
	switch status {
	case -1:
		return "expired"
	case 1:
		return "locked"
	case 2, 4:
		return "ready"
	case 3:
		return "exporting"
	default:
		return "unknown"
	}
}
