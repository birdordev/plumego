package publiccloud

import (
	"context"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"with-cloud-manager/internal/provider"
)

const alibabaCacheCluster = "Ecs/cluster"

func (c *Client) alibabaCacheBackupVariant(ctx context.Context, scope provider.Scope, id string, details provider.CacheDetails) (string, error) {
	if scope.Provider != c.name || scope.RemoteIdentity != c.identity {
		return "", &provider.Failure{Kind: provider.Unauthorized}
	}
	if !slices.Contains(c.profile.Regions, scope.Region) {
		return "", &provider.Failure{Kind: provider.Unsupported}
	}
	rows, total, err := c.alibabaCacheRows(ctx, scope.Region, 0, id)
	if err != nil {
		return "", err
	}
	if total != nil && *total == 0 && len(rows) == 0 {
		return "", &provider.Failure{Kind: provider.OutcomeUnknown}
	}
	if total == nil || *total != 1 || len(rows) != 1 {
		return "", &provider.Failure{Kind: provider.InvalidResponse}
	}
	row := rows[0]
	if row.InstanceId != id || row.RegionId != scope.Region || row.engine() != details.Engine {
		return "", &provider.Failure{Kind: provider.InvalidResponse}
	}
	if (row.ComputingType != "Ecs" && row.ComputingType != "Machine") ||
		!slices.Contains([]string{"cluster", "standard", "rwsplit"}, row.ArchitectureType) {
		return "", &provider.Failure{Kind: provider.Unsupported}
	}
	return row.ComputingType + "/" + row.ArchitectureType, nil
}

func alibabaCacheBackupParams(query cacheBackupQuery, number int) url.Values {
	const layout = "2006-01-02T15:04Z"
	return url.Values{
		"RegionId": {query.region}, "InstanceId": {query.id}, "PageNumber": {strconv.Itoa(number)},
		"PageSize": {strconv.Itoa(cacheBackupPageSize)}, "StartTime": {query.start.UTC().Format(layout)}, "EndTime": {query.end.UTC().Format(layout)},
	}
}

func (c *Client) alibabaCacheBackupPage(ctx context.Context, query cacheBackupQuery, offset int) (cacheBackupPage, error) {
	number := offset/cacheBackupPageSize + 1
	var response struct {
		PageNumber, PageSize, TotalCount *int
		Backups                          struct {
			Backup []struct {
				BackupId                                                                                   uint64
				BackupSize                                                                                 *int64
				NodeInstanceId, BackupStatus, BackupMode, BackupStartTime, BackupEndTime, ExpectExpireTime string
			}
		}
	}
	if err := c.alibaba(ctx, alibabaCacheEndpoint(query.region), "DescribeBackups", "2015-01-01",
		alibabaCacheBackupParams(query, number), &response); err != nil {
		return cacheBackupPage{}, err
	}
	if !validAlibabaCacheBackupPage(response.PageNumber, response.PageSize, number) || response.Backups.Backup == nil {
		return cacheBackupPage{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	rows := make([]provider.CacheBackup, 0, len(response.Backups.Backup))
	for _, native := range response.Backups.Backup {
		scope := "instance"
		if native.NodeInstanceId != query.id {
			if !resourceID.MatchString(native.NodeInstanceId) || !strings.HasPrefix(native.NodeInstanceId, query.id+"-") {
				return cacheBackupPage{}, &provider.Failure{Kind: provider.InvalidResponse}
			}
			scope = "node"
		}
		row, err := makeCacheBackup(decimalBackupID(native.BackupId), scope, backupMode(native.BackupMode),
			backupStatus(native.BackupStatus), native.BackupStartTime, native.BackupEndTime, time.UTC)
		if err != nil {
			return cacheBackupPage{}, err
		}
		row.SizeBytes = native.BackupSize
		if native.ExpectExpireTime != "" {
			expires, err := backupTime(native.ExpectExpireTime, time.UTC)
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

func (c *Client) alibabaCacheClusterBackupPage(ctx context.Context, query cacheBackupQuery, offset int) (cacheBackupPage, error) {
	number := offset/cacheBackupPageSize + 1
	params := alibabaCacheBackupParams(query, number)
	params.Set("NoShardBackup", "True")
	var response struct {
		PageNumber, PageSize *int
		ClusterBackups       []struct {
			ClusterBackupId, ClusterBackupStatus, ClusterBackupMode, ClusterBackupStartTime, ClusterBackupEndTime string
			IsAvail                                                                                               *int
		}
	}
	if err := c.alibaba(ctx, alibabaCacheEndpoint(query.region), "DescribeClusterBackupList", "2015-01-01", params, &response); err != nil {
		return cacheBackupPage{}, err
	}
	if !validAlibabaCacheBackupPage(response.PageNumber, response.PageSize, number) || response.ClusterBackups == nil {
		return cacheBackupPage{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	rows := make([]provider.CacheBackup, 0, len(response.ClusterBackups))
	for _, native := range response.ClusterBackups {
		if native.IsAvail == nil || (*native.IsAvail != 0 && *native.IsAvail != 1) {
			return cacheBackupPage{}, &provider.Failure{Kind: provider.InvalidResponse}
		}
		status := "failed"
		switch native.ClusterBackupStatus {
		case "RUNNING":
			status = "pending"
		case "OK":
			if *native.IsAvail == 1 {
				status = "ready"
			}
		case "":
			return cacheBackupPage{}, &provider.Failure{Kind: provider.InvalidResponse}
		}
		row, err := makeCacheBackup(native.ClusterBackupId, "cluster", backupMode(native.ClusterBackupMode), status,
			native.ClusterBackupStartTime, native.ClusterBackupEndTime, time.UTC)
		if err != nil {
			return cacheBackupPage{}, err
		}
		restorable := status == "ready"
		row.Restorable = &restorable
		rows = append(rows, row)
	}
	return cacheBackupPage{rows: rows}, nil
}

func validAlibabaCacheBackupPage(page, size *int, want int) bool {
	return page != nil && size != nil && *page == want && *size == cacheBackupPageSize
}
