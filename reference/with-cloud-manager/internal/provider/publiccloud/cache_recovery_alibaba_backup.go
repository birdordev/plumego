package publiccloud

import (
	"context"
	"strconv"
	"strings"
	"time"

	"with-cloud-manager/internal/provider"
)

func (c *Client) verifyAlibabaCacheRecoveryBackup(ctx context.Context, region string, spec provider.CacheRecovery, source alibabaCacheRow, variant string) (string, error) {
	now := time.Now().UTC()
	query := cacheBackupQuery{region: region, id: spec.SourceID, start: now.Add(-provider.CacheBackupWindow), end: now}
	switch {
	case source.ArchitectureType == "standard" && provider.ValidAlibabaCacheBackupNumber(spec.BackupID):
		return "BackupId", c.verifyAlibabaCacheRecoveryFile(ctx, query, spec.BackupID, source.Capacity)
	case variant == alibabaCacheCluster && strings.HasPrefix(spec.BackupID, "cb-") && source.ShardCount >= 2 && source.ShardCount <= provider.MaxAlibabaCacheBackupJobs:
		if strings.EqualFold(source.InstanceType, "Tair") && source.ShardCount > 32 {
			return "", &provider.Failure{Kind: provider.Unsupported}
		}
		return "ClusterBackupId", c.verifyAlibabaCacheRecoverySet(ctx, query, spec.BackupID, source)
	default:
		return "", &provider.Failure{Kind: provider.Unsupported}
	}
}

func (c *Client) verifyAlibabaCacheRecoveryFile(ctx context.Context, query cacheBackupQuery, id string, capacity int64) error {
	rows, err := collectCacheBackups(ctx, query, func(ctx context.Context, q cacheBackupQuery, offset int) (cacheBackupPage, error) {
		return c.alibabaCacheRecoveryFilePage(ctx, q, offset, id)
	}, false)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row.ID == id && row.Scope == "instance" && row.Status == "ready" && row.EndedAt != nil && !row.EndedAt.After(query.end) &&
			row.ExpiresAt != nil && row.ExpiresAt.After(query.end) && row.SizeBytes != nil &&
			alibabaCacheBackupFits(*row.SizeBytes, capacity) {
			return nil
		}
	}
	return &provider.Failure{Kind: provider.CreationBlocked}
}

func (c *Client) alibabaCacheRecoveryFilePage(ctx context.Context, query cacheBackupQuery, offset int, id string) (cacheBackupPage, error) {
	// Read vendor type and coverage for the requested file before treating it as a full snapshot.
	number := offset/cacheBackupPageSize + 1
	result, err := c.readAlibabaCacheFilePage(ctx, query, number, alibabaCacheBackupParams(query, number))
	if err != nil {
		return cacheBackupPage{}, err
	}
	rows := make([]provider.CacheBackup, 0, len(result.Backups.Backup))
	for _, native := range result.Backups.Backup {
		backupID := decimalBackupID(native.BackupId)
		if native.NodeInstanceId != query.id || !provider.ValidAlibabaCacheBackupNumber(backupID) {
			return cacheBackupPage{}, &provider.Failure{Kind: provider.InvalidResponse}
		}
		row, err := makeCacheBackup(backupID, "instance", backupMode(native.BackupMode), backupStatus(native.BackupStatus),
			native.BackupStartTime, native.BackupEndTime, time.UTC)
		if err != nil {
			return cacheBackupPage{}, err
		}
		if backupID == id && row.Status == "ready" {
			if native.BackupType != "FullBackup" || native.BackupDBNames != "all" || native.ExpectExpireTime == "" {
				return cacheBackupPage{}, &provider.Failure{Kind: provider.CreationBlocked}
			}
			expires, err := backupTime(native.ExpectExpireTime, time.UTC)
			if err != nil {
				return cacheBackupPage{}, err
			}
			row.ExpiresAt = &expires
			if !expires.After(query.end) {
				row.Status = "expired"
			}
			row.SizeBytes = native.BackupSize
		}
		rows = append(rows, row)
	}
	return cacheBackupPage{rows: rows, total: result.TotalCount}, nil
}

func alibabaCacheBackupFits(size, capacityMiB int64) bool {
	const bytesPerMiB = 1 << 20
	return size > 0 && capacityMiB > 0 && (size/bytesPerMiB) < capacityMiB
}

func (c *Client) verifyAlibabaCacheRecoverySet(ctx context.Context, query cacheBackupQuery, id string, source alibabaCacheRow) error {
	params := alibabaCacheBackupParams(query, 1)
	params.Set("ClusterBackupId", id)
	params.Set("NoShardBackup", "False")
	var result struct {
		PageNumber, PageSize *int
		Code                 string
		ClusterBackups       []struct {
			alibabaClusterBackupEvidence
			ClusterBackupSize string
		}
	}
	if err := c.alibaba(ctx, alibabaCacheEndpoint(query.region), "DescribeClusterBackupList", "2015-01-01", params, &result); err != nil {
		return err
	}
	if result.Code != "" {
		return c.codeFailure(result.Code)
	}
	if !validAlibabaCacheBackupPage(result.PageNumber, result.PageSize, 1) || result.ClusterBackups == nil || len(result.ClusterBackups) > 1 {
		return &provider.Failure{Kind: provider.InvalidResponse}
	}
	if len(result.ClusterBackups) == 0 {
		return &provider.Failure{Kind: provider.CreationBlocked}
	}
	row := result.ClusterBackups[0]
	if row.ClusterBackupId != id {
		return &provider.Failure{Kind: provider.InvalidResponse}
	}
	if !validAlibabaCacheRecoverySet(query, row.alibabaClusterBackupEvidence, row.ClusterBackupSize, source) {
		return &provider.Failure{Kind: provider.CreationBlocked}
	}
	return nil
}

func validAlibabaCacheRecoverySet(query cacheBackupQuery, set alibabaClusterBackupEvidence, size string, source alibabaCacheRow) bool {
	start, errStart := backupTime(set.ClusterBackupStartTime, time.UTC)
	end, errEnd := backupTime(set.ClusterBackupEndTime, time.UTC)
	expires, errExpiry := backupTime(set.ExpectExpireTime, time.UTC)
	bytes, errSize := strconv.ParseInt(size, 10, 64)
	if set.IsAvail == nil || *set.IsAvail != 1 || set.ClusterBackupStatus != "OK" ||
		errStart != nil || errEnd != nil || errExpiry != nil || start.Before(query.start) || end.Before(start) || end.After(query.end) ||
		!expires.After(query.end) || errSize != nil || !alibabaCacheBackupFits(bytes, source.Capacity) || len(set.Backups) != source.ShardCount {
		return false
	}
	nodes := make(map[string]struct{}, len(set.Backups))
	files := make([]string, 0, len(set.Backups))
	for _, file := range set.Backups {
		if _, duplicate := nodes[file.InstanceName]; duplicate || !resourceID.MatchString(file.InstanceName) ||
			!strings.HasPrefix(file.InstanceName, source.InstanceId+"-") || file.IsAvail != "1" || file.BackupStatus != "OK" {
			return false
		}
		nodes[file.InstanceName] = struct{}{}
		files = append(files, file.BackupId)
	}
	return provider.ValidAlibabaCacheBackupFiles(files)
}
