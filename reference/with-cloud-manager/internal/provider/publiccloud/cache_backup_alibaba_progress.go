package publiccloud

import (
	"context"
	"strings"
	"time"

	"with-cloud-manager/internal/provider"
)

func (c *Client) readAlibabaCacheBackupJobs(ctx context.Context, query cacheBackupQuery, receipt provider.CacheBackupReceipt, progress provider.CacheBackupProgress) ([]provider.CacheBackupFileCheckpoint, time.Time, provider.ActionResult, error) {
	var files []provider.CacheBackupFileCheckpoint
	var until time.Time
	seenIDs := make(map[string]struct{})
	seenNodes := make(map[string]struct{})
	for _, job := range receipt.JobIDs {
		checkpoint := progress.Jobs[job]
		now := time.Now()
		reused := !checkpoint.ObservedAt.After(now) && checkpoint.ValidUntil().After(now)
		if !reused {
			var status provider.ActionResult
			var err error
			checkpoint, status, err = c.observeAlibabaCacheBackupJob(ctx, query, job)
			if err != nil || status != provider.ActionSucceeded {
				return nil, time.Time{}, status, err
			}
		}
		if len(checkpoint.Files) == 0 || (len(receipt.JobIDs) > 1 && len(checkpoint.Files) != 1) {
			return nil, time.Time{}, "", &provider.Failure{Kind: provider.InvalidResponse}
		}
		for _, file := range checkpoint.Files {
			_, duplicateID := seenIDs[file.ID]
			_, duplicateNode := seenNodes[file.NodeID]
			if duplicateID || duplicateNode || len(files) == provider.MaxCacheBackups ||
				!provider.ValidAlibabaCacheBackupNumber(file.ID) || !alibabaCacheBackupNode(query.id, file.NodeID) {
				return nil, time.Time{}, "", &provider.Failure{Kind: provider.InvalidResponse}
			}
			seenIDs[file.ID] = struct{}{}
			seenNodes[file.NodeID] = struct{}{}
			files = append(files, file)
		}
		if expiry := checkpoint.ValidUntil(); until.IsZero() || expiry.Before(until) {
			until = expiry
		}
		if !reused && progress.SaveJob != nil {
			if err := progress.SaveJob(ctx, job, checkpoint); err != nil {
				return nil, time.Time{}, "", err
			}
		}
	}
	_, instanceFile := seenNodes[query.id]
	if (instanceFile && len(files) != 1) || (!instanceFile && strings.HasSuffix(receipt.Variant, "/standard")) {
		return nil, time.Time{}, "", &provider.Failure{Kind: provider.InvalidResponse}
	}
	return files, until, provider.ActionSucceeded, nil
}

func (c *Client) observeAlibabaCacheBackupJob(ctx context.Context, query cacheBackupQuery, job string) (provider.CacheBackupJobCheckpoint, provider.ActionResult, error) {
	rows, err := c.readAlibabaCacheBackupJob(ctx, query, job)
	if err != nil {
		return provider.CacheBackupJobCheckpoint{}, "", err
	}
	if len(rows) == 0 {
		return provider.CacheBackupJobCheckpoint{}, provider.ActionPending, nil
	}
	checkpoint := provider.CacheBackupJobCheckpoint{ObservedAt: time.Now().UTC(), Files: make([]provider.CacheBackupFileCheckpoint, 0, len(rows))}
	for _, row := range rows {
		if row.BackupStatus == "Failed" {
			return provider.CacheBackupJobCheckpoint{}, provider.ActionFailed, nil
		}
		file := provider.CacheBackupFileCheckpoint{ID: decimalBackupID(row.BackupId), NodeID: row.NodeInstanceId}
		if row.ExpectExpireTime != "" {
			expires, err := backupTime(row.ExpectExpireTime, time.UTC)
			if err != nil {
				return provider.CacheBackupJobCheckpoint{}, "", err
			}
			file.ExpiresAt = expires
		}
		checkpoint.Files = append(checkpoint.Files, file)
	}
	return checkpoint, provider.ActionSucceeded, nil
}
