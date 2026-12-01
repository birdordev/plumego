package publiccloud

import (
	"context"
	"time"

	"with-cloud-manager/internal/provider"
)

const cacheBackupPageSize = 100

type cacheBackupQuery struct {
	region, id string
	start, end time.Time
}

type cacheBackupPage struct {
	rows  []provider.CacheBackup
	total *int
}

func (c *Client) ReadCacheBackups(ctx context.Context, scope provider.Scope, id string, details provider.CacheDetails, end time.Time) ([]provider.CacheBackup, error) {
	if scope.Kind != provider.CacheInstance || !provider.ValidCacheBackupTarget(c.name, id, details) || end.IsZero() {
		return nil, &provider.Failure{Kind: provider.Unsupported}
	}
	variant, err := c.cacheBackupParent(ctx, scope, id, details)
	if err != nil {
		return nil, err
	}
	query := cacheBackupQuery{region: scope.Region, id: id, start: end.Add(-provider.CacheBackupWindow), end: end}
	var read func(context.Context, cacheBackupQuery, int) (cacheBackupPage, error)
	switch c.name {
	case provider.TencentCVM:
		read = c.tencentCacheBackupPage
	case provider.AlibabaECS:
		read = c.alibabaCacheBackupPage
		if variant == alibabaCacheCluster {
			read = c.alibabaCacheClusterBackupPage
		}
	case provider.HuaweiECS:
		read = c.huaweiCacheBackupPage
	}
	backups, err := collectCacheBackups(ctx, query, read, variant == alibabaCacheCluster)
	if err != nil {
		return nil, err
	}
	current, err := c.cacheBackupParent(ctx, scope, id, details)
	if err != nil {
		return nil, err
	}
	if current != variant {
		return nil, &provider.Failure{Kind: provider.OutcomeUnknown}
	}
	return backups, nil
}

func (c *Client) cacheBackupParent(ctx context.Context, scope provider.Scope, id string, details provider.CacheDetails) (string, error) {
	if c.name == provider.AlibabaECS {
		return c.alibabaCacheBackupVariant(ctx, scope, id, details)
	}
	item, err := c.observeCache(ctx, scope, id)
	if err != nil {
		return "", err
	}
	if item.ID != id || item.Cache == nil || item.Cache.Product != details.Product || item.Cache.Engine != details.Engine {
		return "", &provider.Failure{Kind: provider.InvalidResponse}
	}
	return "", nil
}

func collectCacheBackups(ctx context.Context, query cacheBackupQuery,
	read func(context.Context, cacheBackupQuery, int) (cacheBackupPage, error), shortPageEnds bool,
) ([]provider.CacheBackup, error) {
	rows := make([]provider.CacheBackup, 0)
	total := -1
	for offset := 0; offset <= provider.MaxCacheBackups; offset += cacheBackupPageSize {
		page, err := read(ctx, query, offset)
		if err != nil {
			return nil, err
		}
		if page.rows == nil || len(page.rows) > cacheBackupPageSize || len(rows)+len(page.rows) > provider.MaxCacheBackups {
			return nil, &provider.Failure{Kind: provider.InvalidResponse}
		}
		if !shortPageEnds {
			if page.total == nil || *page.total < offset || *page.total > provider.MaxCacheBackups ||
				(total != -1 && total != *page.total) || len(page.rows) != min(cacheBackupPageSize, *page.total-offset) {
				return nil, &provider.Failure{Kind: provider.InvalidResponse}
			}
			total = *page.total
		}
		rows = append(rows, page.rows...)
		if len(rows) == total || (shortPageEnds && len(page.rows) < cacheBackupPageSize) {
			return rows, provider.NormalizeCacheBackups(rows, query.end)
		}
	}
	return nil, &provider.Failure{Kind: provider.InvalidResponse}
}

func makeCacheBackup(id, scope, mode, status, start, end string, zone *time.Location) (provider.CacheBackup, error) {
	started, err := backupTime(start, zone)
	if err != nil {
		return provider.CacheBackup{}, err
	}
	record := provider.CacheBackup{ID: id, Scope: scope, Mode: mode, Status: status, StartedAt: started}
	if end != "" {
		finished, err := backupTime(end, zone)
		if err != nil {
			return provider.CacheBackup{}, err
		}
		record.EndedAt = &finished
	}
	return record, nil
}
