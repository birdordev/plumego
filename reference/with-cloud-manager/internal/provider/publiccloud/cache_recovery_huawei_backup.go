package publiccloud

import (
	"context"
	"time"

	"with-cloud-manager/internal/provider"
)

func (c *Client) verifyHuaweiCacheRecoveryBackup(ctx context.Context, region string, spec provider.CacheRecovery, capacity int64, sourceConfigAt time.Time) error {
	now := time.Now().UTC()
	query := cacheBackupQuery{region: region, id: spec.SourceID, start: now.Add(-provider.CacheBackupWindow), end: now}
	total := -1
	seen := make(map[string]struct{})
	var found bool
	for offset := 0; ; offset += cacheBackupPageSize {
		page, err := c.readHuaweiCacheBackupPage(ctx, query, offset)
		if err != nil {
			return err
		}
		if page.Total == nil || *page.Total < offset || *page.Total > provider.MaxCacheBackups ||
			(total != -1 && total != *page.Total) || len(page.Rows) != min(cacheBackupPageSize, *page.Total-offset) {
			return &provider.Failure{Kind: provider.InvalidResponse}
		}
		total = *page.Total
		for _, row := range page.Rows {
			if _, duplicate := seen[row.ID]; duplicate || row.Instance != spec.SourceID || !provider.ValidCacheBackupID(provider.HuaweiECS, row.ID) {
				return &provider.Failure{Kind: provider.InvalidResponse}
			}
			seen[row.ID] = struct{}{}
			if row.ID == spec.BackupID {
				created, createErr := time.Parse(time.RFC3339Nano, row.Created)
				completed, finishErr := time.Parse(time.RFC3339Nano, row.Updated)
				if createErr != nil || finishErr != nil || created.Before(query.start) || created.Before(sourceConfigAt) || completed.Before(created) || completed.After(now) ||
					row.Status != "succeed" || row.Restorable != "TRUE" || row.Format != "rdb" ||
					row.Size == nil || *row.Size <= 0 || (*row.Size/(1<<20)) >= capacity {
					return &provider.Failure{Kind: provider.CreationBlocked}
				}
				found = true
			}
		}
		if len(seen) == total {
			break
		}
	}
	if !found {
		return &provider.Failure{Kind: provider.CreationBlocked}
	}
	return nil
}
