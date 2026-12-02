package publiccloud

import (
	"context"
	"slices"
	"strings"
	"time"

	"with-cloud-manager/internal/provider"
)

const alibabaClassicCacheBackupRetention = 7 * 24 * time.Hour

func (c *Client) verifyAlibabaClassicCacheRecoveryBatch(ctx context.Context, region, source string, batch *provider.ClassicCacheRecoveryBatch) (string, error) {
	now := time.Now().UTC()
	blocked := &provider.Failure{Kind: provider.CreationBlocked}
	if batch == nil || !batch.Valid() || batch.CompletedAt.After(now) || !batch.DispatchedAt.Add(alibabaClassicCacheBackupRetention).After(now) {
		return "", blocked
	}
	topology, err := c.readAlibabaClassicCacheTopology(ctx, region, source)
	if err != nil {
		return "", err
	}
	if len(topology) != len(batch.Files) {
		return "", blocked
	}
	query := cacheBackupQuery{region: region, id: source, start: batch.DispatchedAt.Add(-time.Minute), end: batch.CompletedAt}
	files, err := c.readAlibabaClassicRestoreFiles(ctx, query, batch, topology, now)
	if err != nil {
		return "", err
	}
	current, err := c.readAlibabaClassicCacheTopology(ctx, region, source)
	if err != nil {
		return "", err
	}
	if !slices.Equal(topology, current) {
		return "", blocked
	}
	ordered := make([]string, 0, len(topology))
	for _, shard := range topology {
		ordered = append(ordered, files[shard.name])
	}
	return strings.Join(ordered, ","), nil
}

func (c *Client) readAlibabaClassicRestoreFiles(ctx context.Context, query cacheBackupQuery, batch *provider.ClassicCacheRecoveryBatch,
	topology []alibabaClassicCacheShard, now time.Time) (map[string]string, error) {
	jobs, expected := make(map[string]bool, len(batch.Jobs)), make(map[string]bool, len(batch.Files))
	for _, id := range batch.Jobs {
		jobs[id] = false
	}
	for _, id := range batch.Files {
		expected[id] = false
	}
	shards := make(map[string]int64, len(topology))
	for _, shard := range topology {
		shards[shard.name] = shard.capacity
	}
	files := make(map[string]string, len(topology))
	total, scanned := -1, 0
	for number := 1; ; number++ {
		result, err := c.readAlibabaCacheFilePage(ctx, query, number, alibabaCacheObservationParams(query, number))
		if err != nil {
			return nil, err
		}
		rows := result.Backups.Backup
		if result.TotalCount == nil || *result.TotalCount < scanned || *result.TotalCount > provider.MaxCacheBackups ||
			(total >= 0 && total != *result.TotalCount) || len(rows) != min(cacheBackupPageSize, *result.TotalCount-scanned) {
			return nil, &provider.Failure{Kind: provider.InvalidResponse}
		}
		total = *result.TotalCount
		for _, row := range rows {
			id, job := decimalBackupID(row.BackupId), decimalBackupID(row.BackupJobID)
			fileSeen, selected := expected[id]
			_, jobSelected := jobs[job]
			if !selected && !jobSelected {
				continue
			}
			capacity := shards[row.NodeInstanceId]
			if !selected || !jobSelected || fileSeen || files[row.NodeInstanceId] != "" ||
				!validAlibabaClassicRestoreFile(query, row, job, capacity, now) {
				return nil, &provider.Failure{Kind: provider.CreationBlocked}
			}
			expected[id], jobs[job] = true, true
			files[row.NodeInstanceId] = id
		}
		scanned += len(rows)
		if scanned == total {
			break
		}
	}
	for _, found := range jobs {
		if !found {
			return nil, &provider.Failure{Kind: provider.CreationBlocked}
		}
	}
	if len(files) != len(topology) {
		return nil, &provider.Failure{Kind: provider.CreationBlocked}
	}
	return files, nil
}

func validAlibabaClassicRestoreFile(query cacheBackupQuery, row alibabaCacheBackupFile, job string, capacity int64, now time.Time) bool {
	if row.BackupStatus != "Success" || row.BackupSize == nil || !alibabaCacheBackupFits(*row.BackupSize, capacity) ||
		!validAlibabaCacheBackupFile(query, job, row) {
		return false
	}
	started, _ := backupTime(row.BackupStartTime, time.UTC)
	ended, _ := backupTime(row.BackupEndTime, time.UTC)
	return !ended.After(query.end) && started.Add(alibabaClassicCacheBackupRetention).After(now)
}
